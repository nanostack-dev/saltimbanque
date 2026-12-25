package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

// DragTo drags the element onto another one, with native drag and drop or with
// plain mouse events, as the page wants it. It takes hold in the middle, or at the point
// of From, and drops in the middle of the target, or at the point of At.
func (l *Locator) DragTo(ctx context.Context, target *Locator, opts ...ActionOption) error {
	const op = "drag"
	cfg, err := newActionConfig(op, opts)
	if err == nil && (target == nil || target.page != l.page) {
		err = fmt.Errorf("%w: the target of a drag must be on the same page", ErrInvalid)
	}
	if err != nil {
		return l.invalidOption(op, err)
	}
	if err := target.invalid(op); err != nil {
		return err
	}
	return l.perform(ctx, op, func(ctx context.Context) error {
		ctx, cancel := l.page.actionContext(ctx)
		defer cancel()
		return l.dragTo(ctx, op, target, cfg)
	})
}

func (l *Locator) dragTo(ctx context.Context, op string, target *Locator, cfg actionConfig) (err error) {
	p := l.page
	source, drop := &pointer{cfg: cfg, hover: true}, &pointer{cfg: cfg, hover: true}
	source.cfg.position = cfg.from
	if cfg.trial {
		if err := (attempts{op: op, locator: l}).run(ctx, inTurn(source.moveOnto)); err != nil {
			return err
		}
		return attempts{op: op, locator: target}.run(ctx, inTurn(drop.moveOnto))
	}
	// The gesture lasts until the drop, so it keeps the turn.
	err = attempts{op: op, locator: l}.run(ctx, func(ctx context.Context, s *spot) error { return s.takeTurn(ctx, true, source.grab) })
	if err != nil {
		return err // what is pressed now belongs to somebody else
	}
	defer p.gesture.give()
	drop.dragged = source.dragged
	if err = (attempts{op: op + " to", locator: target}).run(ctx, drop.dropOnto); err != nil {
		p.releaseInput() //nolint:contextcheck // the button must not stay down, also after the end of ctx
	}
	return err
}

// grab moves onto the element and presses the button.
func (g *pointer) grab(ctx context.Context, s *spot) error {
	p := s.page
	if err := g.moveOnto(ctx, s); err != nil {
		return err
	}
	// The mouse is there and the element did not move away: now guard the press.
	guard := injected.GuardMouse
	if g.cfg.force {
		guard = injected.GuardNone
	}
	t, err := g.aimWith(ctx, s, s.query(), nil, guard)
	if err != nil {
		return err
	}
	defer t.disarm()
	if err := p.moveMouse(ctx, s.frame, t.at); err != nil {
		return notRouted(err)
	}
	if err := p.pressMouse(ctx, "left", 1); err != nil {
		return err
	}
	v, err := t.verdict(ctx, true)
	if err != nil {
		p.releaseInput() //nolint:contextcheck // as in DragTo
		return err
	}
	if err := missed(v); err != nil {
		// The guard also swallows the release, so the page has seen nothing.
		return errors.Join(p.releaseMouse(ctx, "left", 1), err)
	}
	g.dragged = t
	return nil
}

const (
	// dragStart is a move that starts a drag: libraries wait for up to 10 px.
	dragStart = 12
	// dragSteps is the number of moves to the target: native drops need one over it.
	dragSteps = 4
	// dragRests is how often the mouse moves on the spot before it lets go. A browser
	// repeats dragover for as long as the mouse rests, and SortableJS counts on it: it
	// ignores its rows for 30 ms after each change, also when it uses mouse events.
	// Synthetic input has no such repeat, and no event tells when the page is ready.
	dragRests  = 3
	dragRepeat = 50 * time.Millisecond
)

// dropOnto moves to the element and lets go. A page may make room when the drag
// starts, so the target is measured again then. It is not measured again on arrival:
// in a sorted list it has just given its place to the dragged element.
func (g *pointer) dropOnto(ctx context.Context, s *spot) error {
	p := s.page
	if err := g.isHeld(); err != nil {
		return err
	}
	states, guard := hoverStates, injected.GuardDrag
	if g.cfg.force {
		states = nil
	}
	if g.cfg.force || g.carries {
		guard = injected.GuardNone
	}
	t, err := g.aimWith(ctx, s, s.query(), states, guard)
	if err != nil {
		return err
	}
	if !g.carries {
		g.carries = true
		from, err := p.pointerAt(ctx)
		if err != nil {
			return err
		}
		part := min(1, dragStart/max(1, math.Hypot(t.at.X-from.X, t.at.Y-from.Y)))
		if err := p.moveMouse(ctx, nil, from.towards(t.at, part)); err != nil {
			return err
		}
		if t, err = g.aimWith(ctx, s, s.held(t.id, s.budget()), states, injected.GuardNone); err != nil {
			return err
		}
	}
	p.tellAim(ctx, t.at)
	if err := p.dragMouse(ctx, t.at); err != nil {
		return err
	}
	for range dragRests {
		if err := pause(ctx, dragRepeat); err != nil {
			return err
		}
		if err := p.moveMouse(ctx, nil, t.at); err != nil {
			return err
		}
	}
	if err := s.stays(ctx, t.adapter); err != nil {
		return err
	}
	if err := g.isHeld(); err != nil {
		return err
	}
	return g.release(ctx, t)
}

// isHeld fails when the document of the dragged element is gone, and the drag with it.
func (g *pointer) isHeld() error {
	p := g.dragged.spot.page
	p.browser.mu.Lock()
	defer p.browser.mu.Unlock()
	if !g.dragged.spot.frame.shows(g.dragged.adapter.ctx.js) {
		return notKept("another document came during the drag, so nothing is dragged any more")
	}
	return nil
}

// release lets go, and proves that the page has seen it: a dialog takes the release too.
func (g *pointer) release(ctx context.Context, t *aimed) error {
	p := t.spot.page
	b := p.beginBarrier()
	defer b.end()
	isNative := p.driver.Dragging() // its end is no event of the mouse
	for {
		err := p.releaseMouse(ctx, "left", 1)
		if err == nil && !g.cfg.noWait {
			err = b.finish(ctx)
		}
		if isNative || b.released(t.adapter, g.dragged.adapter) || err != nil && !errors.Is(err, errPageClosed) || g.cfg.noWait && b.navigated() {
			return p.afterInput(err)
		}
		if err != nil {
			return err
		}
		next, _ := b.unguarded(ctx, t.spot)
		switch {
		case b.released(t.adapter, g.dragged.adapter):
			return nil
		case next.release:
			return notKept("another document came during the drag, and got its end")
		case !b.newDialog():
			return notKept("nothing tells that the page has seen the end of the drag")
		}
	}
}

// dragMouse moves in steps from where the pointer is.
func (p *Page) dragMouse(ctx context.Context, to point) error {
	from, err := p.pointerAt(ctx)
	if err != nil {
		return err
	}
	for i := 1; i <= dragSteps; i++ {
		if err := p.moveMouse(ctx, nil, from.towards(to, float64(i)/dragSteps)); err != nil {
			return err
		}
	}
	return nil
}

// towards returns the point after a part of the way.
func (p point) towards(to point, part float64) point {
	return point{p.X + (to.X-p.X)*part, p.Y + (to.Y-p.Y)*part}
}

func (p *Page) pointerAt(ctx context.Context) (point, error) {
	if err := p.input.turn.take(ctx); err != nil {
		return point{}, err
	}
	defer p.input.turn.give()
	return p.input.at, nil
}
