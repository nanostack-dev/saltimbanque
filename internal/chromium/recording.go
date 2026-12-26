package chromium

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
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
		if err != nil && strings.Contains(err.Error(), "Not attached to an active page") && time.Now().Before(limit) {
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
func (r *recording) Stop(ctx context.Context, to io.Writer) error {
	if err := r.ready(ctx); err != nil {
		return err
	}
	if to == nil {
		to = io.Discard
	} else if err := r.awaitPicture(ctx, to); err != nil {
		return err
	}
	if err := r.session.Call(ctx, "Page.stopScreenRecording", nil, nil); err != nil {
		return translate(err)
	}
	if err := r.Copy(ctx, to); err != nil {
		return err
	}
	r.session.Send("IO.close", params{"handle": r.stream}, nil)
	r.root.Send("Target.detachFromTarget", params{"sessionId": r.session.ID()}, nil)
	return nil
}

// pictureDelay is how long the browser can take until a video shows a new document. It looks
// again after a second when it does not find at once where the page is drawn, which is so for one
// of ten documents on a busy machine.
const pictureDelay = 1200 * time.Millisecond

// awaitPicture copies what is there, and waits until the last document is in the video.
func (r *recording) awaitPicture(ctx context.Context, to io.Writer) error {
	if err := r.Copy(ctx, to); err != nil {
		return err // the page is gone
	}
	r.page.mu.Lock()
	rest := pictureDelay - time.Since(r.page.documentAt)
	r.page.mu.Unlock()
	if rest <= 0 {
		return nil
	}
	timer := time.NewTimer(rest)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
