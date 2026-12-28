package chromium

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/chromium/cdp"
	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// Browser is the connection to one process.
type Browser struct {
	conn      *cdp.Conn
	root      *cdp.Session
	options   driver.Connection
	version   string
	userAgent string
	large     largeScripts

	// Only the dispatcher uses these.
	serviceWorkers map[string]*serviceWorker // by target id, those that we listen to
	early          []attachedEvent           // that came before the context of the profile
	waits          bool                      // for that context

	mu       sync.Mutex
	contexts map[driver.ContextID]*Context
	pages    map[driver.PageID]*Page // the dispatcher alone changes it, so it reads without mu
}

var (
	_ driver.Browser = (*Browser)(nil)
	_ driver.Remote  = (*Browser)(nil)
	_ driver.Tracer  = (*Browser)(nil)
)

// Open makes two round trips.
func (Kind) Open(ctx context.Context, c driver.Connection) (driver.Browser, error) {
	conn := cdp.NewConn(c.Messages, c.Commands, tracer(c.Logger))
	b := &Browser{conn: conn, root: conn.Root(), options: c, pages: map[driver.PageID]*Page{}, serviceWorkers: map[string]*serviceWorker{}, contexts: map[driver.ContextID]*Context{}}
	b.waits = c.Profile
	b.root.Handle(b.onEvent)
	if c.Profile {
		// An extension starts its script at once, so this does not wait for the version.
		b.root.Send("Target.setAutoAttach", autoAttach, nil)
	}
	go func() {
		<-conn.Done() // the dispatcher has ended, so this is the last event
		c.Sink("", driver.BrowserGone{})
	}()
	var v struct {
		Product   string `json:"product"`
		UserAgent string `json:"userAgent"`
	}
	if err := b.root.Call(ctx, "Browser.getVersion", nil, &v); err != nil {
		return nil, translate(err)
	}
	_, b.version, _ = strings.Cut(v.Product, "/") // HeadlessChrome/161.0.8219.4
	b.userAgent = v.UserAgent
	if !c.Profile {
		if err := b.root.Call(ctx, "Target.setAutoAttach", autoAttach, nil); err != nil {
			return nil, translate(err)
		}
	}
	return b, nil
}

// Version returns the version of the browser.
func (b *Browser) Version() string { return b.version }

// UserAgent returns the one of pages whose settings have none.
func (b *Browser) UserAgent() string { return b.userAgent }

// hasWindow reports whether people can see it. Only then it has the clipboard of the machine: one
// without a window has its own, also the full browser. One that somebody else has started shows
// it in its name. TestClipboardOfTheMachine
func (b *Browser) hasWindow() bool {
	return b.options.Headed || b.options.Shared && !strings.Contains(b.userAgent, "Headless")
}

// Close asks the browser to end.
func (b *Browser) Close() {
	if !b.options.Shared { // or the end of the connection disposes of what we have made
		b.root.Send("Browser.close", nil, nil)
	}
}

// onEvent receives the events of the browser itself, on the dispatcher.
func (b *Browser) onEvent(method string, raw json.RawMessage) {
	switch method {
	case "Target.attachedToTarget":
		b.onAttached(decode[attachedEvent](raw))
	case "Target.detachedFromTarget":
		e := decode[detachedEvent](raw)
		b.early = slices.DeleteFunc(b.early, func(a attachedEvent) bool { return a.SessionID == e.SessionID })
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
	if info.Type == "browser" || info.Type == "iframe" && !e.Waits {
		return // see attach
	}
	if b.waits {
		b.early = append(b.early, e)
		return
	}
	if b.pages[driver.PageID(info.TargetID)] != nil {
		return // see attach
	}
	session := b.conn.Session(e.SessionID)
	b.mu.Lock()
	c := b.contexts[driver.ContextID(info.BrowserContextID)]
	hidden := false
	var settings driver.Settings
	if c != nil {
		settings = c.settings
		if info.Type == "page" && info.OpenerID == "" { // not the window of Google Chrome, which comes first
			hidden, c.hiding = c.hiding, false
		}
	}
	b.mu.Unlock()
	if c != nil && (info.Type == "service_worker" || info.Type == "shared_worker") {
		b.onServiceWorker(c, session, info, !e.Waits)
		return
	}
	if info.Type != "page" || c == nil {
		letGo(b.root, session)
		return
	}
	p := newPage(c, session, info.TargetID)
	p.hidden, p.settings = hidden, settings
	asked := b.pages[driver.PageID(info.OpenerID)].nextPopupSize()
	b.mu.Lock()
	b.pages[p.id] = p
	b.mu.Unlock()
	b.options.Sink(p.id, driver.PageOpened{Context: c.id, Page: p, Frame: p.main.id, Opener: driver.PageID(info.OpenerID), Asked: asked, Hidden: hidden})
	if p.isDiscarded() {
		letGo(b.root, session) // or the page that opened it waits
		return
	}
	if !e.Waits {
		// One without a process of its own answers nothing else. This tells that it has crashed.
		p.top.cdp.Send("Inspector.enable", nil, nil)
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
