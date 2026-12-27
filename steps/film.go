package steps

import (
	"cmp"
	"context"
	"errors"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/bridge"
)

// The video of a run, and the clocks that stand still while it shows an action.

type filmStop = func(context.Context, io.Writer) (bridge.VideoFile, error)

// filmed does the steps while the page is filmed.
func (r *runner) filmed(ctx context.Context) error {
	file := recording{recordVideo, r.options.Video}
	want, stop, err := r.film(), (filmStop)(nil), r.checkFilm()
	if err == nil {
		// A person who cancels a run does not wait for a conversion. When the time of a run is over,
		// though, the video shows why.
		cancelled := make(chan struct{})
		defer context.AfterFunc(r.caller, func() {
			if errors.Is(r.caller.Err(), context.Canceled) {
				close(cancelled)
			}
		})()
		want.Cancelled = cancelled
		stop, err = r.root.film(ctx, want)
	}
	if err != nil {
		if r.options.VideoMayFail {
			r.noVideo(err)
			return r.recorded(ctx, nil)
		}
		return r.unwritten(file, err)
	}
	r.shows = want.ShowActions
	err = r.recorded(ctx, nil)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeLimit)
	defer cancel()
	made, failed := stop(ctx, file.to)
	if errors.Is(failed, saltimbanque.ErrVideoCut) { // the file is there, and the steps did their work
		r.warn(r.lastStep(), failed.Error())
		failed = nil
	}
	if failed != nil {
		r.noVideo(failed)
		if r.options.VideoMayFail {
			return err
		}
		return r.orUnwritten(file, err, failed)
	}
	if made.Note != "" {
		r.warn(r.lastStep(), made.Note)
	}
	r.result.Video = &VideoFile{
		ContentType: contentTypes[want.Format], Width: made.Width, Height: made.Height, DurationMS: made.Duration.Milliseconds(), Bytes: made.Bytes,
	}
	return err
}

var contentTypes = map[string]string{"mp4": "video/mp4", "gif": "image/gif", "webm": "video/webm"}

func (r *runner) noVideo(err error) {
	clean := r.clean(err, err.Error())
	r.result.Video = &VideoFile{Err: clean, Error: clean.Error()}
}

// film puts the settings of the script and of the program together.
func (r *runner) film() bridge.Video {
	var set Video
	if r.script.Video != nil {
		set = *r.script.Video
	}
	v := bridge.Video{
		Format: cmp.Or(r.options.VideoFormat, set.Format, "mp4"), Quality: set.Quality, FPS: set.FPS, ShowActions: set.ShowActions,
		WithSecrets: set.WithSecrets || r.options.VideoWithSecrets, MaxBytes: max(r.options.MaxVideoBytes, 0),
	}
	if set.Size != nil {
		v.Width, v.Height = set.Size.Width, set.Size.Height
	}
	if v.FPS == 0 {
		v.FPS = 25
		if v.Format == "gif" {
			v.FPS = 10
		}
	}
	return v
}

// checkFilm refuses the video of a run that knows a secret.
func (r *runner) checkFilm() error {
	secret := r.anySecret()
	if secret == "" || r.film().WithSecrets {
		return nil
	}
	return &cleanError{
		"a video cannot cover " + secret + ": record without it, or write with_secrets: true under video, or set Options.VideoWithSecrets, when everybody who gets the video may see what the page shows of it",
		[]error{saltimbanque.ErrVideoSecret},
	}
}

// maxShows is how long the limits stand still for one step, however often its actions are shown.
// A drag has two of them.
const maxShows = 5 * time.Second

// labelled gives the actions of a step their label in the video. The limits of the script and of
// the step, which are there already, stand still while it is there, so that a step does and proves the same with it.
// They do so for maxShows at most: a page that hangs, or that takes the element away each time, does not hold them up.
func (r *runner) labelled(ctx context.Context, title string) context.Context {
	if !r.shows {
		return ctx
	}
	limits, left := slices.Clone(r.limits), maxShows
	return context.WithValue(ctx, bridge.ActionLabel{}, &bridge.Label{Title: shorten(title), Hold: func() (release func()) {
		began := time.Now()
		for _, l := range limits {
			l.stop()
		}
		goOn := sync.OnceFunc(func() {
			for _, l := range limits {
				l.goOn()
			}
		})
		timer := time.AfterFunc(left, goOn)
		return func() {
			timer.Stop()
			goOn()
			left = max(0, left-time.Since(began)) // the actions of a step come one after the other
		}
	}})
}

const maxLabel = 120 // characters, two lines in a page of 1280 pixels

func shorten(title string) string {
	if text := []rune(title); len(text) > maxLabel {
		return string(text[:maxLabel-1]) + "…"
	}
	return title
}

// unlabelled is for what no step does. It has limits of its own, which go on.
func unlabelled(ctx context.Context) context.Context {
	return context.WithValue(ctx, bridge.ActionLabel{}, (*bridge.Label)(nil))
}

// limit is context.WithTimeoutCause, with a clock that stops while a video shows an action.
func (r *runner) limit(ctx context.Context, limit *limitError) (context.Context, context.CancelFunc) {
	if !r.shows {
		return context.WithTimeoutCause(ctx, limit.after, limit)
	}
	l := newLimited(ctx, limit)
	r.limits = append(r.limits, l)
	return l, func() {
		r.limits = r.limits[:len(r.limits)-1]
		l.cancel(context.Canceled)
	}
}

// limited is a context with a time limit that can stand still.
type limited struct {
	context.Context // ends with the parent, or with limit as its cause
	cancel          context.CancelCauseFunc
	limit           *limitError
	done            chan struct{}

	mu      sync.Mutex // for the fields below
	err     error
	timer   *time.Timer
	end     time.Time
	stopped time.Time // zero while the clock goes
	stops   int
}

func newLimited(parent context.Context, limit *limitError) *limited {
	inner, cancel := context.WithCancelCause(parent)
	l := &limited{Context: inner, cancel: cancel, limit: limit, done: make(chan struct{}), end: time.Now().Add(limit.after)}
	l.timer = time.AfterFunc(limit.after, l.ring)
	// The context of a caller sees the end through done, never through inner, whose error is another
	// one.
	context.AfterFunc(inner, func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.timer.Stop()
		if l.err = inner.Err(); errors.Is(context.Cause(inner), limit) {
			l.err = context.DeadlineExceeded
		}
		close(l.done)
	})
	return l
}

// ring ends the context, unless the clock has been stopped at that moment.
func (l *limited) ring() {
	l.mu.Lock()
	isOver := l.stops == 0 && !time.Now().Before(l.end)
	l.mu.Unlock()
	if isOver {
		l.cancel(l.limit)
	}
}

func (l *limited) stop() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stops++; l.stops == 1 {
		l.stopped = time.Now()
		l.timer.Stop()
	}
}

func (l *limited) goOn() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stops--; l.stops == 0 {
		l.end = l.end.Add(time.Since(l.stopped))
		if l.err == nil {
			l.timer.Reset(time.Until(l.end))
		}
	}
}

func (l *limited) Done() <-chan struct{} { return l.done }

func (l *limited) Err() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.err
}

func (l *limited) Deadline() (time.Time, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	end := l.end
	if l.stops > 0 {
		end = end.Add(time.Since(l.stopped))
	}
	if outer, ok := l.Context.Deadline(); ok && outer.Before(end) {
		end = outer
	}
	return end, true
}
