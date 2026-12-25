package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// maxPages is how many pages a context may hold before new popups are closed at
// once. Each one costs a process.
const maxPages = 50

// onPageOpened runs with browserState.mu held, as all functions here that begin with "on".
func (b *Browser) onPageOpened(id driver.PageID, e driver.PageOpened) {
	c, opener := b.contexts[e.Context], b.pages[e.Opener]
	if c == nil || e.Opener != "" && len(c.pages) >= maxPages {
		e.Page.Discard()
		if opener != nil {
			opener.popupWaiters = deliver(opener.popupWaiters, nil, errTooManyPages)
		}
		return
	}
	p := &Page{pageState{
		browser: b, context: c, driver: e.Page, id: id, opener: opener, hidden: e.Hidden,
		frameIDs:    map[driver.FrameID]*Frame{},
		requests:    map[driver.NavigationID]*Request{},
		barriers:    map[*navBarrier]struct{}{},
		contentTags: map[string]func(){},
		ready:       make(chan struct{}),
		goneCh:      make(chan struct{}),
		detached:    make(chan struct{}),
		introduced:  make(chan struct{}),
		heard:       make(chan struct{}),
		closeHeard:  make(chan struct{}),
		dialogs:     map[driver.DialogID]*Dialog{},
		capture:     newTurn(),
		gesture:     newTurn(),
		input:       inputState{turn: newTurn()},
	}}
	p.main = p.newFrame(e.Frame, nil, true)
	p.held = !p.hidden && (c.on.page.heard() || opener != nil && opener.on.page.heard())
	p.callbacks.tell, p.callbacks.held = p.tellMissed, p.held
	if !p.held {
		close(p.introduced)
	}
	b.pages[id] = p
	c.pages = append(c.pages, p)
	c.speaking++
	p.watch()
}

// onPageGone ends a page whose tab no longer exists.
func (b *Browser) onPageGone(p *Page, err error) {
	delete(b.pages, p.id)
	p.context.pages = slices.DeleteFunc(p.context.pages, func(o *Page) bool { return o == p })
	p.end(err)
	p.main.remove()
	close(p.detached)
	p.notify()
	b.forgetRequests(func(r *Request) bool { return r.page == p })
	c := p.context
	must(p, &p.on.closed, &c.on.closed, p)
	p.callbacks.mustRun(func() {
		close(p.closeHeard)
		b.mu.Lock()
		defer b.mu.Unlock()
		c.speaking--
		c.finish()
	})
	if p.context.ownedByPage && p.opener == nil && !p.hidden {
		// The page went away on its own, or its Close is waiting for this.
		go p.context.Close()
	}
}

// onGone ends everything when the browser process is gone.
func (b *Browser) onGone() {
	b.gone = errBrowserGone
	if b.closing {
		b.gone = errBrowserClosed
	}
	lost := slices.Collect(maps.Values(b.pages))
	for _, p := range lost {
		b.onPageGone(p, b.gone)
	}
	b.failDownloads(nil)
	for _, c := range b.contexts {
		c.end()
	}
	close(b.lost)
	if !b.closing {
		go b.explain(lost)
	}
}

// explain adds why the process has ended. The status takes a moment longer than the end of
// the connection, and nobody waits for it.
func (b *Browser) explain(lost []*Page) {
	reason := fmt.Errorf("%w: %s", errBrowserGone, b.proc.lastWords())
	b.mu.Lock()
	defer b.mu.Unlock()
	b.gone = reason
	for _, p := range lost {
		p.gone = reason
	}
}

// openPage creates a page in the context and waits until it is ready.
func (c *BrowserContext) openPage(ctx context.Context, hidden bool) (*Page, error) {
	b := c.browser
	id, err := c.driver.NewPage(ctx, hidden)
	if err != nil {
		return nil, c.closedOr(b.rootError(err))
	}
	b.mu.Lock()
	p := b.pages[id]
	b.mu.Unlock()
	if p == nil {
		return nil, errPageClosed
	}
	if err := p.waitReady(ctx); err != nil {
		p.driver.Discard()
		return nil, err
	}
	return p, nil
}

// end notes that the context has no pages any more and gets none. browserState.mu is held.
func (c *BrowserContext) end() {
	if !c.closed {
		c.closed = true
		close(c.goneCh)
		c.browser.forgetRequests(func(r *Request) bool { return r.context == c })
	}
	c.finish()
}

// finish calls the functions of OnClose when the context is closed and the functions of
// its pages have heard everything. browserState.mu is held.
func (c *BrowserContext) finish() {
	if !c.closed || c.speaking > 0 || c.finished {
		return
	}
	c.finished = true
	c.callbacks.must(func() func() { return callAll(c, &c.onClosed) })
	c.callbacks.mustRun(func() { close(c.heard) })
}

// closedOr returns err, or that the context is closed if that explains it.
func (c *BrowserContext) closedOr(err error) error {
	c.browser.mu.Lock()
	defer c.browser.mu.Unlock()
	if c.closing && !errors.Is(err, ErrClosed) {
		return errContextClosed
	}
	return err
}

func (p *Page) waitReady(ctx context.Context) error {
	select {
	case <-p.ready:
		p.browser.mu.Lock()
		defer p.browser.mu.Unlock()
		return p.initErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

// closeLimit bounds how long a close waits for the browser.
const closeLimit = 5 * time.Second

func (p *Page) close() error {
	p.browser.mu.Lock()
	p.closing = true
	p.browser.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), closeLimit)
	defer cancel()
	return p.driver.Close(ctx)
}

// rootError translates the failure of a command for the browser itself.
func (b *Browser) rootError(err error) error {
	if !errors.Is(err, driver.ErrClosed) {
		return err
	}
	<-b.lost // about to close
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.gone
}

func (b *Browser) createContext(ctx context.Context, cfg contextConfig, ownedByPage bool) (*BrowserContext, error) {
	inBrowser, err := b.driver.NewContext(ctx, cfg.settings())
	if err != nil {
		return nil, b.rootError(err)
	}
	c := &BrowserContext{contextState{browser: b, driver: inBrowser, cfg: cfg, ownedByPage: ownedByPage, origins: map[string]struct{}{}, heard: make(chan struct{}), goneCh: make(chan struct{})}}
	c.callbacks.tell = c.tellMissed
	c.tracing.context = c
	b.mu.Lock()
	b.made++
	c.number = b.made
	b.contexts[inBrowser.ID()] = c
	b.mu.Unlock()
	b.clean.watch(&c.secrets)
	c.downloadDir, err = os.MkdirTemp(b.proc.downloads, "context-")
	if cfg.acceptDownloads {
		b.mu.Lock()
		c.allowDownloads(+1)
		b.mu.Unlock()
	}
	if err == nil && cfg.storageState != nil {
		err = c.restore(ctx, cfg.storageState)
	}
	if err != nil {
		return nil, errors.Join(b.rootError(err), c.Close())
	}
	return c, nil
}

func (c *BrowserContext) close() error {
	b := c.browser
	b.mu.Lock()
	c.closing = true
	b.failDownloads(c) // the browser would call them cancelled
	pages := slices.Clone(c.pages)
	for _, p := range pages {
		if p.dialog != nil {
			// A window with an open dialog cannot be disposed of.
			_ = p.dialog.answerLocked(p.dialog.opened.Type == "beforeunload", "") // it is open
		}
	}
	b.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), closeLimit)
	defer cancel()
	err := c.driver.Close(ctx)
	for _, p := range pages {
		select {
		case <-p.detached:
		case <-ctx.Done():
			err = errors.Join(err, ctx.Err())
		}
	}
	b.mu.Lock()
	b.failDownloads(c) // one can have started since
	delete(b.contexts, c.driver.ID())
	c.end()
	b.mu.Unlock()
	b.clean.forget(&c.secrets)
	return errors.Join(err, c.tracing.drop(nil), removeAll(c.downloadDir))
}
