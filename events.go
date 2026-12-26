package saltimbanque

import (
	"context"
	"fmt"
	"slices"
	"time"
)

// Listener is a function or a rule that is in force until Stop.
//
// The functions of one page run one after the other, in the order of the browser, on a
// goroutine of their own, so they may call the page. Those of the page come before those
// of its context. The functions of a context can run at the same time for two pages, and
// those of OnDialog do not wait for the others.
//
// At most 1,000 calls or 4 MiB wait for a slow function. Then calls are dropped, except
// those of OnClose, OnCrash, OnPage and OnPopup, and somebody tells how many: OnConsole
// and OnPageError in a message of their own, for the others the log and the Note of the
// next step that fails.
type Listener struct {
	stop func()
	of   listened
	over <-chan struct{} // closed when the last event was heard
}

// Stop ends it. No new call starts after Stop returns; one that runs goes on, so Stop may
// be called from inside the function. A Listener that nobody has made does nothing.
func (l *Listener) Stop() {
	if l != nil && l.stop != nil {
		l.stop()
	}
}

// Next runs action and returns the first event for which match returns true. It listens
// before action starts, so no event is missed. A nil match takes the first event, a nil
// action only waits. It fails with ErrClosed when the page or the context goes away.
//
//	msg, err := saltimbanque.Next(ctx, page.OnConsole, click, nil)
//
// A function of OnConsole and the like must not call Next for the same page, nor one of
// OnPage and OnPopup for the new page: the next event waits until the function has returned.
func Next[E any](ctx context.Context, on func(func(E)) *Listener, action func(context.Context) error, match func(E) bool) (E, error) {
	found := make(chan E, 1)
	l := on(func(e E) {
		if match != nil && !match(e) {
			return
		}
		select {
		case found <- e:
			if m, ok := any(e).(ConsoleMessage); ok {
				m.Args() // the caller may ask for them later
			}
		default: // the first one counts
		}
	})
	defer l.Stop()
	var value E
	err := l.of.around(ctx, nextOp, "", func(ctx context.Context) (err error) {
		value, err = next(ctx, l, found, action)
		return err
	})
	return value, err
}

func next[E any](ctx context.Context, l *Listener, found <-chan E, action func(context.Context) error) (E, error) {
	var none E
	select {
	case <-l.over:
		return none, l.of.failNext(nil)
	default:
	}
	if action != nil {
		if err := action(ctx); err != nil {
			return none, err
		}
	}
	select {
	case e := <-found:
		return e, nil
	case <-l.over:
		select {
		case e := <-found: // it was the last event
			return e, nil
		default:
			return none, l.of.failNext(nil)
		}
	case <-ctx.Done():
		return none, l.of.failNext(ctx.Err())
	}
}

const nextOp = "wait for an event"

func (p *Page) failNext(err error) error {
	if err == nil {
		return p.fail(nextOp, "", nil, "", p.goneOr(errPageClosed))
	}
	return p.fail(nextOp, "", ErrExpectation, "no such event came", err)
}

func (c *BrowserContext) failNext(err error) error {
	if err == nil {
		return &Error{Op: nextOp, Kind: ErrClosed, Reason: errContextClosed.Error(), Err: errContextClosed}
	}
	return &Error{Op: nextOp, Kind: ErrExpectation, Reason: "no such event came", Err: err}
}

// OnClose calls fn when the page is closed.
func (p *Page) OnClose(fn func(*Page)) *Listener { return listen(&p.on.closed, fn, p, p.closeHeard) }

// OnCrash calls fn when the renderer process of the page has ended by itself. The page can
// only be closed then.
func (p *Page) OnCrash(fn func(*Page)) *Listener { return listen(&p.on.crashed, fn, p, p.heard) }

// OnLoad calls fn when the main frame has loaded a document with its images and styles.
func (p *Page) OnLoad(fn func(*Page)) *Listener { return listen(&p.on.loaded, fn, p, p.heard) }

// OnDOMContentLoaded calls fn when the main frame has all elements of a document.
func (p *Page) OnDOMContentLoaded(fn func(*Page)) *Listener {
	return listen(&p.on.domReady, fn, p, p.heard)
}

// OnFrameAttached calls fn when the page has a new iframe. Its document comes later.
func (p *Page) OnFrameAttached(fn func(*Frame)) *Listener {
	return listen(&p.on.frameAttached, fn, p, p.heard)
}

// OnFrameNavigated calls fn when a frame, the main frame included, has a new document or a
// new address in the same document.
func (p *Page) OnFrameNavigated(fn func(*Frame)) *Listener {
	return listen(&p.on.frameNavigated, fn, p, p.heard)
}

// OnFrameDetached calls fn when an iframe is gone, also with the document around it.
func (p *Page) OnFrameDetached(fn func(*Frame)) *Listener {
	return listen(&p.on.frameDetached, fn, p, p.heard)
}

// OnConsole calls fn for each message of the console, also those of workers, and of a
// service worker that answers for the address of the page. Texts are cut
// at 64 KiB. When messages were dropped, one of type "warning" without an address tells how
// many, see Listener.
func (p *Page) OnConsole(fn func(ConsoleMessage)) *Listener {
	return listen(&p.on.console, fn, p, p.heard)
}

// OnPageError calls fn for each exception that no script has caught. When some were
// dropped, one without a name and an address tells how many, see Listener.
func (p *Page) OnPageError(fn func(PageError)) *Listener {
	return listen(&p.on.pageError, fn, p, p.heard)
}

// OnDialog calls fn for each alert, confirm, prompt and beforeunload. All scripts of the
// page wait until fn has called Accept or Dismiss. If it does not, the next function is
// asked, first those of the page, then those of the context, and at the end the dialog is
// dismissed. Without any function, beforeunload is accepted and the rest is dismissed.
//
// An error of fn goes to the log, and is the Note of the next step that fails. Every
// dialog has a goroutine of its own. For a dialog that one action opens, use Page.Dialog.
func (p *Page) OnDialog(fn func(*Dialog) error) *Listener {
	return listen(&p.on.dialog, fn, p, p.heard)
}

// OnDialogClosed calls fn when a dialog is gone, whoever has answered it.
func (p *Page) OnDialogClosed(fn func(*Dialog)) *Listener {
	return listen(&p.on.dialogClosed, fn, p, p.heard)
}

// OnPopup calls fn for each page that this one opens, when it can be used. What the new
// page does meanwhile waits for fn: a function that fn adds to it hears everything from
// the first event on. When fn itself does something that opens a dialog, it adds a function
// of OnDialog first, or the dialog is dismissed. A tab that is only a download is no page,
// see OnDownload.
func (p *Page) OnPopup(fn func(*Page)) *Listener { return listen(&p.on.page, fn, p, p.heard) }

// OnDownload calls fn when a download starts. It allows none: one that no call of
// Page.Download waits for is refused, and its Failure says so, unless the context has the
// option AcceptDownloads. The browser does not report the download of an iframe that is
// gone.
func (p *Page) OnDownload(fn func(*Download)) *Listener {
	return listen(&p.on.download, fn, p, p.heard)
}

// OnRequest calls fn when the page, one of its iframes or a worker sends a request. It
// hears nothing of a data: URL and of the icon of a site.
func (p *Page) OnRequest(fn func(*Request)) *Listener {
	return listen(&p.on.request, fn, p, p.heard)
}

// OnResponse calls fn when the headers of an answer are there.
func (p *Page) OnResponse(fn func(*Response)) *Listener {
	return listen(&p.on.response, fn, p, p.heard)
}

// OnRequestFinished calls fn when an answer has come to its end, also one with an error
// status, and when it is a redirect.
func (p *Page) OnRequestFinished(fn func(*Request)) *Listener {
	return listen(&p.on.finished, fn, p, p.heard)
}

// OnRequestFailed calls fn when a request got no answer or only a part of it, see
// Request.Failure.
func (p *Page) OnRequestFailed(fn func(*Request)) *Listener {
	return listen(&p.on.failed, fn, p, p.heard)
}

// OnClose calls fn when the context is closed, after the functions of its pages.
func (c *BrowserContext) OnClose(fn func(*BrowserContext)) *Listener {
	return listen(&c.onClosed, fn, c, c.heard)
}

// OnPage calls fn for each new page of the context, popups included, when it can be used.
// What the page does meanwhile waits for fn, as with Page.OnPopup.
func (c *BrowserContext) OnPage(fn func(*Page)) *Listener { return listen(&c.on.page, fn, c, c.heard) }

// OnPageLoad is Page.OnLoad for all pages of the context, also those that open later.
func (c *BrowserContext) OnPageLoad(fn func(*Page)) *Listener {
	return listen(&c.on.loaded, fn, c, c.heard)
}

// OnPageClose is Page.OnClose for all pages of the context.
func (c *BrowserContext) OnPageClose(fn func(*Page)) *Listener {
	return listen(&c.on.closed, fn, c, c.heard)
}

// OnFrameAttached is Page.OnFrameAttached for all pages of the context.
func (c *BrowserContext) OnFrameAttached(fn func(*Frame)) *Listener {
	return listen(&c.on.frameAttached, fn, c, c.heard)
}

// OnFrameNavigated is Page.OnFrameNavigated for all pages of the context.
func (c *BrowserContext) OnFrameNavigated(fn func(*Frame)) *Listener {
	return listen(&c.on.frameNavigated, fn, c, c.heard)
}

// OnFrameDetached is Page.OnFrameDetached for all pages of the context.
func (c *BrowserContext) OnFrameDetached(fn func(*Frame)) *Listener {
	return listen(&c.on.frameDetached, fn, c, c.heard)
}

// OnConsole is Page.OnConsole for all pages of the context.
func (c *BrowserContext) OnConsole(fn func(ConsoleMessage)) *Listener {
	return listen(&c.on.console, fn, c, c.heard)
}

// OnPageError is Page.OnPageError for all pages of the context.
func (c *BrowserContext) OnPageError(fn func(PageError)) *Listener {
	return listen(&c.on.pageError, fn, c, c.heard)
}

// OnDialog is Page.OnDialog for all pages of the context. It is asked after the functions
// of the page.
func (c *BrowserContext) OnDialog(fn func(*Dialog) error) *Listener {
	return listen(&c.on.dialog, fn, c, c.heard)
}

// OnDialogClosed is Page.OnDialogClosed for all pages of the context.
func (c *BrowserContext) OnDialogClosed(fn func(*Dialog)) *Listener {
	return listen(&c.on.dialogClosed, fn, c, c.heard)
}

// OnDownload is Page.OnDownload for all pages of the context.
func (c *BrowserContext) OnDownload(fn func(*Download)) *Listener {
	return listen(&c.on.download, fn, c, c.heard)
}

// OnRequest is Page.OnRequest for all pages of the context and its service workers, whose
// requests have no page.
func (c *BrowserContext) OnRequest(fn func(*Request)) *Listener {
	return listen(&c.on.request, fn, c, c.heard)
}

// OnResponse is Page.OnResponse for all pages and service workers of the context.
func (c *BrowserContext) OnResponse(fn func(*Response)) *Listener {
	return listen(&c.on.response, fn, c, c.heard)
}

// OnRequestFinished is Page.OnRequestFinished for all pages and service workers of the
// context.
func (c *BrowserContext) OnRequestFinished(fn func(*Request)) *Listener {
	return listen(&c.on.finished, fn, c, c.heard)
}

// OnRequestFailed is Page.OnRequestFailed for all pages and service workers of the context.
func (c *BrowserContext) OnRequestFailed(fn func(*Request)) *Listener {
	return listen(&c.on.failed, fn, c, c.heard)
}

// ConsoleMessage is what a script wrote to the console, or the browser about the page.
type ConsoleMessage struct {
	Type   string // log, warning, error, ...
	Text   string
	URL    string // of the script
	Line   int
	Column int
	Time   time.Time
	Page   *Page   // nil for a message of a service worker
	Worker *Worker // that wrote it, or nil

	args *messageArgs
}

// Args returns the values that the script has written. They are gone when the functions that
// hear the message have returned, unless one of them has called Args, or Next has returned
// the message: then they stay as other handles do, until Release or the end of the
// document. A message of ConsoleMessages has none.
//
//	page.OnConsole(func(m saltimbanque.ConsoleMessage) {
//		for _, arg := range m.Args() {
//			defer arg.Release()
//			...
//		}
//	})
func (m ConsoleMessage) Args() []*JSHandle { return m.args.keep() }

// PageError is an exception that no script has caught.
type PageError struct {
	Name    string // TypeError, ...
	Message string
	Stack   string // starts with the name and the message; empty when a script threw no Error
	URL     string // of the script
	Line    int
	Column  int
	Page    *Page
}

// HistoryOption changes what ConsoleMessages and PageErrors return.
type HistoryOption interface{ applyHistory(*historyConfig) }

type historyConfig struct{ all bool }

type historyOption func(*historyConfig)

func (o historyOption) applyHistory(c *historyConfig) { o(c) }

// SinceNavigation chooses whether only what came since the last navigation of the main
// frame counts. It does by default.
func SinceNavigation(v bool) HistoryOption {
	return historyOption(func(c *historyConfig) { c.all = !v })
}

// ConsoleMessages returns the last messages of the console since the last navigation, up
// to 200, oldest first. It needs the option History of the context.
func (p *Page) ConsoleMessages(opts ...HistoryOption) ([]ConsoleMessage, error) {
	return past(p, "console messages", func(h *history) *shelf[ConsoleMessage] { return &h.console }, opts)
}

// PageErrors returns the last exceptions since the last navigation, up to 200, oldest
// first. It needs the option History of the context.
func (p *Page) PageErrors(opts ...HistoryOption) ([]PageError, error) {
	return past(p, "page errors", func(h *history) *shelf[PageError] { return &h.errors }, opts)
}

// Requests returns the last requests, up to 100, oldest first. It needs the option History
// of the context.
func (p *Page) Requests() ([]*Request, error) {
	return past(p, "requests", func(h *history) *shelf[*Request] { return &h.requests }, []HistoryOption{SinceNavigation(false)})
}

// ClearHistory forgets what ConsoleMessages, PageErrors and Requests return.
func (p *Page) ClearHistory() {
	p.browser.mu.Lock()
	defer p.browser.mu.Unlock()
	p.memory = history{}
}

// history is what a page keeps with the option History. browserState.mu guards it.
type history struct {
	console  shelf[ConsoleMessage]
	errors   shelf[PageError]
	requests shelf[*Request]
}

// shelf holds the last things of one kind.
type shelf[T any] struct {
	kept []T
	old  int // how many of them are from before the last navigation
}

func (s *shelf[T]) add(value T, limit int) {
	if len(s.kept) == limit {
		s.kept = slices.Delete(s.kept, 0, 1)
		s.old = max(0, s.old-1)
	}
	s.kept = append(s.kept, value)
}

// turn notes that a new document has come.
func (h *history) turn() { h.console.old, h.errors.old = len(h.console.kept), len(h.errors.kept) }

func past[T any](p *Page, what string, of func(*history) *shelf[T], opts []HistoryOption) ([]T, error) {
	var cfg historyConfig
	for _, o := range opts {
		o.applyHistory(&cfg)
	}
	if !p.config().history {
		return nil, p.fail(what, "", nil, "", errNoHistory)
	}
	p.browser.mu.Lock()
	defer p.browser.mu.Unlock()
	s := of(&p.memory)
	from := s.old
	if cfg.all {
		from = 0
	}
	return slices.Clone(s.kept[from:]), nil
}

var errNoHistory = fmt.Errorf("%w: the context was made without the option History", ErrInvalid)
