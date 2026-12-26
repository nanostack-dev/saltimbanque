package saltimbanque

import (
	"cmp"
	"context"
	"fmt"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// navBarrier notices main frame navigations that an action starts. Playwright
// calls it SignalBarrier (server/frames.ts).
type navBarrier struct {
	page    *Page
	dialogs int // of the page that had closed when the barrier began

	// Guarded by browserState.mu.
	open bool // a navigation started and has neither committed nor failed
	seen bool // a navigation started
	told map[driver.World]told

	refused error // why the browser has not started a navigation
}

// settle waits until the main frame has no navigation under way: one that has
// started must commit or fail first. Call it before every attempt of every action
// and expectation.
func (p *Page) settle(ctx context.Context) error {
	f := p.mainFrame()
	start := -1
	target := ""
	held, _ := ctx.Value(routeKey{}).(*Route)
	var never error
	err := p.await(ctx, func() bool {
		if start < 0 {
			start = f.navSeq
		}
		if f.pending == nil || f.navSeq != start {
			return true
		}
		if held != nil && held.verdict == nil && f.pending.request == held.request {
			never = errHoldsDocument
			return true
		}
		if f.pending.request != nil {
			target = f.pending.request.URL()
		}
		return false
	})
	if never != nil {
		return never
	}
	return phase(fmt.Sprintf("a navigation to %q has started and the server does not answer", target), err)
}

// errHoldsDocument is for a handler of a route that would wait for itself.
var errHoldsDocument = fmt.Errorf("%w: this route holds the document that the page waits for: decide about the request first", ErrInvalid)

// beginBarrier starts to watch for navigations. Call it before the input, then
// wait after it, and end in any case.
func (p *Page) beginBarrier() *navBarrier {
	p.browser.mu.Lock()
	defer p.browser.mu.Unlock()
	b := &navBarrier{page: p, dialogs: p.dialogSeq, told: map[driver.World]told{}}
	if p.dialog != nil {
		b.dialogs--
	}
	p.barriers[b] = struct{}{}
	return b
}

// wait returns when every main frame navigation that started since the barrier
// began has committed or failed. It does not wait for "load". It fails when the browser has
// ignored one.
func (b *navBarrier) wait(ctx context.Context) error {
	const stalled = "the action started a navigation and the server does not answer"
	// One round trip: after it, the events that the input caused have arrived. The
	// browser can hold the answer back until the navigation is over.
	if err := b.page.driverError(b.page.driver.Settle(ctx)); err != nil {
		if b.navigated() {
			return phase(stalled, err)
		}
		return err
	}
	var refused error
	err := b.page.await(ctx, func() bool {
		refused = b.refused
		return !b.open
	})
	return cmp.Or(phase(stalled, err), refused)
}

// navigated reports whether a navigation started since the barrier began.
func (b *navBarrier) navigated() bool {
	b.page.browser.mu.Lock()
	defer b.page.browser.mu.Unlock()
	return b.seen
}

// newDialog reports whether a dialog was open since the barrier began, or a new one
// since the last call. The browser drops all input of a page with an open dialog.
func (b *navBarrier) newDialog() bool {
	b.page.browser.mu.Lock()
	defer b.page.browser.mu.Unlock()
	before := b.dialogs
	b.dialogs = b.page.dialogSeq
	return b.dialogs != before
}

// end stops watching.
func (b *navBarrier) end() {
	b.page.browser.mu.Lock()
	defer b.page.browser.mu.Unlock()
	delete(b.page.barriers, b)
}

// ask runs a question to the page. With noWait, a navigation that waits for its server does
// not hold it up: the error is errInterrupted then.
func (b *navBarrier) ask(ctx context.Context, noWait bool, fn func(context.Context) error) error {
	if noWait {
		return b.unlessNavigated(ctx, fn)
	}
	return fn(ctx)
}

// unlessNavigated runs fn, usually a script that reads the verdict of a click. The
// browser holds back the answer of a script while a navigation waits for its server,
// so it returns errInterrupted as soon as one has started since the barrier began.
func (b *navBarrier) unlessNavigated(ctx context.Context, fn func(context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- fn(ctx) }()
	interrupted := make(chan error, 1)
	go func() {
		interrupted <- b.page.await(ctx, func() bool { return b.seen })
	}()
	select {
	case err := <-done:
		return err
	case err := <-interrupted:
		select {
		case result := <-done: // both at once: the answer is worth more
			return result
		default:
		}
		if err != nil {
			return err
		}
		return errInterrupted
	}
}
