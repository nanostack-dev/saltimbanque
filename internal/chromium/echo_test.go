package chromium

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/chromium/cdp"
	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

const draw = "Page.captureScreenshot"

// answeringBrowser returns a page of a browser that is only an echo: each command gets the
// answer true, and no event ever comes. It refuses each command of notYet once, as while a
// document commits, or a busy machine has no frame for a picture.
func answeringBrowser(t *testing.T, notYet ...string) *Page {
	t.Helper()
	messages, theirs := io.Pipe()
	commands, ours := io.Pipe()
	go func() {
		defer theirs.Close()
		for in := bufio.NewReader(commands); ; {
			raw, err := in.ReadBytes(0)
			if err != nil {
				return
			}
			var c struct {
				ID        int64  `json:"id"`
				SessionID string `json:"sessionId"`
				Method    string `json:"method"`
			}
			if err := json.Unmarshal(raw[:len(raw)-1], &c); err != nil {
				t.Error(err)
				return
			}
			if i := slices.Index(notYet, c.Method); i >= 0 {
				notYet = slices.Delete(notYet, i, i+1)
				why := "Not attached to an active page"
				if c.Method == draw {
					why = "Unable to capture screenshot"
				}
				fmt.Fprintf(theirs, `{"id":%d,"sessionId":%q,"error":{"code":-32000,"message":%q}}`+"\x00", c.ID, c.SessionID, why)
				continue
			}
			fmt.Fprintf(theirs, `{"id":%d,"sessionId":%q,"result":{"eof":true,"result":{"type":"boolean","value":true}}}`+"\x00", c.ID, c.SessionID)
		}
	}()
	conn := cdp.NewConn(messages, ours, nil)
	b := &Browser{conn: conn, root: conn.Root(), options: driver.Connection{Commands: ours, Sink: func(driver.PageID, ...driver.Event) {}}}
	t.Cleanup(func() {
		commands.Close()
		<-b.conn.Done()
	})
	p := newPage(&Context{browser: b, files: map[driver.DownloadID]bool{}}, b.conn.Session("page"), "1")
	p.main.worlds[driver.Utility] = &World{session: p.top.cdp, ended: make(chan struct{}), frame: p.main}
	return p
}

// The process of an iframe can end between the start of a drag and its data. The session of
// the page goes on then.
func TestCrashOfAnIframeDuringDrag(t *testing.T) {
	p := answeringBrowser(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	time.AfterFunc(50*time.Millisecond, func() {
		p.browser.conn.Post(func() { p.change(func() { p.crashed("") }) })
	})
	err := p.Dispatch(ctx, "", driver.InputEvent{Kind: driver.MouseMove, Buttons: driver.Left})
	if !errors.Is(err, driver.ErrCrashed) {
		t.Errorf("got %v", err)
	}
}

// Nothing tells that a page has closed when its browser ends in that moment.
func TestCloseWhileTheBrowserEnds(t *testing.T) {
	p := answeringBrowser(t)
	closed := make(chan error, 1)
	go func() { closed <- p.Close(t.Context()) }()
	time.Sleep(50 * time.Millisecond) // the browser has answered
	start := time.Now()
	p.browser.options.Commands.Close()
	if err := <-closed; err != nil {
		t.Error(err)
	}
	if d := time.Since(start); d > closeAgain/2 {
		t.Errorf("the close took %s longer", d)
	}
}

// Nobody can cancel a download of a page that was refused, so its file must be one that the
// sweep removes.
func TestDownloadOfADiscardedPage(t *testing.T) {
	p := answeringBrowser(t)
	p.browser.pages = map[driver.PageID]*Page{p.id: p}
	p.browser.onDownloadBegin(downloadBeginEvent{FrameID: p.main.id, GUID: "a"})
	p.Discard()
	p.browser.onDownloadBegin(downloadBeginEvent{FrameID: p.main.id, GUID: "b"})
	if files := p.context.files; len(files) != 1 || !files["a"] {
		t.Errorf("files that stay: %v", files)
	}
}

// On a busy machine, the first document of a new page can still commit when the video begins.
func TestVideoBeginsWhileADocumentCommits(t *testing.T) {
	const start = "Page.startScreenRecording"
	p := answeringBrowser(t, start, start)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	p.recordings = []*recording{{root: p.browser.root, page: p, begun: make(chan struct{})}}
	r := p.recordings[0]
	r.begin(p, func() {})
	if err := r.ready(ctx); err != nil {
		t.Error(err)
	}
}

// A page whose scripts run but that never draws does not tell what it shows, so nothing proves that
// its video has the last change.
func TestVideoOfAPageThatDoesNotDraw(t *testing.T) {
	for name, c := range map[string]struct {
		refused int // drawings
		proven  bool
	}{"draws later": {2, true}, "never": {10000, false}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := answeringBrowser(t, slices.Repeat([]string{draw}, c.refused)...)
			r := &recording{root: p.browser.root, page: p, video: driver.Video{Rate: 25}, begun: make(chan struct{})}
			r.begin(p, func() {})
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			rest, err := r.Stop(ctx, io.Discard)
			if err != nil || (rest >= 0) != c.proven {
				t.Errorf("rest %v, %v", rest, err)
			}
		})
	}
}

// A busy machine had no frame three times in a row.
func TestScreenshotWithoutAFrame(t *testing.T) {
	p := answeringBrowser(t, slices.Repeat([]string{draw}, 10)...)
	if _, err := p.Screenshot(t.Context(), driver.Shot{}); err != nil {
		t.Error(err)
	}
}
