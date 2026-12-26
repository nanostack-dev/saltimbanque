package saltimbanque

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/injected"
	"github.com/nanostack-dev/saltimbanque/internal/redact"
)

// Browser is one browser process. It is safe for concurrent use.
type Browser struct{ browserState }

// Launch starts a browser. ctx bounds the start, not the life of the browser.
func Launch(ctx context.Context, opts ...LaunchOption) (*Browser, error) {
	var cfg launchConfig
	for _, o := range opts {
		o.applyLaunch(&cfg)
	}
	return launchTwice(ctx, &cfg)
}

func launchTwice(ctx context.Context, cfg *launchConfig) (*Browser, error) {
	ctx, cancel := withDefaultTimeout(ctx, launchLimit)
	defer cancel()
	b, err := launch(ctx, cfg)
	// The dynamic linker of glibc fails at random; Playwright also tries once more.
	if err != nil && strings.Contains(err.Error(), "Inconsistency detected by ld.so") {
		b, err = launch(ctx, cfg)
	}
	if err != nil {
		return nil, launchError("launch", err)
	}
	return b, nil
}

func launchError(op string, err error) error {
	var kind error
	for _, k := range []error{ErrInvalid, ErrUnsupported} {
		if errors.Is(err, k) {
			kind = k
		}
	}
	return &Error{Op: op, Kind: kind, Reason: err.Error(), Err: err}
}

// checkBrowser takes the default browser, and refuses one that this version cannot drive.
func (c *launchConfig) checkBrowser() error {
	c.browser = cmp.Or(c.browser, Chromium)
	if c.kind() == nil {
		return fmt.Errorf("%w: this version cannot drive %q, only %q", ErrUnsupported, c.browser, Chromium)
	}
	return nil
}

// fixWorkDir keeps the directory of WorkDir when the program goes to another one.
func (c *launchConfig) fixWorkDir() (err error) {
	if c.workDir != "" {
		c.workDir, err = filepath.Abs(c.workDir)
	}
	return err
}

func launch(ctx context.Context, cfg *launchConfig) (*Browser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := cfg.checkBrowser(); err != nil {
		return nil, err
	}
	executable, err := findBrowser(cfg)
	if err != nil {
		return nil, err
	}
	if err := cfg.fixWorkDir(); err != nil {
		return nil, err
	}
	b, protocolLog := newBrowser(cfg)
	if b.policy, err = startPolicy(cfg); err != nil {
		return nil, err
	}
	proc, err := startProcess(cfg, executable, b.policy.address())
	if err != nil {
		return nil, errors.Join(err, b.policy.close())
	}
	b.host = proc
	err = b.open(ctx, driver.Connection{
		Messages: proc.messages, Commands: proc.commands, Headed: cfg.headed, Profile: cfg.persistent, Logger: protocolLog,
	})
	if err != nil {
		err = startError(proc, err)
		return nil, errors.Join(err, b.shutdown(0))
	}
	return b, nil
}

// newBrowser returns one without a host, and the log for the messages of its driver, which is nil
// when nobody wants them.
func newBrowser(cfg *launchConfig) (b *Browser, protocolLog *slog.Logger) {
	log := &cleanLog{Handler: slog.DiscardHandler, sets: map[*redact.Set]struct{}{}}
	if cfg.logger != nil {
		log.Handler = cfg.logger.Handler()
		protocolLog = slog.New(log)
	}
	return &Browser{browserState{
		name: cfg.browser, log: slog.New(log), clean: log, lost: make(chan struct{}), dial: cfg.dial, slowMo: cfg.slowMo, workDir: cfg.workDir, contexts: map[driver.ContextID]*BrowserContext{}, pages: map[driver.PageID]*Page{}, downloads: map[driver.DownloadID]*Download{}, traffic: map[driver.RequestID]*Request{},
		performance: performance{turn: newTurn()},
	}}, protocolLog
}

// open speaks to the browser of the host.
func (b *Browser) open(ctx context.Context, c driver.Connection) (err error) {
	c.Script, c.Tell, c.Sink, c.Files = injected.Early(), injected.Tell, b.receive, b.host.files()
	b.driver, err = drivers[b.name].Open(ctx, c)
	return err
}

// Version returns the version without a name, such as "161.0.8219.4".
func (b *Browser) Version() string { return b.driver.Version() }

// Done is closed when the browser is gone.
func (b *Browser) Done() <-chan struct{} { return b.lost }

// Contexts returns the open contexts, oldest first.
func (b *Browser) Contexts() []*BrowserContext {
	b.mu.Lock()
	defer b.mu.Unlock()
	open := slices.Collect(maps.Values(b.contexts))
	open = slices.DeleteFunc(open, func(c *BrowserContext) bool { return c.closed || c.closing })
	slices.SortFunc(open, func(x, y *BrowserContext) int { return cmp.Compare(x.number, y.number) })
	return open
}

// Close stops the browser and removes its profile. It is safe to call twice.
func (b *Browser) Close() error { return b.shutdown(closeLimit) }

// shutdown asks the browser to close and kills it when patience is over.
func (b *Browser) shutdown(patience time.Duration) error {
	b.closeOnce.Do(func() {
		var err error
		for _, c := range b.Contexts() {
			if len(c.recordings()) > 0 || len(c.allVideos()) > 0 { // their contents are still in the pages
				err = errors.Join(err, c.Close())
			}
		}
		b.mu.Lock()
		b.closing = true
		b.failDownloads(nil)
		open := slices.Collect(maps.Values(b.contexts))
		b.mu.Unlock()
		for _, c := range open { // its files are in the directory of the process
			err = errors.Join(err, c.tracing.drop(nil))
		}
		if b.driver != nil { // or it has not started
			b.driver.Close()
		}
		err = errors.Join(err, b.host.stop(patience))
		<-b.lost
		for _, c := range open {
			err = errors.Join(err, c.policy.close()) // its own, or that of the browser
		}
		if e := errors.Join(err, b.policy.close()); e != nil {
			b.closeErr = fmt.Errorf("close the browser: %w", e)
		}
	})
	return b.closeErr
}

func newContextConfig(opts []ContextOption) contextConfig {
	return makeContextConfig(func(c *contextConfig) {
		for _, o := range opts {
			o.applyContext(c)
		}
	})
}

func makeContextConfig(apply func(*contextConfig)) contextConfig {
	cfg := contextConfig{
		page:            driver.Settings{Size: driver.Size{Width: 1280, Height: 720}, Media: defaultMedia},
		testIDAttribute: "data-testid",
		actionTimeout:   DefaultActionTimeout, expectTimeout: DefaultExpectTimeout,
		hydrationGrace: 500 * time.Millisecond, maxDownload: DefaultMaxDownload,
	}
	apply(&cfg)
	cfg.limits()
	if cfg.page.NoJavaScript {
		cfg.hydrationGrace = 0 // no script comes to life
	}
	return cfg
}

// limits puts the defaults in place of times that are none.
func (c *contextConfig) limits() {
	if c.actionTimeout <= 0 {
		c.actionTimeout = DefaultActionTimeout
	}
	if c.navigationTimeout <= 0 {
		c.navigationTimeout = c.actionTimeout
	}
	if c.expectTimeout <= 0 {
		c.expectTimeout = DefaultExpectTimeout
	}
}

func (c *contextConfig) check() error {
	switch {
	case c.maxDownload <= 0:
		return fmt.Errorf("%w: MaxDownload of %d bytes", ErrInvalid, c.maxDownload)
	case c.keepBodies < 0:
		return fmt.Errorf("%w: KeepBodies of %d bytes", ErrInvalid, c.keepBodies)
	}
	if c.storageState != nil {
		if err := c.storageState.check(); err != nil {
			return err
		}
	}
	if c.video != nil {
		if err := c.video.check(); err != nil {
			return err
		}
	}
	if err := checkEngines(c.engines); err != nil {
		return err
	}
	return c.checkPage()
}

// NewContext creates an isolated session: own cookies, cache and storage. Only the
// clipboard belongs to the whole browser: what one context copies, another can paste,
// also after the first is closed. So use one browser for each customer.
func (b *Browser) NewContext(ctx context.Context, opts ...ContextOption) (*BrowserContext, error) {
	return b.newContext(ctx, opts, false)
}

func (b *Browser) newContext(ctx context.Context, opts []ContextOption, ownedByPage bool) (*BrowserContext, error) {
	cfg := newContextConfig(opts)
	if err := cfg.check(); err != nil {
		return nil, openError(err)
	}
	ctx, cancel := withDefaultTimeout(ctx, cfg.actionTimeout)
	defer cancel()
	c, err := b.createContext(ctx, cfg, ownedByPage)
	if err != nil {
		return nil, openError(err)
	}
	return c, nil
}

// NewPage opens a page in a new context. Closing the page closes the context.
func (b *Browser) NewPage(ctx context.Context, opts ...ContextOption) (*Page, error) {
	c, err := b.newContext(ctx, opts, true)
	if err != nil {
		return nil, err
	}
	p, err := c.NewPage(ctx)
	if err != nil {
		return nil, errors.Join(err, c.Close())
	}
	return p, nil
}

func openError(err error) error {
	if e, ok := errors.AsType[*Error](err); ok {
		return e
	}
	return &Error{Op: "new context", Kind: errorKind(err), Reason: err.Error(), Err: err}
}

// BrowserContext is an isolated session inside a browser, see Browser.NewContext.
//
//saltimbanquetest:wrap
type BrowserContext struct{ contextState }

// Browser returns the browser of the context.
func (c *BrowserContext) Browser() *Browser { return c.browser }

// Closed reports whether the context is closed, or about to be.
func (c *BrowserContext) Closed() bool {
	c.browser.mu.Lock()
	defer c.browser.mu.Unlock()
	return c.closed || c.closing
}

// PageOption changes BrowserContext.NewPage.
type PageOption interface{ applyPage(*driver.NewPage) }

type pageOption func(*driver.NewPage)

func (o pageOption) applyPage(c *driver.NewPage) { o(c) }

// Background opens the page behind the one that a headed browser shows. A page works in the
// background as it does in front.
func Background() PageOption { return pageOption(func(c *driver.NewPage) { c.Background = true }) }

// NewPage opens a page in this context.
func (c *BrowserContext) NewPage(ctx context.Context, opts ...PageOption) (p *Page, err error) {
	var cfg driver.NewPage
	for _, o := range opts {
		o.applyPage(&cfg)
	}
	err = c.do(ctx, "new page", "", func(ctx context.Context) error {
		p, err = c.openPage(ctx, cfg)
		return err
	})
	return p, err
}

// do runs an action of the context with the default limit of actions, and builds its error.
func (c *BrowserContext) do(ctx context.Context, op, target string, run func(context.Context) error) error {
	return c.around(ctx, op, target, func(ctx context.Context) error {
		if err := run(ctx); err != nil {
			return c.fail(op, target, err)
		}
		return nil
	})
}

// fail builds the error of an operation on this context. An *Error passes through as it is.
func (c *BrowserContext) fail(op, target string, err error) error {
	if e, ok := errors.AsType[*Error](err); ok {
		return e
	}
	return c.redact(&Error{Op: op, Target: target, Kind: errorKind(err), Reason: reasonOf(err), Err: err})
}

// Pages lists the open pages, popups included, oldest first.
func (c *BrowserContext) Pages() []*Page {
	c.browser.mu.Lock()
	defer c.browser.mu.Unlock()
	var open []*Page
	for _, p := range c.pages {
		if p.readyDone && p.initErr == nil && !p.hidden && p.gone == nil {
			open = append(open, p)
		}
	}
	return open
}

// OpeningPages lists pages that the browser has announced and that cannot be used yet.
// Most of them are in Pages some milliseconds later. A tab that is only a download never
// is.
func (c *BrowserContext) OpeningPages() []*Page {
	c.browser.mu.Lock()
	defer c.browser.mu.Unlock()
	var opening []*Page
	for _, p := range c.pages {
		if !p.readyDone && !p.hidden {
			opening = append(opening, p)
		}
	}
	return opening
}

// Close closes the context and its pages.
func (c *BrowserContext) Close() error {
	c.closeOnce.Do(func() { c.closeErr = c.close() })
	return c.closeErr
}
