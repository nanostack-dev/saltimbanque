package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

// HandlerOption configures AddLocatorHandler.
type HandlerOption interface{ applyHandler(*handlerConfig) }

type handlerConfig struct {
	times int // 0: always
	stays bool
	err   error
}

type handlerOption func(*handlerConfig)

func (o handlerOption) applyHandler(c *handlerConfig) { o(c) }

// StaysVisible does not wait until the element is gone after the function of
// AddLocatorHandler. The function then runs before every try of an action while the element
// is visible, so it should look for itself what there is to do.
func StaysVisible() HandlerOption { return handlerOption(func(c *handlerConfig) { c.stays = true }) }

// AddLocatorHandler calls handler when l is visible before an action or a check of an
// element, so that it can close a cookie banner or another overlay that comes at any time.
// Then the action goes on. The element must be gone after the call, unless StaysVisible is
// set.
//
//	banner := page.GetByRole("dialog", saltimbanque.Name("Cookies"))
//	page.AddLocatorHandler(banner, func(ctx context.Context, l *saltimbanque.Locator) error {
//		return l.GetByRole("button", saltimbanque.Name("Reject all")).Click(ctx)
//	})
//
// One function runs at a time, and what it does calls no other one. Its time counts for the
// action that waits. An error does not end that action: when the action fails too, the Note
// of its Error has both. Reads, actions with Force, the keyboard and the mouse do not look
// for overlays.
func (p *Page) AddLocatorHandler(l *Locator, handler func(ctx context.Context, l *Locator) error, opts ...HandlerOption) *Listener {
	o := &overlay{locator: l, handler: handler}
	for _, option := range opts {
		option.applyHandler(&o.cfg)
	}
	o.err = o.cfg.err
	switch {
	case l == nil || handler == nil:
		o.err = errors.New("it needs a locator and a function")
	case l.page != p:
		o.err = errors.New("the locator is of another page")
	case l.err != nil:
		o.err = l.err
	default:
		o.inMain = (l.root == nil || l.root.parent == nil) && len(l.frames) == 0 && !ownerPart.MatchString(l.selector)
	}
	mu := &p.browser.mu
	mu.Lock()
	defer mu.Unlock()
	p.overlayCount++
	o.id = p.overlayCount
	p.overlays = append(p.overlays, o)
	return &Listener{of: p, over: p.goneCh, stop: func() {
		mu.Lock()
		defer mu.Unlock()
		p.overlays = without(p.overlays, o)
	}}
}

type overlay struct {
	id      int64
	locator *Locator
	handler func(context.Context, *Locator) error
	cfg     handlerConfig
	err     error // it can never work
	inMain  bool  // the main document has it, so one call asks for it and for the element of an action

	// Guarded by browserState.mu.
	calls  int
	closed bool // the function has run, and nobody has seen since that the element is gone
}

// overlaid ends a try before it did anything.
type overlaid struct{ by *overlay }

func (o *overlaid) Error() string { return o.by.locator.String() + " is visible" }

// overlays are those that a try looks for.
type overlays struct {
	list      []*overlay
	elsewhere bool // some are in an iframe
}

// overlayLook is how long one call may poll while an overlay can come in another document.
const overlayLook = 250 * time.Millisecond

// overlayRest is what an action keeps for itself when a function takes all of its time.
const overlayRest = 200 * time.Millisecond

// findOverlays starts to look for overlays. passed is one whose function has just run.
func (s *spot) findOverlays(ctx context.Context, passed *overlay) error {
	p := s.page
	mu := &p.browser.mu
	mu.Lock()
	var here, elsewhere []*overlay
	if !p.overlayRuns {
		for _, o := range p.overlays {
			switch {
			case o.err != nil:
				defer mu.Unlock()
				return &obstacle{kind: ErrInvalid, final: true, reason: "AddLocatorHandler: " + o.err.Error()}
			case o == passed && o.cfg.stays:
			case o.inMain:
				here = append(here, o)
			default:
				elsewhere = append(elsewhere, o)
			}
		}
	}
	mu.Unlock()
	if len(here)+len(elsewhere) == 0 {
		return nil
	}
	s.overlays = &overlays{list: here, elsewhere: len(elsewhere) > 0}
	for _, o := range elsewhere {
		visible := false
		err := attempts{op: "look for an overlay", locator: o.locator, instant: true, skipBusy: true}.run(ctx, func(ctx context.Context, s *spot) error {
			if !s.visible {
				return nil
			}
			var r injected.ReadResult
			q := s.query()
			q.Selector += " >> visible=true"
			err := s.frame.ask(ctx, injected.Read, injected.ReadArgs{Query: q, What: injected.ReadCount}, &r)
			visible = err == nil && r.Status == injected.OK && string(r.Value) != "0"
			return err
		})
		if err != nil && !noFrame(err) {
			return err
		}
		if visible {
			return s.overlays.found(o)
		}
		o.gone(p)
	}
	return nil
}

// overlaysHere are those that the next call can ask for.
func (s *spot) overlaysHere() []injected.Overlay {
	if s.overlays == nil || s.frame.parent != nil {
		return nil
	}
	mu := &s.page.browser.mu
	mu.Lock()
	defer mu.Unlock()
	var list []injected.Overlay
	for _, o := range s.overlays.list {
		_, selector := o.locator.hops()
		list = append(list, injected.Overlay{ID: o.id, Selector: selector, Wait: o.closed})
	}
	return list
}

// seen reads the part of an answer that is about overlays.
func (v *overlays) seen(s *spot, r injected.Result) error {
	if s.frame.parent != nil {
		return nil // it was not asked
	}
	for _, o := range v.list {
		if r.Status == injected.Overlaid && r.ID == o.id {
			return v.found(o)
		}
	}
	for _, o := range v.list {
		o.gone(s.page)
	}
	return nil
}

func (v *overlays) found(o *overlay) error {
	mu := &o.locator.page.browser.mu
	mu.Lock()
	defer mu.Unlock()
	if !o.closed {
		return &overlaid{o}
	}
	return &obstacle{kind: ErrCovered, reason: fmt.Sprintf("the overlay %s is still visible after it was closed", o.locator)}
}

// gone notes that the element is not visible, so that the function can run again.
func (o *overlay) gone(p *Page) {
	mu := &p.browser.mu
	mu.Lock()
	defer mu.Unlock()
	if o.closed {
		o.closed = false
		o.used(p)
	}
}

// used takes an overlay away that has had all its calls. browserState.mu is held.
func (o *overlay) used(p *Page) {
	if o.cfg.times > 0 && o.calls >= o.cfg.times {
		p.overlays = without(p.overlays, o)
	}
}

// closeOverlay calls the function for an overlay that is visible.
func (p *Page) closeOverlay(ctx context.Context, o *overlay) error {
	mu := &p.browser.mu
	mu.Lock()
	if p.overlayRuns || o.closed || !slices.Contains(p.overlays, o) {
		mu.Unlock()
		return nil // another action was faster, or it was stopped
	}
	p.overlayRuns = true
	o.calls++
	mu.Unlock()
	// It ends a little before the action, so that its error can tell why the action failed.
	var cancel context.CancelFunc
	inner := ctx
	if deadline, ok := ctx.Deadline(); ok {
		inner, cancel = context.WithDeadline(ctx, deadline.Add(-min(overlayRest, time.Until(deadline)/4)))
		defer cancel()
	}
	done := make(chan error, 1)
	go func() {
		err := errNoReturn
		defer func() {
			mu.Lock()
			p.overlayRuns = false
			if o.cfg.stays {
				o.used(p)
			} else {
				o.closed = true
			}
			mu.Unlock()
			done <- err
		}()
		err = o.handler(inner, o.locator)
	}()
	select {
	case err := <-done:
		if err != nil {
			p.remark(fmt.Sprintf("closing the overlay %s failed: %v", o.locator, err))
		}
		return nil
	case <-ctx.Done():
		return &obstacle{kind: ErrCovered, reason: fmt.Sprintf("what closes the overlay %s has not ended", o.locator)}
	}
}
