package saltimbanque

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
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
	ctx, cancel := withDefaultTimeout(ctx, launchLimit)
	defer cancel()
	b, err := launch(ctx, &cfg)
	// The dynamic linker of glibc fails at random; Playwright also tries once more.
	if err != nil && strings.Contains(err.Error(), "Inconsistency detected by ld.so") {
		b, err = launch(ctx, &cfg)
	}
	if err != nil {
		var kind error
		for _, k := range []error{ErrInvalid, ErrUnsupported} {
			if errors.Is(err, k) {
				kind = k
			}
		}
		return nil, &Error{Op: "launch", Kind: kind, Reason: err.Error(), Err: err}
	}
	return b, nil
}

func launch(ctx context.Context, cfg *launchConfig) (*Browser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cfg.browser = cmp.Or(cfg.browser, Chromium)
	if cfg.kind() == nil {
		return nil, fmt.Errorf("%w: this version cannot drive %q, only %q", ErrUnsupported, cfg.browser, Chromium)
	}
	executable, err := findBrowser(cfg)
	if err != nil {
		return nil, err
	}
	log := &cleanLog{Handler: slog.DiscardHandler, sets: map[*redact.Set]struct{}{}}
	var protocolLog *slog.Logger // off costs nothing
	if cfg.logger != nil {
		log.Handler = cfg.logger.Handler()
		protocolLog = slog.New(log)
	}
	b := &Browser{browserState{
		name: cfg.browser, log: slog.New(log), clean: log, lost: make(chan struct{}), contexts: map[driver.ContextID]*BrowserContext{}, pages: map[driver.PageID]*Page{}, downloads: map[driver.DownloadID]*Download{}, traffic: map[driver.RequestID]*Request{},
	}}
	proxyAddr := ""
	if cfg.dial != nil {
		if b.policy, err = startPolicy(cfg.dial); err != nil {
			return nil, err
		}
		proxyAddr = b.policy.proxy.Addr()
	}
	if b.proc, err = startProcess(cfg, executable, proxyAddr); err != nil {
		return nil, errors.Join(err, b.policy.close())
	}
	b.driver, err = cfg.kind().Open(ctx, driver.Connection{
		Messages: b.proc.messages, Commands: b.proc.commands, Headed: cfg.headed,
		Script: injected.Early(), Tell: injected.Tell, Logger: protocolLog, Sink: b.receive,
	})
	if err != nil {
		err = startError(b.proc, err)
		return nil, errors.Join(err, b.shutdown(0))
	}
	return b, nil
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
		b.mu.Lock()
		b.closing = true
		b.failDownloads(nil)
		open := slices.Collect(maps.Values(b.contexts))
		b.mu.Unlock()
		var err error
		for _, c := range open { // its files are in the directory of the process
			err = errors.Join(err, c.tracing.drop(nil))
		}
		if b.driver != nil { // or it has not started
			b.driver.Close()
		}
		err = errors.Join(err, b.proc.stop(patience))
		<-b.lost
		if e := errors.Join(err, b.policy.close()); e != nil {
			b.closeErr = fmt.Errorf("close the browser: %w", e)
		}
	})
	return b.closeErr
}

func newContextConfig(opts []ContextOption) contextConfig {
	cfg := contextConfig{
		width: 1280, height: 720, testIDAttribute: "data-testid",
		actionTimeout: DefaultActionTimeout, expectTimeout: DefaultExpectTimeout,
		hydrationGrace: 500 * time.Millisecond, maxDownload: DefaultMaxDownload,
	}
	for _, o := range opts {
		o.applyContext(&cfg)
	}
	if cfg.actionTimeout <= 0 {
		cfg.actionTimeout = DefaultActionTimeout
	}
	if cfg.expectTimeout <= 0 {
		cfg.expectTimeout = DefaultExpectTimeout
	}
	return cfg
}

func (c *contextConfig) settings() driver.Settings {
	return driver.Settings{
		Width: c.width, Height: c.height, UserAgent: c.userAgent, Locale: c.locale, Timezone: c.timezone,
		ColorScheme: cmp.Or(c.colorScheme, "light"), Headers: c.headers, IgnoreHTTPSErrors: c.ignoreHTTPSErrors,
	}
}

func (c *contextConfig) check() error {
	switch {
	case c.width <= 0 || c.height <= 0 || float64(c.width)*float64(c.height) > maxPixels:
		return fmt.Errorf("viewport: %w: a page of %dx%d pixels has no area or more than %d million pixels", ErrInvalid, c.width, c.height, maxPixels/1_000_000)
	case c.maxDownload <= 0:
		return fmt.Errorf("%w: MaxDownload of %d bytes", ErrInvalid, c.maxDownload)
	case c.keepBodies < 0:
		return fmt.Errorf("%w: KeepBodies of %d bytes", ErrInvalid, c.keepBodies)
	case c.colorScheme != "" && c.colorScheme != "light" && c.colorScheme != "dark":
		return fmt.Errorf("%w: color scheme %q is neither light nor dark", ErrInvalid, c.colorScheme)
	}
	return nil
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

// NewPage opens a page in this context.
func (c *BrowserContext) NewPage(ctx context.Context) (p *Page, err error) {
	err = c.do(ctx, "new page", "", func(ctx context.Context) error {
		p, err = c.openPage(ctx, false)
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

// StorageState reads cookies and the local storage of every origin visited.
func (c *BrowserContext) StorageState(ctx context.Context) (s *StorageState, err error) {
	err = c.do(ctx, "storage state", "", func(ctx context.Context) error {
		s, err = c.save(ctx)
		if err != nil {
			return c.closedOr(c.browser.rootError(err))
		}
		return nil
	})
	return s, err
}

// Close closes the context and its pages.
func (c *BrowserContext) Close() error {
	c.closeOnce.Do(func() { c.closeErr = c.close() })
	return c.closeErr
}
