package chromium

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/chromium/cdp"
	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// recording is a video that the browser encodes, as AV1. It has a session of its own: one
// session can make one video, and that of the page ends when its renderer crashes.
type recording struct {
	root  *cdp.Session
	video driver.Video

	page    *Page
	begun   chan struct{} // closed when the fields below are there
	session *cdp.Session
	stream  string
	err     error // why there is no video
}

// Record is a part of driver.Recorder.
func (p *Page) Record(v driver.Video) driver.Recording {
	p.mu.Lock()
	defer p.mu.Unlock()
	r := &recording{root: p.browser.root, page: p, video: v, begun: make(chan struct{})}
	if p.top.net.on {
		r.begin(p, func() {})
	} else {
		p.recordings = append(p.recordings, r) // the set-up has it
	}
	return r
}

// beginRecordings runs then when the browser has the commands of all recordings. Do not wait
// for the first bytes here: a popup that has not run sends none, and in a video that has a
// picture from before, the times of the next ones are wrong.
func (s *session) beginRecordings(then func()) {
	p := s.page
	if s.parent != nil || len(p.recordings) == 0 {
		then()
		return
	}
	first := p.recordings[0]
	p.recordings = p.recordings[1:]
	first.begin(p, func() { p.change(func() { s.beginRecordings(then) }) })
}

// begin runs then on the dispatcher when the browser has the command, whatever comes of it.
func (r *recording) begin(p *Page, then func()) {
	r.root.Send("Target.attachToTarget", params{"targetId": p.id, "flatten": true}, func(raw json.RawMessage, err error) {
		defer then()
		if err != nil {
			r.err = translate(err)
			close(r.begun)
			return
		}
		r.session = p.browser.conn.Session(decode[struct {
			SessionID string `json:"sessionId"`
		}](raw).SessionID)
		r.start(time.Now().Add(commitLimit))
	})
}

// start asks for the video. While a document commits, the browser refuses that, so start asks
// again until the limit.
func (r *recording) start(limit time.Time) {
	r.session.Send("Page.startScreenRecording", params{
		"maxWidth": r.video.Size.Width, "maxHeight": r.video.Size.Height, "frameRate": r.video.Rate,
	}, func(raw json.RawMessage, err error) {
		if isCommitting(err) && time.Now().Before(limit) {
			time.AfterFunc(20*time.Millisecond, func() { r.start(limit) })
			return
		}
		r.stream, r.err = decode[struct {
			Stream string `json:"stream"`
		}](raw).Stream, translate(err)
		close(r.begun)
	})
}

// ready waits until the recording has begun.
func (r *recording) ready(ctx context.Context) error {
	select {
	case <-r.begun:
		return r.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Copy is a part of driver.Recording.
func (r *recording) Copy(ctx context.Context, to io.Writer) error {
	if err := r.ready(ctx); err != nil {
		return err
	}
	err := copyStream(ctx, r.session, r.stream, to)
	if refused, ok := errors.AsType[*driver.Refused](err); ok && strings.Contains(refused.Text, "Read failed") {
		return nil // the browser has not written anything yet
	}
	return err
}

// Stop is a part of driver.Recording.
func (r *recording) Stop(ctx context.Context, to io.Writer) (rest time.Duration, err error) {
	if err := r.ready(ctx); err != nil {
		return 0, err
	}
	var shown time.Time
	if to == nil {
		to = io.Discard
	} else if shown, err = r.awaitPicture(ctx, to); err != nil {
		return 0, err
	}
	rest = -1
	if !shown.IsZero() {
		rest = time.Since(shown)
	}
	if err := r.session.Call(ctx, "Page.stopScreenRecording", nil, nil); err != nil {
		return 0, translate(err)
	}
	if err := r.Copy(ctx, to); err != nil {
		return 0, err
	}
	r.session.Send("IO.close", params{"handle": r.stream}, nil)
	r.root.Send("Target.detachFromTarget", params{"sessionId": r.session.ID()}, nil)
	return rest, nil
}

// The recorder of the browser takes a picture when the page draws, but at most one in each period
// of the frame rate, and the end of the recording throws away what is on its way to the encoder.
// So the last change of a page that ends right after it was in 1 of 4 videos. Nothing tells what
// the encoder has. These times bound how long the end waits:
const (
	// The recorder looks again after a second when it does not find at once where a new document
	// is drawn, which is so for one of ten documents on a busy machine.
	documentDelay = 1200 * time.Millisecond
	// A page draws nothing while its script computes or a dialog is open. Then the recorder still
	// takes what is on the screen, once in a second, and has it after two.
	drawLimit = 2500 * time.Millisecond
)

// aTask is over when the page has done a task. The clock of a test does not stop it, as a timer.
const aTask = `new Promise(done => { const c = new MessageChannel(); c.port1.onmessage = () => done(0); c.port2.postMessage(0) })`

// awaitPicture copies what is there, and waits until the video has what the page shows. A picture
// that the encoder got after shown has it. shown is zero when nothing tells what the page shows.
func (r *recording) awaitPicture(ctx context.Context, to io.Writer) (shown time.Time, err error) {
	if err := r.Copy(ctx, to); err != nil {
		return shown, err // the page is gone
	}
	r.page.mu.Lock()
	rest := documentDelay - time.Since(r.page.documentAt)
	r.page.mu.Unlock()
	if err := pause(ctx, rest); err != nil {
		return shown, err
	}
	// The first drawing has the last change of the page. The recorder can leave it out when it
	// has just taken another one, but not the second. That is with the encoder when the third
	// one is over, which takes the same way.
	limited, cancel := context.WithTimeout(ctx, drawLimit)
	defer cancel()
	began := time.Now()
	var runs atomic.Bool // the page does its tasks. A script of ours runs even within one that never ends
	r.session.Send("Runtime.evaluate", params{"expression": aTask, "awaitPromise": true}, func(_ json.RawMessage, err error) { runs.Store(err == nil) })
	for i := range 3 {
		if i == 1 {
			err = pause(limited, time.Second/time.Duration(r.video.Rate)+time.Millisecond)
		}
		if err == nil {
			err = r.draw(limited)
		}
		switch {
		case ctx.Err() != nil:
			return shown, ctx.Err()
		case err != nil && i == 0 && !runs.Load(): // it can draw nothing new, so what was on the screen has to do
			return began, nil
		case err != nil:
			return shown, nil
		case i == 0:
			shown = time.Now()
		}
	}
	return shown, nil
}

// draw makes the page draw all of its window, and returns when that is on the screen. The picture
// is not needed: in this session no size is emulated, so the page does not notice.
func (r *recording) draw(ctx context.Context) error {
	for {
		err := r.session.Call(ctx, "Page.captureScreenshot", params{"format": "jpeg", "quality": 0, "optimizeForSpeed": true}, nil)
		if err = translate(err); !hasNoFrame(err) && !isCommitting(err) {
			return err
		}
		if err := pause(ctx, 20*time.Millisecond); err != nil {
			return err
		}
	}
}

func isCommitting(err error) bool {
	return err != nil && strings.Contains(err.Error(), "Not attached to an active page")
}

func pause(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
