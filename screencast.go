package saltimbanque

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// Screencast records a page when you ask for it, hands out pictures of it, and shows on it what
// people who watch need: which action comes now, a title, a hint.
//
//	cast := page.Screencast()
//	if err := cast.Start(ctx, saltimbanque.VideoFile("checkout.mp4")); err != nil {
//		return err
//	}
//	_, err := page.Goto(ctx, "/checkout")
//	return errors.Join(err, cast.Stop(ctx))
//
// RecordVideo records all pages of a context from their start.
//
//saltimbanquetest:wrap
type Screencast struct{ page *Page }

// Screencast returns the screencast of the page.
func (p *Page) Screencast() *Screencast { return &Screencast{p} }

// ScreencastOption changes Screencast.Start. The options of RecordVideo work here too.
type ScreencastOption interface{ applyScreencast(*screencastConfig) }

type screencastConfig struct {
	video   videoConfig
	path    string
	fn      func(ScreencastFrame)
	quality int
}

type screencastOption func(*screencastConfig)

func (o screencastOption) applyScreencast(c *screencastConfig) { o(c) }

// VideoFile records into this file, which is there after Stop. Its directories are made. The
// extension is ".mp4", or ".webm" as with VideoFormat.
func VideoFile(path string) ScreencastOption {
	return screencastOption(func(c *screencastConfig) { c.path = path })
}

// OnFrame calls fn with a picture of the page at the start and each time when it looks
// different, at most as often as FPS says. One call follows the other, with the newest picture, so
// a slow fn misses some, but not the last one.
func OnFrame(fn func(ScreencastFrame)) ScreencastOption {
	return screencastOption(func(c *screencastConfig) { c.fn = fn })
}

// FrameQuality is the quality of the pictures of OnFrame, from 0 to 100. The default is 90.
func FrameQuality(n int) ScreencastOption {
	return screencastOption(func(c *screencastConfig) { c.quality = n })
}

// ScreencastFrame is a picture of a page. It keeps the shape of the page inside VideoSize.
type ScreencastFrame struct {
	JPEG []byte
	Time time.Time // when it was on the screen

	Width, Height int // of the page, in CSS pixels
}

// cast is the screencast of a page.
type cast struct {
	turn turn     // to start and to stop it
	now  *casting // nil without one
}

// casting is the time between Start and Stop.
type casting struct {
	page  *Page
	queue callbackQueue // for OnFrame: a slow function holds no other one up
	video *Video        // nil without VideoFile
	path  string

	stopFrames func() // nil without OnFrame
	stopMarks  func() // nil without VideoActions

	// For OnFrame.
	fn     func(ScreencastFrame)
	secret <-chan struct{} // never closed when secrets are allowed
	pace   time.Duration   // the least time between two pictures

	mu     sync.Mutex
	newest *driver.FilmFrame // that nobody has got yet
	busy   bool              // deliver runs, or comes
	over   bool
	err    error // why there are no more pictures
}

// Start begins to record. It needs VideoFile or OnFrame, or both. A page has one Screencast at a
// time, beside those of RecordVideo and of a trace.
//
// Nothing can cover a secret in a picture. So it ends when the context gets to know one, as with
// RecordVideo, and Stop says so. VideoWithSecrets changes that.
func (s *Screencast) Start(ctx context.Context, opts ...ScreencastOption) error {
	const op = "start screencast"
	p := s.page
	cfg := screencastConfig{video: newVideoConfig(nil), quality: 90}
	for _, o := range opts {
		o.applyScreencast(&cfg)
	}
	return p.around(ctx, op, "", func(ctx context.Context) error {
		err := cfg.check()
		if err == nil {
			err = p.startCast(ctx, cfg)
		}
		if err != nil {
			return p.fail(op, "", nil, "", p.goneOr(err))
		}
		return nil
	})
}

func (c *screencastConfig) check() error {
	if c.path == "" && c.fn == nil {
		return fmt.Errorf("%w: nothing gets the pictures: add VideoFile or OnFrame", ErrInvalid)
	}
	if ext := strings.ToLower(filepath.Ext(c.path)); c.path != "" {
		if ext != videoExt && ext != ".webm" || c.video.format != "" && ext != "."+c.video.format {
			return fmt.Errorf("%w: VideoFile %q: the video is %s", ErrInvalid, c.path, cmp.Or(c.video.format, "mp4 or webm"))
		}
		c.video.format = ext[1:]
	}
	if c.quality < 0 || c.quality > 100 {
		return fmt.Errorf("%w: FrameQuality of %d: use 0 to 100", ErrInvalid, c.quality)
	}
	return c.video.check()
}

func (p *Page) startCast(ctx context.Context, cfg screencastConfig) error {
	if err := p.cast.turn.take(ctx); err != nil {
		return err
	}
	defer p.cast.turn.give()
	if p.cast.now != nil {
		return fmt.Errorf("%w: the screencast has started already: call Stop first", ErrInvalid)
	}
	if !cfg.video.withSecrets && isClosed(p.context.secretKnown) {
		return errCastSecret
	}
	c := &casting{page: p, path: cfg.path}
	if cfg.path != "" {
		p.browser.mu.Lock()
		c.video = p.startVideo(cfg.video)
		p.browser.mu.Unlock()
		if isClosed(c.video.over) { // it cannot begin
			return c.video.err
		}
	}
	if cfg.fn != nil {
		if err := c.watch(ctx, cfg); err != nil {
			if c.video != nil {
				c.video.drop()
			}
			return err
		}
	}
	if style := cfg.video.actions; style != nil {
		p.browser.mu.Lock()
		c.stopMarks = p.markActions(style)
		p.browser.mu.Unlock()
		p.context.watchMarks()
	}
	p.cast.now = c
	return nil
}

var errCastSecret = errors.New("the context knows a secret, and a picture cannot cover it: use VideoWithSecrets to go on")

// watch gives the pictures to the function of the program.
func (c *casting) watch(ctx context.Context, cfg screencastConfig) error {
	watchable, able := c.page.driver.(driver.Watchable)
	if !able {
		return fmt.Errorf("%w: this browser gives no pictures of a page while it works", ErrUnsupported)
	}
	var secret <-chan struct{} // never closed when secrets are allowed
	if !cfg.video.withSecrets {
		secret = c.page.context.secretKnown
	}
	c.secret, c.fn, c.pace = secret, cfg.fn, time.Second/time.Duration(cfg.video.rate)
	c.page.browser.mu.Lock()
	film := driver.Film{Size: c.page.videoSize(cfg.video), Quality: cfg.quality}
	c.page.browser.mu.Unlock()
	stop, err := watchable.Watch(ctx, film, c.onFrame)
	if err != nil {
		return c.page.driverError(err)
	}
	c.stopFrames = stop
	return nil
}

// onFrame keeps the newest picture for the function. It asks for the next one at once: the browser
// forgets what changes before that, so the last picture would not be how the page looks.
func (c *casting) onFrame(e driver.FilmFrame) {
	e.Next()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.newest = &e
	if !c.busy {
		c.busy = true
		c.queue.mustRun(c.deliver)
	}
}

// deliver gives the newest picture to the function, and comes again after the pace.
func (c *casting) deliver() {
	c.mu.Lock()
	if isClosed(c.secret) && !c.over {
		c.over, c.err = true, errCastSecret
	}
	e := c.newest
	c.newest = nil
	if e == nil || c.over {
		c.busy = false
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()
	// The queue has one call at a time, so this one waits for the function too.
	time.AfterFunc(c.pace, func() { c.queue.mustRun(c.deliver) })
	c.fn(ScreencastFrame{JPEG: e.JPEG, Time: e.Drawn, Width: e.Size.Width, Height: e.Size.Height})
}

// Stop ends what Start has begun and writes the file of VideoFile. It works after the page was
// closed too. Without Start it does nothing. ErrVideoCut means the same as for Video.SaveAs.
//
// OnFrame gets no new picture after Stop. A call that has begun can still run, because Stop can be
// called from its function.
func (s *Screencast) Stop(ctx context.Context) error {
	const op = "stop screencast"
	p := s.page
	return p.around(ctx, op, "", func(ctx context.Context) error {
		if err := p.stopCast(ctx); err != nil {
			return p.fail(op, "", nil, "", err)
		}
		return nil
	})
}

func (p *Page) stopCast(ctx context.Context) error {
	if err := p.cast.turn.take(ctx); err != nil {
		return err
	}
	defer p.cast.turn.give()
	c := p.cast.now
	if c == nil {
		return nil
	}
	c.mu.Lock()
	c.over = true
	err := c.err
	c.mu.Unlock()
	if c.stopFrames != nil {
		c.stopFrames()
		c.stopFrames = nil
	}
	if c.stopMarks != nil {
		c.stopMarks()
		c.stopMarks = nil
	}
	if c.video != nil {
		c.video.end()
		select {
		case <-c.video.over:
		case <-ctx.Done():
			return ctx.Err() // Stop can be called again
		}
		saved := c.save(ctx)
		if ctx.Err() != nil && saved != nil {
			return saved // here too
		}
		err = cmp.Or(saved, err)
	}
	p.cast.now = nil
	return err
}

func (c *casting) save(ctx context.Context) error {
	in, err := c.video.Open(ctx)
	if err != nil {
		return c.video.err
	}
	err = writeFile(c.path, func(out io.Writer) error { _, err := io.Copy(out, in); return err })
	return errors.Join(cmp.Or(err, in.Close()), c.video.forget(ctx)) // ErrVideoCut says that all is written
}
