package saltimbanque

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/mp4"
)

// Video is the recording of a page. See RecordVideo.
//
//saltimbanquetest:wrap nil
type Video struct {
	page *Page
	path string
	cfg  videoConfig
	size driver.Size // of the largest picture

	dropped  atomic.Bool // nobody wants to see it
	stopOnce sync.Once
	stopping chan struct{} // closed when somebody wants the end
	over     chan struct{} // closed when the file is complete, or never will be
	err      error         // why there is no file; set before over closes
	cut      error         // why its end can be missing; set before over closes
	file     mp4.File      // what the browser has made; set before over closes

	turn    turn // for the fields below, and for the files
	deleted bool
	made    string // the file of VideoFormat, when there is one
}

type videoConfig struct {
	format      string      // empty for that of the browser
	size        driver.Size // zero for that of the page
	rate        int
	withSecrets bool
	actions     *ActionStyle // nil when they are not shown
	most        int64        // bytes; 0 for no limit
}

// VideoOption changes RecordVideo or Screencast.Start.
type VideoOption interface {
	ScreencastOption
	applyVideo(*videoConfig)
}

type videoOption func(*videoConfig)

func (o videoOption) applyVideo(c *videoConfig)           { o(c) }
func (o videoOption) applyScreencast(c *screencastConfig) { o(&c.video) }

// The largest video without VideoSize, and the largest one that VideoSize can ask for.
const (
	defaultVideoSide = 1920
	maxVideoSide     = 4096
)

// RecordVideo records every page of the context into a file of its own, popups too. The browser
// does it by itself: an mp4 file with AV1, which has sharp text and takes about 30 KB for each
// second in which the page moves, and next to nothing while it rests. Chrome, Edge and
// Firefox play it, and Safari on machines that have a decoder for it.
//
//	page, err := browser.NewPage(ctx, saltimbanque.RecordVideo())
//	if err != nil {
//		return err
//	}
//	if _, err := page.Goto(ctx, "https://example.com"); err != nil {
//		return err
//	}
//	return errors.Join(page.Close(), page.Video().SaveAs(ctx, "visit.mp4"))
//
// Nothing can cover a secret in a video. So when the context gets to know one, by AddSecrets,
// the option Secret or HTTP credentials, the recording ends and is deleted, and SaveAs says
// so. VideoWithSecrets changes that.
func RecordVideo(opts ...VideoOption) ContextOption {
	return contextOption(func(c *contextConfig) {
		cfg := newVideoConfig(opts)
		c.video = &cfg
	})
}

func newVideoConfig(opts []VideoOption) videoConfig {
	cfg := videoConfig{rate: 25}
	for _, o := range opts {
		o.applyVideo(&cfg)
	}
	return cfg
}

// VideoSize makes the picture fit into this size, in the shape of the page. The default is the
// size that the page has when it opens, up to 1920 by 1920. A smaller picture blurs small text.
// Half the width and height take about half the bytes.
func VideoSize(width, height int) VideoOption {
	return videoOption(func(c *videoConfig) { c.size = driver.Size{Width: width, Height: height} })
}

// VideoFormat is the kind of the file: "mp4", which the browser makes and which is the default, or
// "webm" with VP9. The browser records in the same way for both. Then SaveAs, Open and
// Screencast.Stop convert the file with the program ffmpeg, which has to be there from the start:
// in PATH, or at the path in the variable SALTIMBANQUE_FFMPEG. See Video.Export for other files.
func VideoFormat(name string) VideoOption {
	return videoOption(func(c *videoConfig) { c.format = name })
}

// FPS sets how many pictures a second of the video has at most, 25 by default.
func FPS(n int) VideoOption {
	return videoOption(func(c *videoConfig) { c.rate = n })
}

// VideoActions shows each action on the page before it happens, as Screencast.ShowActions does.
// The actions take longer, and so does the test.
func VideoActions(style ActionStyle) VideoOption {
	return videoOption(func(c *videoConfig) { c.actions = &style })
}

// VideoWithSecrets goes on recording when the context knows secrets. Everybody who gets the
// video sees what the page shows of them. A password field shows dots.
func VideoWithSecrets() VideoOption {
	return videoOption(func(c *videoConfig) { c.withSecrets = true })
}

func (c *videoConfig) check() error {
	if s := c.size; s != (driver.Size{}) && (s.Width < 2 || s.Height < 2 || s.Width > maxVideoSide || s.Height > maxVideoSide) {
		return fmt.Errorf("%w: VideoSize of %d by %d: use 2 to %d", ErrInvalid, s.Width, s.Height, maxVideoSide)
	}
	if c.rate < 1 || c.rate > 60 {
		return fmt.Errorf("%w: FPS of %d: use 1 to 60", ErrInvalid, c.rate)
	}
	switch c.format {
	case "", "mp4":
	case "webm":
		if _, err := findFFmpeg(".webm"); err != nil {
			return err
		}
	default:
		return fmt.Errorf("%w: VideoFormat %q: use mp4 or webm, and Video.Export for a gif", ErrInvalid, c.format)
	}
	if c.actions != nil {
		return c.actions.check()
	}
	return nil
}

// Video returns the recording of the page, or nil without the option RecordVideo.
func (p *Page) Video() *Video { return p.video }

const (
	// videoPace is how often a video is copied out of the browser. What was not copied is lost
	// when the browser crashes or the page closes itself.
	videoPace = time.Second
	// videoLimit bounds each copy, and how long the close of a page waits for the last one.
	videoLimit = 10 * time.Second
)

// startVideo records the page from now on. The caller holds browserState.mu.
func (p *Page) startVideo(cfg videoConfig) *Video {
	c := p.context
	v := &Video{page: p, cfg: cfg, size: p.videoSize(cfg), stopping: make(chan struct{}), over: make(chan struct{}), turn: newTurn()}
	recorder, able := p.driver.(driver.Recorder)
	switch {
	case !able:
		v.err = fmt.Errorf("%w: this browser makes no videos", ErrUnsupported)
	case !cfg.withSecrets && isClosed(c.secretKnown):
		v.err = errVideoSecret
	default:
		v.path = filepath.Join(p.browser.host.workspace(), "video-"+rand.Text()+videoExt)
		c.videos = append(c.videos, v)
		go v.record(recorder.Record(driver.Video{Size: v.size, Rate: cfg.rate}))
		return v
	}
	close(v.over)
	return v
}

// videoSize runs with browserState.mu held.
func (p *Page) videoSize(cfg videoConfig) driver.Size {
	if cfg.size != (driver.Size{}) {
		return cfg.size
	}
	return driver.Size{Width: videoSide(p.own.size.Width), Height: videoSide(p.own.size.Height)}
}

// videoSide returns a side of the picture for a side of the page, which is 0 when the page has
// the size of its window.
func videoSide(page int) int { return min(max(cmp.Or(page, defaultVideoSide), 2), defaultVideoSide) }

func isClosed(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

var (
	errVideoSecret = fmt.Errorf("%w, and the context knows one, so the recording has ended and is deleted: use VideoWithSecrets to keep it", ErrVideoSecret)
	errVideoLost   = errors.New("the page was gone before the browser had written a part of the video, which it does every few seconds: end the page with Page.Close or BrowserContext.Close, which wait for the video")
	errVideoEmpty  = errors.New("the page has shown nothing")
	errVideoGone   = errors.New("the video was deleted")
)

// record copies the video into its file until it is over.
func (v *Video) record(from driver.Recording) {
	defer close(v.over)
	out, err := os.Create(v.path)
	if err == nil {
		err = errors.Join(v.copyAll(from, out), out.Close())
	}
	if err != nil {
		v.err = errors.Join(err, os.Remove(v.path))
	}
}

// fence is a file that takes no more than most bytes, or all when that is 0.
type fence struct {
	*os.File
	most, has int64
}

func (f *fence) Write(data []byte) (int, error) {
	if f.has += int64(len(data)); f.isFull() {
		return 0, tooLarge(f.most)
	}
	return f.File.Write(data)
}

func (f *fence) isFull() bool { return f.most > 0 && f.has > f.most }

func tooLarge(most int64) error {
	return fmt.Errorf("%w: it has more than %.4g MiB", ErrVideoTooLarge, float64(most)/(1<<20))
}

func (v *Video) copyAll(from driver.Recording, file *os.File) error {
	out := &fence{File: file, most: v.cfg.most}
	var secret <-chan struct{} // never closed when secrets are allowed
	if !v.cfg.withSecrets {
		secret = v.page.context.secretKnown
	}
	pace := time.NewTicker(videoPace)
	defer pace.Stop()
	for goOn := true; goOn; {
		select {
		case <-secret:
			goOn = false
		case <-v.stopping:
			goOn = false
		case <-v.page.goneCh: // after a crash, the rest is still there
			goOn = false
		case <-pace.C:
			goOn = limited(func(ctx context.Context) error { return from.Copy(ctx, out) }) == nil
		}
	}
	var rest io.Writer = out
	if isClosed(secret) || v.dropped.Load() || out.isFull() {
		rest = nil
	}
	var fresh time.Duration
	cut := limited(func(ctx context.Context) (err error) { fresh, err = from.Stop(ctx, rest); return err })
	switch {
	case isClosed(secret):
		return errVideoSecret
	case out.isFull():
		return tooLarge(out.most)
	case rest == nil:
		return errVideoGone
	}
	if _, ofFile := errors.AsType[*fs.PathError](cut); ofFile {
		return cut // the disk is full
	}
	made, err := mp4.Finish(file, v.cfg.rate)
	v.file = made
	switch {
	case err != nil:
		return err
	case made.Parts > 0:
		gone := isClosed(v.page.goneCh)
		for _, kind := range []error{driver.ErrClosed, driver.ErrCrashed, driver.ErrWorldEnded} {
			gone = gone || errors.Is(cut, kind)
		}
		switch {
		case gone: // before its video had ended, see SaveAs
		case cut != nil:
			v.cut = fmt.Errorf("%w: the browser did not end the recording: %w", ErrVideoCut, cut)
		case fresh < 0:
			v.cut = fmt.Errorf("%w: the page did not draw its last change in time", ErrVideoCut)
		case made.Still > fresh:
			v.cut = fmt.Errorf("%w: the browser took its last picture %v before the end", ErrVideoCut, made.Still.Round(time.Millisecond))
		}
		return nil
	case cut == nil:
		return errVideoEmpty
	}
	if refused, ok := errors.AsType[*driver.Refused](cut); ok {
		if strings.Contains(refused.Text, "wasn't found") {
			return fmt.Errorf("%w: this version of the browser makes no video, that of \"saltimbanque install\" does: %w", ErrUnsupported, cut)
		}
		return fmt.Errorf("the browser did not film the page: %w", cut)
	}
	if errors.Is(cut, context.DeadlineExceeded) {
		return fmt.Errorf("the browser did not hand the video over within %v, so the machine has too much to do: %w", videoLimit, cut)
	}
	return errVideoLost
}

func limited(fn func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), videoLimit)
	defer cancel()
	return fn(ctx)
}

// end asks for the end of the recording. It does not wait.
func (v *Video) end() { v.stopOnce.Do(func() { close(v.stopping) }) }

// drop ends the recording and throws it away, which takes less time.
func (v *Video) drop() {
	v.dropped.Store(true)
	v.end()
}

// allVideos returns the recordings of all pages that the context had.
func (c *BrowserContext) allVideos() []*Video {
	c.browser.mu.Lock()
	defer c.browser.mu.Unlock()
	return slices.Clone(c.videos)
}

// forget throws away a video whose copy somebody has got.
func (v *Video) forget(ctx context.Context) error {
	c := v.page.context
	c.browser.mu.Lock()
	c.videos = without(c.videos, v)
	c.browser.mu.Unlock()
	return v.Delete(ctx)
}

// endVideos ends the recordings of the page.
func (p *Page) endVideos() {
	endVideos(slices.DeleteFunc(p.context.allVideos(), func(v *Video) bool { return v.page != p })...)
}

// endVideos ends those recordings and waits until their files are complete.
func endVideos(list ...*Video) {
	for _, v := range list {
		v.end()
	}
	for _, v := range list {
		<-v.over
	}
}

// Ext returns the extension of the file, ".mp4", or that of VideoFormat.
func (v *Video) Ext() string { return "." + cmp.Or(v.cfg.format, videoExt[1:]) }

const videoExt = ".mp4" // of what the browser makes

// SaveAs waits until the page is closed and copies the video. It makes the directories that are
// missing. The path must have the extension of Ext. It works until the browser is closed.
//
// The video is there whatever has happened to the page. After a crash of the browser, or when the
// page has closed itself, its last seconds are missing. When nothing proves that the video shows
// the last change of a page that you have closed, which takes a very busy machine, SaveAs saves it
// and returns an error that matches ErrVideoCut.
func (v *Video) SaveAs(ctx context.Context, path string) error {
	const op = "save the video"
	if ext := filepath.Ext(path); !strings.EqualFold(ext, v.Ext()) {
		return v.fail(op, fmt.Errorf("%w: the video is %s, and the path ends in %q", ErrInvalid, v.Ext(), ext))
	}
	in, err := v.open(ctx, op)
	if err != nil {
		return err
	}
	err = writeFile(path, func(out io.Writer) error { _, err := io.Copy(out, in); return err })
	if err = cmp.Or(err, in.Close()); err != nil {
		return v.fail(op, err)
	}
	return nil
}

// openVideo is a video that somebody reads.
type openVideo struct {
	*os.File
	cut error
}

func (o openVideo) Close() error { return errors.Join(o.File.Close(), o.cut) }

// Open waits until the page is closed and opens the video. The Close of what it returns says when
// the end can be missing, as SaveAs does.
func (v *Video) Open(ctx context.Context) (io.ReadCloser, error) {
	return v.open(ctx, "open the video")
}

func (v *Video) open(ctx context.Context, op string) (io.ReadCloser, error) {
	if err := v.wait(ctx); err != nil {
		return nil, v.fail(op, err)
	}
	if err := v.turn.take(ctx); err != nil {
		return nil, v.fail(op, err)
	}
	defer v.turn.give()
	if v.deleted {
		return nil, v.fail(op, errVideoGone)
	}
	path, err := v.played(ctx)
	if err != nil {
		return nil, v.fail(op, err)
	}
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		err = fmt.Errorf("%w, and its videos with it: save them before", ErrClosed)
	}
	if err != nil {
		return nil, v.fail(op, err)
	}
	return openVideo{f, v.cut}, nil
}

// wait returns when the file is complete, or the reason why there is none.
func (v *Video) wait(ctx context.Context) error {
	ctx, cancel := v.page.actionContext(ctx)
	defer cancel()
	select {
	case <-v.over:
		return v.err
	case <-ctx.Done():
	}
	if isClosed(v.over) { // both
		return v.err
	}
	return fmt.Errorf("the page is still open, and its video ends with it: close it first: %w", ctx.Err())
}

// Delete waits until the page is closed and deletes the video. Without it, the video goes away
// with the browser.
func (v *Video) Delete(ctx context.Context) error {
	const op = "delete the video"
	if err := v.wait(ctx); err != nil {
		if isClosed(v.over) {
			return nil // there is none
		}
		return v.fail(op, err)
	}
	if err := v.turn.take(ctx); err != nil {
		return v.fail(op, err)
	}
	defer v.turn.give()
	v.deleted = true
	err := removeIfThere(v.path)
	if v.made != "" {
		err = errors.Join(err, removeIfThere(v.made))
	}
	if err != nil {
		return v.fail(op, err)
	}
	return nil
}

func (v *Video) fail(op string, err error) error {
	return v.page.fail(op, "", nil, "", err)
}
