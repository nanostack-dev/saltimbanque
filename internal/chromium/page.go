package chromium

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/chromium/cdp"
	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// Page is a tab with all its processes.
type Page struct {
	browser *Browser
	context *Context
	id      driver.PageID // of the target
	world   string        // name of the isolated world
	hidden  bool          // answer each request with an empty document
	top     *session
	crash   chan struct{} // closed when PageCrashed was delivered
	closed  chan struct{} // closed when PageClosed was delivered

	// Used by one Dispatch at a time.
	drag    json.RawMessage      // data of the native drag under way
	dragAt  driver.Point         // where it is
	dragged chan json.RawMessage // holds the data of the last drag that the page started

	// mu guards the rest. Only the receiver of events changes what the frames are.
	mu         sync.Mutex
	main       *frame
	frames     map[driver.FrameID]*frame
	sessions   map[string]*session // by target id; the page itself included
	net        network
	watch      driver.Watch
	settings   driver.Settings
	scripts    []driver.InitScript
	film       *driver.Film // nil when nobody wants pictures
	unanswered int          // commands of Apply, SetWatch and SetScripts
	applied    []func()     // to call when all of them have an answer
	popupSize  driver.Size  // asked by the last window.open, until its popup is there
	dialog     *openDialog  // nil without one
	dialogs    int          // so far
	failure    error        // the first one of the set-up
	ready      bool         // PageReady was sent
	gone       bool         // closed or crashed
	discarded  bool
	recordings []*recording // to begin before the page runs
	documentAt time.Time    // when the last document came, see documentDelay

	events []driver.Event  // that this change has caused
	ended  []chan struct{} // to close when the engine knows them
}

var (
	_ driver.Page      = (*Page)(nil)
	_ driver.Recorder  = (*Page)(nil)
	_ driver.Printer   = (*Page)(nil)
	_ driver.Remote    = (*Page)(nil)
	_ driver.Coverer   = (*Page)(nil)
	_ driver.Watchable = (*Page)(nil)
)

// newPage returns the page of a target that waits for its debugger.
func newPage(c *Context, top *cdp.Session, targetID string) *Page {
	p := &Page{
		browser: c.browser, context: c, id: driver.PageID(targetID), world: "saltimbanque-" + rand.Text(),
		crash: make(chan struct{}), closed: make(chan struct{}), dragged: make(chan json.RawMessage, 1),
		main:   &frame{id: driver.FrameID(targetID)}, // the real id arrives with the frame tree
		frames: map[driver.FrameID]*frame{}, sessions: map[string]*session{},
	}
	p.net = newNetwork(&p.mu, p.tell)
	p.net.frameOf = p.frameOf
	p.frames[p.main.id] = p.main
	p.top = newSession(p, top, targetID)
	return p
}

// Close does not run beforeunload handlers.
func (p *Page) Close(ctx context.Context) error { return p.browser.closeTarget(ctx, p.id, p.closed) }

// AskToClose is a part of driver.Page.
func (p *Page) AskToClose(ctx context.Context) error { return p.call(ctx, "Page.close", nil, nil) }

// Activate is a part of driver.Page.
func (p *Page) Activate(ctx context.Context) error { return p.call(ctx, "Page.bringToFront", nil, nil) }

// Discard closes the page without waiting.
func (p *Page) Discard() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.discarded = true
	p.browser.discard(p.id)
}

func (p *Page) isDiscarded() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.discarded
}

// close runs when the target is gone.
func (p *Page) close() {
	p.change(func() {
		p.gone = true
		p.top.dispose()
		p.tell(driver.PageClosed{})
	})
	close(p.closed)
}

// change runs fn on the state of the page, and then tells the engine what has happened.
// Only the receiver of events calls it, so the engine hears everything in order. The lock
// is free by then, because the engine may call the driver.
func (p *Page) change(fn func()) {
	p.mu.Lock()
	fn()
	events, ended := p.events, p.ended
	p.events, p.ended = nil, nil
	p.mu.Unlock()
	if len(events) > 0 {
		p.browser.options.Sink(p.id, events...)
	}
	// Not before: whoever sees a call end then finds the new state.
	for _, c := range ended {
		close(c)
	}
}

// SetWatch sends each process what changes for it.
func (p *Page) SetWatch(w driver.Watch, done func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	old := p.watch
	if w == old && done == nil {
		return
	}
	p.watch = w
	if done != nil {
		p.applied = append(p.applied, done)
	}
	switch {
	case w.Intercept && !old.Intercept:
		p.net.setIntercepting(true)
	case old.Intercept && !w.Intercept:
		p.browser.conn.Post(func() { p.change(func() { p.net.setIntercepting(p.watch.Intercept) }) })
	}
	for _, s := range p.sessions {
		if s.net.on {
			p.adjust(&s.net, old)
			if now := p.choosers(w); now != p.choosers(old) {
				p.ask(s.cdp, interceptChoosers, params{"enabled": now}, nil)
			}
		}
		for _, worker := range s.workers {
			p.adjust(worker, old)
		}
	}
	p.awaitAnswers()
}

// ask sends a command for which the next done waits. then runs with the lock held.
func (p *Page) ask(to *cdp.Session, method string, args any, then func(json.RawMessage, error)) {
	p.unanswered++
	to.Send(method, args, func(raw json.RawMessage, err error) {
		p.mu.Lock()
		p.unanswered--
		if then != nil {
			then(raw, err)
		}
		p.mu.Unlock()
		p.answered()
	})
}

// awaitAnswers makes sure that done runs when there was nothing to ask.
func (p *Page) awaitAnswers() {
	if p.unanswered == 0 {
		p.browser.conn.Post(p.answered)
	}
}

// adjust sends one process what is new since old.
func (p *Page) adjust(to *source, old driver.Watch) {
	w := p.watch
	keeps := w.Bodies > 0
	if !keeps {
		to.keeps = false
	}
	switch args := networkParams(w); {
	case to.worker == nil:
		if !maps.Equal(args, networkParams(old)) {
			p.ask(to.cdp, "Network.enable", args, func(json.RawMessage, error) { to.keeps = keeps })
		}
	case !to.on && workerNetwork(w), to.on && !maps.Equal(args, networkParams(old)):
		// It stays on, because requests of the worker can still run. Nobody waits for the
		// answer: a worker that computes gives none.
		to.on = true
		to.cdp.Send("Network.enable", args, func(json.RawMessage, error) {
			p.mu.Lock()
			defer p.mu.Unlock()
			to.keeps = p.watch.Bodies > 0
		})
	}
	for _, c := range intercepting(to, old, w) {
		if to.worker != nil {
			to.cdp.Send(c.method, c.args, nil)
			continue
		}
		p.ask(to.cdp, c.method, c.args, nil)
	}
}

// answered tells those who wait for Apply, SetWatch and SetScripts.
func (p *Page) answered() {
	p.mu.Lock()
	var done []func()
	if p.unanswered == 0 {
		done, p.applied = p.applied, nil
	}
	p.mu.Unlock()
	for _, fn := range done {
		fn()
	}
}

// workerNetwork reports whether the workers of a page have to tell of their network.
func workerNetwork(w driver.Watch) bool { return w.Requests || w.Sockets }

// maxRequestBody is the longest body of a request that we want to see. The browser writes
// it twice, as a text and in base64, and cdp has room for that.
const maxRequestBody = 8 << 20

// networkParams tells a renderer how much content of responses to keep, and whether to
// send the bodies of requests. The browser forgets all content when it gets them.
func networkParams(w driver.Watch) params {
	posts := 1 // byte; 0 is no limit
	if w.Requests || w.Bodies > 0 {
		posts = maxRequestBody
	}
	return params{"maxTotalBufferSize": w.Bodies, "maxResourceBufferSize": w.Bodies, "maxPostDataSize": posts}
}

// frameOf returns the frame of a request. The document of an iframe that changes process has
// one that this process does not speak for any more.
func (p *Page) frameOf(from *source, e *requestEvent) (*frame, bool) {
	f := p.frames[e.FrameID]
	switch {
	case e.isDocument():
		if s := p.sessionOf(f); s == nil || s.cdp != from.cdp {
			f = nil
		}
		return f, true
	case f == nil:
		f = from.worker
	}
	return f, f != nil
}

// shows reports whether the frame is in the page. Nobody knows a page that was discarded.
func (p *Page) shows(id driver.FrameID) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return !p.discarded && p.frames[id] != nil
}

func (p *Page) crashed(reason string) {
	if !p.gone {
		p.gone = true
		p.ended = append(p.ended, p.crash)
		p.tell(driver.PageCrashed{Reason: reason})
	}
}

func (p *Page) call(ctx context.Context, method string, args, result any) error {
	return translate(p.top.cdp.Call(ctx, method, args, result))
}

// Navigate opens an address in a frame.
func (p *Page) Navigate(ctx context.Context, f driver.FrameID, url, referer string) (driver.NavigationID, error) {
	p.mu.Lock()
	s := p.sessionOf(p.frames[f])
	p.mu.Unlock()
	if s == nil {
		return "", driver.ErrFrameGone
	}
	args := params{"url": url, "frameId": string(f), "referrerPolicy": "unsafeUrl"}
	if referer != "" {
		args["referrer"] = referer
	}
	var reply struct {
		LoaderID   driver.NavigationID `json:"loaderId"`
		ErrorText  string              `json:"errorText"`
		IsDownload bool                `json:"isDownload"`
	}
	if err := s.cdp.Call(ctx, "Page.navigate", args, &reply); err != nil {
		return "", translate(err)
	}
	switch {
	case reply.IsDownload: // comes with an errorText, so it is tested first
		return "", driver.ErrDownload
	case reply.ErrorText != "" && reply.ErrorText != responseCodeError:
		return reply.LoaderID, &driver.LoadError{Reason: reply.ErrorText, Canceled: reply.ErrorText == abortedError}
	}
	return reply.LoaderID, nil
}

// Reload loads the main frame again.
func (p *Page) Reload(ctx context.Context) error { return p.call(ctx, "Page.reload", nil, nil) }

// History goes back or forward by one entry: delta is -1 or 1.
func (p *Page) History(ctx context.Context, delta int, notEmpty bool) (driver.Move, error) {
	var h struct {
		CurrentIndex int `json:"currentIndex"`
		Entries      []struct {
			ID  int    `json:"id"`
			URL string `json:"url"`
		} `json:"entries"`
	}
	if err := p.call(ctx, "Page.getNavigationHistory", nil, &h); err != nil {
		return driver.Move{}, err
	}
	i := h.CurrentIndex + delta
	if i < 0 || i >= len(h.Entries) || notEmpty && i == 0 && h.Entries[i].URL == "about:blank" {
		return driver.Move{}, nil
	}
	// The browser does not say which of its frames an entry belongs to. A link in an iframe leaves
	// the address of the page as it is.
	to := h.Entries[i]
	move := driver.Move{Found: true, URL: to.URL, MaybeInFrame: to.URL == h.Entries[h.CurrentIndex].URL}
	return move, p.call(ctx, "Page.navigateToHistoryEntry", params{"entryId": to.ID}, nil)
}

// Settle makes one round trip. The browser can hold the answer back until a navigation
// is over.
func (p *Page) Settle(ctx context.Context) error { return p.call(ctx, "Page.enable", nil, nil) }

// CollectGarbage asks one process after the other.
func (p *Page) CollectGarbage(ctx context.Context) error {
	p.mu.Lock()
	sessions := slices.Collect(maps.Values(p.sessions))
	p.mu.Unlock()
	for _, s := range sessions {
		if err := s.cdp.Call(ctx, "HeapProfiler.collectGarbage", nil, nil); err != nil && (s == p.top || !isLost(err)) {
			return translate(err)
		}
	}
	return nil
}
