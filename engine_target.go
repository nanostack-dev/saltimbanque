package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"maps"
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
	if c == nil || e.Opener != "" && len(c.pages) >= maxPages && !c.shared {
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
		highlights:  highlights{turn: newTurn()},
		scene:       scene{turn: newTurn()},
		cast:        cast{turn: newTurn()},
		counting:    counting{turn: newTurn()},
		input:       inputState{turn: newTurn()},
	}}
	p.main = p.newFrame(e.Frame, nil, true)
	p.own = emulation{size: c.settings.Size, screen: c.settings.Screen, media: c.settings.Media}
	if e.Asked != (driver.Size{}) && p.own.size != (driver.Size{}) {
		p.own.size, p.own.screen = e.Asked, e.Asked
	}
	p.driver.Apply(p.settings(), nil)
	p.held = !p.hidden && (c.arriving || c.on.page.heard() || opener != nil && opener.on.page.heard())
	p.callbacks.tell, p.callbacks.held = p.tellMissed, p.held
	if !p.held {
		close(p.introduced)
	}
	b.pages[id] = p
	c.pages = append(c.pages, p)
	c.speaking++
	p.watch()
	if c.cfg.video != nil && !p.hidden {
		p.video = p.startVideo(*c.cfg.video)
		if style := c.cfg.video.actions; style != nil {
			p.markActions(style)
		}
	}
	if r := c.traced.Load(); r != nil {
		r.startFilm(p)
	}
}

// onPageGone ends a page whose tab no longer exists.
func (b *Browser) onPageGone(p *Page, err error) {
	delete(b.pages, p.id)
	p.context.pages = slices.DeleteFunc(p.context.pages, func(o *Page) bool { return o == p })
	p.end(err)
	p.traceEnd()
	p.main.remove()
	close(p.detached)
	p.notify()
	b.forgetRequests(func(r *Request) bool { return r.page == p })
	c := p.context
	if p.asked && c.ownedByPage && p.opener == nil {
		go c.Close() // as Close does when it does not ask
	}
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
	reason := fmt.Errorf("%w: %s", errBrowserGone, b.host.lastWords())
	b.mu.Lock()
	defer b.mu.Unlock()
	b.gone = reason
	for _, p := range lost {
		p.gone = reason
	}
}

// openPage creates a page in the context and waits until it is ready.
func (c *BrowserContext) openPage(ctx context.Context, cfg driver.NewPage) (*Page, error) {
	b := c.browser
	id, err := c.driver.NewPage(ctx, cfg)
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
		for _, w := range c.workers {
			w.end(errContextClosed)
		}
		c.workers = nil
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

// copyLimit bounds how long it waits for contents before, see harRecording.
const copyLimit = 3 * time.Second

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
	next, err := newLogins(cfg.credentials)
	if err != nil {
		return nil, err
	}
	policy, err := b.policyFor(&cfg)
	if err != nil {
		return nil, err
	}
	settings := policy.settings(cfg.page)
	if policy != b.policy {
		settings.Proxy = policy.address()
	}
	inBrowser, err := b.driver.NewContext(ctx, settings)
	if err != nil {
		if policy != b.policy {
			err = errors.Join(err, policy.close())
		}
		return nil, b.rootError(err)
	}
	c := b.addContext(inBrowser, cfg, policy, next)
	c.ownedByPage = ownedByPage
	return c, c.prepare(ctx)
}

func (b *Browser) addContext(inBrowser driver.Context, cfg contextConfig, policy *networkPolicy, next *logins) *BrowserContext {
	c := &BrowserContext{contextState{browser: b, driver: inBrowser, cfg: cfg, policy: policy, settings: policy.settings(cfg.page), clock: clockState{turn: newTurn()}, passkeys: passkeyState{turn: newTurn()}, origins: map[string]struct{}{}, heard: make(chan struct{}), goneCh: make(chan struct{}), secretKnown: make(chan struct{})}}
	c.callbacks.tell = c.tellMissed
	c.tracing.context, c.api.context = c, c
	b.mu.Lock()
	b.made++
	c.number = b.made
	b.contexts[inBrowser.ID()] = c
	if c.useLogins(next); next != nil {
		c.watch()
	}
	b.mu.Unlock()
	b.clean.watch(&c.secrets)
	if b.slowMo > 0 {
		c.slowDown(b.slowMo)
	}
	if cfg.video != nil && cfg.video.actions != nil {
		c.watchMarks()
	}
	for _, secret := range policy.second().Secrets() { // which no page gets to know
		c.secrets.Add(secret)
	}
	return c
}

// prepare gives a new context what it has beside the settings of its pages. It closes the
// context if that fails.
func (c *BrowserContext) prepare(ctx context.Context) (err error) {
	b, cfg := c.browser, &c.cfg
	files, far := b.reach()
	if far == nil {
		c.downloadDir, err = files.MakeDir(ctx, "context-")
	} else if cfg.acceptDownloads {
		err = far
	}
	if err == nil && cfg.acceptDownloads {
		b.mu.Lock()
		c.allowDownloads(+1)
		b.mu.Unlock()
	}
	if err == nil && cfg.blockServiceWorkers {
		_, err = install(ctx, c, driver.InitScript{Source: blockServiceWorkersJS}, nil)
	}
	if err == nil && len(cfg.permissions) > 0 {
		err = c.grant(ctx, cfg.permissions, nil)
	}
	if err == nil && cfg.storageState != nil {
		err = c.restore(ctx, cfg.storageState, false)
	}
	if err != nil {
		return errors.Join(b.rootError(err), c.Close())
	}
	return nil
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

	ending, enough := context.WithTimeout(context.Background(), copyLimit)
	c.endHARs(ending)
	enough()
	endVideos(c.allVideos()...)
	traced := c.tracing.close()
	ctx, cancel := context.WithTimeout(context.Background(), closeLimit)
	defer cancel()
	var err error
	if c.persistent {
		err = b.Close()
	} else {
		err = c.driver.Close(ctx)
	}
	for _, p := range pages {
		select {
		case <-p.detached:
		case <-ctx.Done():
			err = errors.Join(err, ctx.Err())
		}
	}
	b.performance.forget(c) // while it is still in the list
	b.mu.Lock()
	b.failDownloads(c) // one can have started since
	delete(b.contexts, c.driver.ID())
	c.end()
	b.mu.Unlock()
	endVideos(c.allVideos()...) // a popup can have come since
	c.api.close()
	_, saved := c.saveHARs(context.Background()) // nothing is on its way any more
	err = errors.Join(err, saved)
	if c.policy != b.policy {
		err = errors.Join(err, c.policy.close())
	}
	b.clean.forget(&c.secrets)
	return errors.Join(err, traced, c.tracing.drop(nil), c.removeFiles())
}

// removeFiles removes what the browser has got and has written.
func (c *BrowserContext) removeFiles() error {
	files, err := c.browser.reach()
	if err != nil {
		return nil //nolint:nilerr // there are none
	}
	for _, dir := range append(c.lent, c.downloadDir) {
		if dir != "" { // or it could not be made
			err = errors.Join(err, files.Remove(dir))
		}
	}
	return err
}
