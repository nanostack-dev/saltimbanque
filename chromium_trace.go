package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/redact"
	"github.com/nanostack-dev/saltimbanque/internal/trace"
)

// ChromiumTrace changes ChromiumBrowser.StartTracing.
type ChromiumTrace struct {
	Page *Page // whose processes are recorded; nil for the whole browser

	// Categories replaces the default ones, which the panel "Performance" of the developer
	// tools reads.
	Categories []string

	Screenshots bool // many small pictures of Page, which they need
}

// StartTracing records what the browser does in each millisecond: scripts, layout, painting. Open
// the file in the panel "Performance" of the developer tools of Chrome. For the steps of a test see
// Tracing. A browser makes one such recording at a time.
//
//	if err := browser.Chromium().StartTracing(ctx, saltimbanque.ChromiumTrace{Page: page}); err != nil {
//		return err
//	}
//	if _, err := page.Goto(ctx, "https://example.com"); err != nil {
//		return err
//	}
//	return browser.Chromium().StopTracing(ctx, file)
func (b *ChromiumBrowser) StartTracing(ctx context.Context, o ChromiumTrace) error {
	const op = "start a performance trace"
	ctx, cancel := withDefaultTimeout(ctx, DefaultActionTimeout)
	defer cancel()
	tracer, able := b.browser.driver.(driver.Tracer)
	if !able {
		return b.browser.fail(op, errOnlyChromium)
	}
	var page driver.PageID
	if o.Page != nil {
		if o.Page.browser != b.browser {
			return b.browser.fail(op, fmt.Errorf("%w: the page is of another browser", ErrInvalid))
		}
		page = o.Page.id
	}
	if o.Screenshots && o.Page == nil {
		return b.browser.fail(op, fmt.Errorf("%w: Screenshots are of one page: set Page too", ErrInvalid))
	}
	for _, name := range o.Categories {
		if name == "" {
			return b.browser.fail(op, fmt.Errorf("%w: a category has no name", ErrInvalid))
		}
	}
	p := &b.browser.performance
	if err := p.turn.take(ctx); err != nil {
		return b.browser.fail(op, err)
	}
	defer p.turn.give()
	if p.now != nil {
		return b.browser.fail(op, fmt.Errorf("%w: the browser records one already: call StopTracing first", ErrInvalid))
	}
	now, err := tracer.StartTrace(ctx, page, slices.Clone(o.Categories), o.Screenshots)
	if err != nil {
		return b.browser.fail(op, ended(err))
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.now, p.secrets = now, &redact.Set{}
	return nil
}

// StopTracing ends StartTracing and writes the recording as JSON.
//
// It covers the texts of AddSecrets. A recording that can have one in a picture gets no pictures.
func (b *ChromiumBrowser) StopTracing(ctx context.Context, to io.Writer) error {
	const op = "stop the performance trace"
	ctx, cancel := withDefaultTimeout(ctx, DefaultActionTimeout)
	defer cancel()
	p := &b.browser.performance
	if err := p.turn.take(ctx); err != nil {
		return b.browser.fail(op, err)
	}
	defer p.turn.give()
	if p.now == nil {
		return b.browser.fail(op, fmt.Errorf("%w: nothing is recorded: call StartTracing first", ErrInvalid))
	}
	for _, c := range b.browser.everyContext() {
		p.forget(c) // it goes on, but not in this recording
	}
	p.mu.Lock()
	now, secrets := p.now, p.secrets
	p.now, p.secrets = nil, nil
	p.mu.Unlock()
	var err error
	if len(secrets.Secrets()) == 0 {
		err = now.Stop(ctx, to)
	} else {
		from, raw := io.Pipe()
		go func() { raw.CloseWithError(now.Stop(ctx, raw)) }()
		err = trace.CleanPerformance(ctx, from, to, secrets)
		from.CloseWithError(errors.New("nobody reads any more"))
	}
	if err != nil {
		return b.browser.fail(op, ended(err))
	}
	return nil
}

// performance is the recording of StartTracing. Whoever has the turn starts or stops it.
type performance struct {
	turn turn

	mu      sync.Mutex
	now     driver.Trace // nil without one
	secrets *redact.Set  // of the contexts that were closed since
}

// forget keeps the secrets of a context that closes: the recording can have them.
func (p *performance) forget(c *BrowserContext) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.now != nil {
		for _, secret := range c.secrets.Secrets() {
			p.secrets.Add(secret)
		}
	}
}

// ended says in the words of the program that a session of the driver is over.
func ended(err error) error {
	if errors.Is(err, driver.ErrDetached) {
		return errSessionOver
	}
	return err
}
