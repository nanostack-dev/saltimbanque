package chromium

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/chromium/cdp"
	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// Browser is the connection to one process.
type Browser struct {
	conn    *cdp.Conn
	root    *cdp.Session
	options driver.Connection
	version string
	large   largeScripts

	// Only the dispatcher uses this.
	serviceWorkers map[string]*serviceWorker // by target id, those that we listen to

	mu       sync.Mutex
	contexts map[driver.ContextID]*Context
	pages    map[driver.PageID]*Page // the dispatcher alone changes it, so it reads without mu
}

var _ driver.Browser = (*Browser)(nil)

// Open makes two round trips.
func (Kind) Open(ctx context.Context, c driver.Connection) (driver.Browser, error) {
	conn := cdp.NewConn(c.Messages, c.Commands, tracer(c.Logger))
	b := &Browser{conn: conn, root: conn.Root(), options: c, pages: map[driver.PageID]*Page{}, serviceWorkers: map[string]*serviceWorker{}, contexts: map[driver.ContextID]*Context{}}
	b.root.Handle(b.onEvent)
	go func() {
		<-conn.Done() // the dispatcher has ended, so this is the last event
		c.Sink("", driver.BrowserGone{})
	}()
	var v struct {
		Product string `json:"product"`
	}
	if err := b.root.Call(ctx, "Browser.getVersion", nil, &v); err != nil {
		return nil, translate(err)
	}
	_, b.version, _ = strings.Cut(v.Product, "/") // HeadlessChrome/161.0.8219.4
	if err := b.root.Call(ctx, "Target.setAutoAttach", autoAttach, nil); err != nil {
		return nil, translate(err)
	}
	return b, nil
}

// Version returns the version of the browser.
func (b *Browser) Version() string { return b.version }

// Close asks the browser to end.
func (b *Browser) Close() { b.root.Send("Browser.close", nil, nil) }

// onEvent receives the events of the browser itself, on the dispatcher.
func (b *Browser) onEvent(method string, raw json.RawMessage) {
	switch method {
	case "Target.attachedToTarget":
		b.onAttached(decode[attachedEvent](raw))
	case "Target.detachedFromTarget":
		e := decode[detachedEvent](raw)
		if p := b.pages[driver.PageID(e.TargetID)]; p != nil && p.top.cdp.ID() == e.SessionID {
			b.mu.Lock()
			delete(b.pages, p.id)
			b.mu.Unlock()
			p.close()
			return
		}
		if !b.endServiceWorker(e) {
			b.conn.Session(e.SessionID).Close(cdp.ErrSessionClosed)
		}
	case "Browser.downloadWillBegin":
		b.onDownloadBegin(decode[downloadBeginEvent](raw))
	case "Browser.downloadProgress":
		b.onDownloadProgress(decode[downloadProgressEvent](raw))
	}
}

func (b *Browser) onAttached(e attachedEvent) {
	info := e.TargetInfo
	if info.Type == "browser" {
		return
	}
	session := b.conn.Session(e.SessionID)
	b.mu.Lock()
	c := b.contexts[driver.ContextID(info.BrowserContextID)]
	hidden := false
	if c != nil && info.OpenerID == "" {
		hidden, c.hiding = c.hiding, false
	}
	b.mu.Unlock()
	if info.Type == "service_worker" && c != nil {
		b.onServiceWorker(c, session, info.TargetID)
		return
	}
	if info.Type != "page" || c == nil {
		letGo(b.root, session)
		return
	}
	p := newPage(c, session, info.TargetID)
	p.hidden = hidden
	p.asked = b.pages[driver.PageID(info.OpenerID)].nextPopupSize()
	b.mu.Lock()
	b.pages[p.id] = p
	b.mu.Unlock()
	b.options.Sink(p.id, driver.PageOpened{Context: c.id, Page: p, Frame: p.main.id, Opener: driver.PageID(info.OpenerID), Hidden: hidden})
	if p.isDiscarded() {
		letGo(b.root, session) // or the page that opened it waits
		return
	}
	p.change(p.top.start)
}

// create runs a command that makes something in the browser. answered sees every
// answer on the dispatcher. late tells that ctx had ended before: then the caller
// does not know the new thing, and answered must remove it.
func create[T any](ctx context.Context, b *Browser, method string, args any, answered func(value T, late bool)) (T, error) {
	type answer struct {
		value T
		err   error
	}
	answers := make(chan answer, 1)
	var settled atomic.Bool // by the answer or by the end of ctx, whatever came first
	b.root.Send(method, args, func(raw json.RawMessage, err error) {
		a := answer{decode[T](raw), translate(err)}
		late := !settled.CompareAndSwap(false, true)
		answered(a.value, late)
		if !late {
			answers <- a
		}
	})
	select {
	case a := <-answers:
		return a.value, a.err
	case <-ctx.Done():
		if settled.CompareAndSwap(false, true) {
			var none T
			return none, ctx.Err()
		}
		a := <-answers
		return a.value, a.err
	}
}

const (
	// closeLimit bounds how long the close of a page takes that nobody waits for.
	closeLimit = 5 * time.Second
	// closeAgain is when a page that is still there is asked again to close. While
	// a page commits a navigation, full Chromium 148 answers the command and forgets
	// it, and no event tells. Not sooner: Chromium gives a page 500 ms to unload, and
	// each command starts this time again.
	closeAgain = 750 * time.Millisecond
)

// closeTarget closes a page. It returns when gone is closed, or when the browser
// does not know the page any more.
func (b *Browser) closeTarget(ctx context.Context, id driver.PageID, gone <-chan struct{}) error {
	for {
		err := b.root.Call(ctx, "Target.closeTarget", params{"targetId": id}, nil)
		if isRefused(err) || errors.Is(err, cdp.ErrDisconnected) {
			return nil // already gone
		}
		if err != nil {
			return err
		}
		select {
		case <-gone:
			return nil
		case <-b.conn.Done(): // with all pages
			return nil
		case <-time.After(closeAgain):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// discard closes a page without waiting.
func (b *Browser) discard(id driver.PageID) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), closeLimit)
		defer cancel()
		_ = b.closeTarget(ctx, id, nil)
	}()
}
