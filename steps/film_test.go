package steps

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/bridge"
)

const twoSteps = "\nsteps:\n  - click: button\n  - click: link\n"

func TestVideoSettingsAndOptions(t *testing.T) {
	for name, c := range map[string]struct {
		setting string
		options Options
		want    bridge.Video
	}{
		"options alone": {"name: a", Options{}, bridge.Video{Format: "mp4", FPS: 25}},
		"all defaults":  {"video: true", Options{}, bridge.Video{Format: "mp4", FPS: 25}},
		"a gif":         {"video: {format: gif}", Options{}, bridge.Video{Format: "gif", FPS: 10}},
		"all settings": {
			"video: {format: gif, size: 960x540, quality: low, fps: 5, show_actions: true, with_secrets: true}", Options{MaxVideoBytes: 7},
			bridge.Video{Format: "gif", Width: 960, Height: 540, Quality: "low", FPS: 5, ShowActions: true, WithSecrets: true, MaxBytes: 7},
		},
		"the program wins": {"video: {format: gif, quality: low}", Options{VideoFormat: "webm", VideoWithSecrets: true}, bridge.Video{Format: "webm", Quality: "low", FPS: 25, WithSecrets: true}},
	} {
		p := newFake()
		c.options.Video = io.Discard
		res, err := run(t.Context(), p, mustParse(t, c.setting+twoSteps), c.options)
		if err != nil || len(p.filmed) != 1 {
			t.Fatalf("%s: %v, %v", name, err, p.filmed)
		}
		got := p.filmed[0]
		got.Cancelled = nil
		if got != c.want {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
		want := &VideoFile{ContentType: map[string]string{"mp4": "video/mp4", "gif": "image/gif", "webm": "video/webm"}[c.want.Format], Width: 640, Height: 360, DurationMS: 1500, Bytes: 2}
		if !reflect.DeepEqual(res.Video, want) {
			t.Errorf("%s: %+v, want %+v", name, res.Video, want)
		}
	}
	// Without a place for the file there is no video.
	p := newFake()
	if res, err := run(t.Context(), p, mustParse(t, "video: true"+twoSteps), Options{VideoMayFail: true}); err != nil || res.Video != nil || len(p.filmed) > 0 {
		t.Errorf("%v, %+v, %v", err, res.Video, p.filmed)
	}
}

// Whatever is wrong with the video, the run is the same as without it.
func TestVideoThatMayFail(t *testing.T) {
	resolve := func(string) (string, bool, error) { return "hunter2", true, nil }
	noProgram := fmt.Errorf("gif needs ffmpeg: %w", exec.ErrNotFound)
	for name, c := range map[string]struct {
		script string
		fails  map[string]error
		to     io.Writer
		want   error
		text   string
	}{
		"a secret":          {script: "video: true\nsteps:\n  - click: button\n  - fill: textbox\n    value: '{{pw}}'\n", want: saltimbanque.ErrVideoSecret, text: "cannot cover the secret {{pw}}"},
		"no converter":      {fails: map[string]error{"record Video": noProgram}, want: exec.ErrNotFound, text: "gif needs ffmpeg"},
		"too large":         {fails: map[string]error{"stop recording": saltimbanque.ErrVideoTooLarge}, want: saltimbanque.ErrVideoTooLarge, text: "too large"},
		"a full disk":       {script: "video: {with_secrets: true}\nsteps:\n  - click: button\n  - fill: textbox\n    value: '{{pw}}'\n", to: fullDisk{}, text: "the disk is full of ***"},
		"the browser fails": {fails: map[string]error{"stop recording": errors.New("no video")}, text: "no video"},
	} {
		for _, status := range []Status{Passed, Failed} {
			p := newFake()
			p.on = func(_ context.Context, call string) error {
				if status == Failed && strings.HasPrefix(call, "click button") {
					return errors.New("no button")
				}
				return c.fails[call]
			}
			script, to := c.script, c.to
			if script == "" {
				script = "video: true" + twoSteps
			}
			if to == nil {
				to = io.Discard
			}
			res, err := run(t.Context(), p, mustParse(t, script), Options{Video: to, VideoMayFail: true, Resolve: resolve})
			_, isStep := errors.AsType[*StepError](err)
			if res.Status != status || isStep != (status == Failed) || (err == nil) != (status == Passed) {
				t.Errorf("%s: %s, %v", name, res.Status, err)
			}
			if v := res.Video; v == nil || v.Err == nil || v.Error != v.Err.Error() || !strings.Contains(v.Error, c.text) || c.want != nil && !errors.Is(v.Err, c.want) || v.ContentType != "" || v.Bytes != 0 {
				t.Errorf("%s: %+v", name, v)
			}
			for _, s := range res.Steps {
				if len(s.Warnings) > 0 {
					t.Errorf("%s: %q", name, s.Warnings)
				}
			}
			if !slices.ContainsFunc(*p.calls, func(call string) bool { return strings.HasPrefix(call, "click button") }) {
				t.Errorf("%s: no step has run", name)
			}
		}
	}
}

func TestVideoWithANote(t *testing.T) {
	p := newFake()
	p.filmNote = "not low"
	res, err := run(t.Context(), p, mustParse(t, "video: {quality: low}"+twoSteps), Options{Video: io.Discard})
	if err != nil || res.Video.Err != nil || !slices.Contains(res.Steps[1].Warnings, "not low") {
		t.Errorf("%v, %+v, %q", err, res.Video, res.Steps[1].Warnings)
	}
}

// A person who cancels does not wait for a conversion. A run without time left has its video.
func TestCancelledRunAndItsVideo(t *testing.T) {
	for name, make := range map[string]func(context.Context) (context.Context, context.CancelFunc){
		"cancelled": context.WithCancel,
		"late": func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, time.Second)
		},
	} {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := make(t.Context())
			defer cancel()
			p := newFake()
			p.on = func(ctx context.Context, call string) error {
				if !strings.HasPrefix(call, "click button") {
					return nil
				}
				if name == "cancelled" {
					cancel()
				}
				<-ctx.Done()
				return ctx.Err()
			}
			res, err := run(ctx, p, mustParse(t, "video: true"+twoSteps), Options{Video: io.Discard})
			synctest.Wait()
			if res.Status != Failed || err == nil || res.Video == nil || res.Video.Err != nil {
				t.Errorf("%s: %s, %v, %+v", name, res.Status, err, res.Video)
			}
			isCancelled := false
			select {
			case <-p.filmed[0].Cancelled:
				isCancelled = true
			default:
			}
			if isCancelled != (name == "cancelled") {
				t.Errorf("%s: %v", name, isCancelled)
			}
		})
	}
}

// The limits of a step and of the script do not count the time in which the video shows an action.
func TestLimitsWhileAnActionIsShown(t *testing.T) {
	const script = "video: {show_actions: true}\ntimeout_ms: 1000\nsteps:\n  - click: button \"Pay\"\n    timeout_ms: 300\n  - click: link\n    name: Read the terms\n"
	for name, c := range map[string]struct {
		works time.Duration // after the action was shown
		want  string
	}{
		"in time":          {250 * time.Millisecond, ""},
		"late":             {400 * time.Millisecond, "gave up after 300ms, the timeout_ms of this step"},
		"the script is up": {time.Hour, "gave up after 300ms, the timeout_ms of this step"},
	} {
		synctest.Test(t, func(t *testing.T) {
			p, labels := newFake(), []string(nil)
			p.on = func(ctx context.Context, call string) error {
				if !strings.HasPrefix(call, "click") {
					return nil
				}
				label := ctx.Value(bridge.ActionLabel{}).(*bridge.Label)
				labels = append(labels, label.Title)
				release := label.Hold()
				time.Sleep(5 * time.Second)
				if end, ok := ctx.Deadline(); !ok || ctx.Err() != nil || time.Until(end) != 300*time.Millisecond && strings.Contains(call, "Pay") {
					t.Errorf("%s: %v, %v left", name, ctx.Err(), time.Until(end))
				}
				release()
				inner, cancel := context.WithCancel(ctx)
				defer cancel()
				select {
				case <-inner.Done():
					return inner.Err()
				case <-time.After(c.works):
					return nil
				}
			}
			res, err := run(t.Context(), p, mustParse(t, script), Options{Video: io.Discard})
			if c.want == "" && err != nil || c.want != "" && (!errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), c.want)) {
				t.Errorf("%s: %v", name, err)
			}
			if c.want == "" && !slices.Equal(labels, []string{`click button "Pay"`, "Read the terms"}) {
				t.Errorf("%s: %q", name, labels)
			}
			if res.Video == nil || res.Video.Err != nil {
				t.Errorf("%s: %+v", name, res.Video)
			}
		})
	}
	synctest.Test(t, func(t *testing.T) { // the limit of the script
		p := newFake()
		p.on = func(ctx context.Context, call string) error {
			if strings.HasPrefix(call, "click") {
				ctx.Value(bridge.ActionLabel{}).(*bridge.Label).Hold()()
				<-ctx.Done()
				return ctx.Err()
			}
			return nil
		}
		_, err := run(t.Context(), p, mustParse(t, "video: {show_actions: true}\ntimeout_ms: 1000\nsteps:\n  - click: button\n"), Options{Video: io.Discard})
		if _, isOver := errors.AsType[*outOfTimeError](err); !isOver || !strings.Contains(err.Error(), "gave up after 1s, the timeout_ms of the script") {
			t.Errorf("%v", err)
		}
	})
}

// A page that makes an action start again and again, or that never shows it, does not hold the
// limits up for good.
func TestPageDoesNotHoldTheLimits(t *testing.T) {
	for name, c := range map[string]struct{ shown, pause time.Duration }{
		"one that hangs":    {time.Hour, 0},
		"one after another": {500 * time.Millisecond, time.Millisecond},
	} {
		synctest.Test(t, func(t *testing.T) {
			p := newFake()
			p.on = func(ctx context.Context, call string) error {
				for strings.HasPrefix(call, "click") && ctx.Err() == nil {
					release := ctx.Value(bridge.ActionLabel{}).(*bridge.Label).Hold()
					select {
					case <-ctx.Done():
					case <-time.After(c.shown):
					}
					release()
					time.Sleep(c.pause)
				}
				return ctx.Err()
			}
			began := time.Now()
			_, err := run(t.Context(), p, mustParse(t, "video: {show_actions: true}\nsteps:\n  - click: button\n    timeout_ms: 300\n"), Options{Video: io.Discard})
			if took := time.Since(began); took > maxShows+time.Second || err == nil || !strings.Contains(err.Error(), "gave up after 300ms, the timeout_ms of this step") {
				t.Errorf("%s: %v after %v", name, err, took)
			}
		})
	}
}

func TestLabelIsShort(t *testing.T) {
	if got := []rune(shorten(strings.Repeat("é", 500))); len(got) != maxLabel || got[maxLabel-1] != '…' {
		t.Errorf("%d characters: %s", len(got), string(got))
	}
}
