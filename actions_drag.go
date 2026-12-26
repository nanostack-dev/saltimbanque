package saltimbanque

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

// DragTo drags the element onto another one, with native drag and drop or with
// plain mouse events, as the page wants it. It takes hold in the middle, or at the point
// of From, and drops in the middle of the target, or at the point of At. Steps(n) sends n
// moves on the way.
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
		if err := (attempts{op: op, locator: l, overlays: !cfg.force}).run(ctx, inTurn(source.moveOnto)); err != nil {
			return err
		}
		return attempts{op: op, locator: target, overlays: !cfg.force}.run(ctx, inTurn(drop.moveOnto))
	}
	// The gesture lasts until the drop, so it keeps the turn.
	err = attempts{op: op, locator: l, overlays: !cfg.force}.run(ctx, func(ctx context.Context, s *spot) error { return s.takeTurn(ctx, true, source.grab) })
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

// DragBy drags the element by a number of pixels to the right and down, or to the left and
// up with negative numbers, as on a slider, a map or a canvas. It takes hold in the middle,
// or at the point of From. It cannot tell what the page makes of it, so check that with
// Expect.
//
//	err := page.GetByRole("slider").DragBy(ctx, 120, 0)
func (l *Locator) DragBy(ctx context.Context, dx, dy float64, opts ...ActionOption) error {
	const op = "drag by"
	cfg, err := newActionConfig(op, opts)
	if err == nil && !(math.Hypot(dx, dy) > 0 && math.Hypot(dx, dy) < math.MaxInt32) {
		err = fmt.Errorf("%w: a drag by %g, %g goes nowhere", ErrInvalid, dx, dy)
	}
	if err != nil {
		return l.invalidOption(op, err)
	}
	by := point{dx, dy}
	g := &pointer{cfg: cfg, hover: true}
	g.cfg.position = cfg.from
	g.held = func(ctx context.Context, at point) error { return l.page.contains(ctx, at.plus(by)) }
	return l.gesture(ctx, op, cfg.force, func(ctx context.Context, s *spot) error {
		if cfg.trial {
			t, err := g.aim(ctx, s)
			if err != nil {
				return err
			}
			return g.held(ctx, t.at)
		}
		if err := g.grab(ctx, s); err != nil {
			return err
		}
		// The page has seen the press, so nothing here leads to another try of the whole.
		from, err := s.page.pointerAt(ctx)
		for err == nil {
			if err = g.startDrag(ctx, s.page, from, from.plus(by)); err == nil {
				err = g.dropAt(ctx, g.dragged, from, from.plus(by))
			}
			if !retriable(err) {
				break
			}
			// A navigation is under way. When it comes to nothing, the drag goes on.
			err = cmp.Or(s.page.settle(ctx), g.isHeld())
		}
		if err != nil {
			s.page.releaseInput() //nolint:contextcheck // the button must not stay down, also after the end of ctx
		}
		return err
	})
}

// contains fails for a point that is outside of the viewport: the mouse would leave the
// page there.
func (p *Page) contains(ctx context.Context, at point) error {
	width, height, err := p.viewport(ctx)
	if err != nil || at.X >= 0 && at.Y >= 0 && at.X < width && at.Y < height {
		return err
	}
	return &obstacle{kind: ErrInvalid, final: true, reason: fmt.Sprintf(
		"the drag would end at %.0f, %.0f, outside of the viewport of %.0f by %.0f: use a larger one, or drag less", at.X, at.Y, width, height)}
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
	if g.held != nil {
		if err := g.held(ctx, t.at); err != nil {
			return err
		}
	}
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
	// dragSteps is the number of moves to the target without the option Steps: native drops need one over it.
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
		if g.pressed, err = p.pointerAt(ctx); err != nil {
			return err
		}
		if err := g.startDrag(ctx, p, g.pressed, t.at); err != nil {
			return err
		}
		if t, err = g.aimWith(ctx, s, s.held(t.id, s.budget()), states, injected.GuardNone); err != nil {
			return err
		}
	}
	return g.dropAt(ctx, t, g.pressed, t.at)
}

// startDrag makes the first small move, which tells the page that this is no click.
func (g *pointer) startDrag(ctx context.Context, p *Page, from, to point) error {
	return p.moveMouse(ctx, nil, from.towards(to, g.startPart(from, to)))
}

func (g *pointer) startPart(from, to point) float64 {
	part := min(1, dragStart/max(1, math.Hypot(to.X-from.X, to.Y-from.Y)))
	if g.cfg.steps > 0 {
		return min(part, 1/float64(g.cfg.steps)) // or this move takes the place of a step
	}
	return part
}

// dropAt moves to a point, rests there and lets go. from is where the button went down, and t
// the element that gets the drop, or the dragged one when only the point counts.
func (g *pointer) dropAt(ctx context.Context, t *aimed, from, to point) error {
	p := t.spot.page
	p.tellAim(ctx, t, to)
	steps := dragSteps
	if g.cfg.steps > 0 {
		steps = g.cfg.steps
	}
	for i := 1; i <= steps; i++ {
		part := float64(i) / float64(steps)
		if i < steps && part <= g.startPart(from, to) {
			continue // the first small move was longer
		}
		if err := p.moveMouse(ctx, nil, from.towards(to, part)); err != nil {
			return err
		}
	}
	for range dragRests {
		if err := pause(ctx, dragRepeat); err != nil {
			return err
		}
		if err := p.moveMouse(ctx, nil, to); err != nil {
			return err
		}
	}
	err := t.spot.stays(ctx, t.adapter)
	if lost := g.isHeld(); lost != nil {
		return lost // so there is nothing to try again
	}
	if err != nil {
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

// towards returns the point after a part of the way.
func (p point) towards(to point, part float64) point {
	return point{p.X + (to.X-p.X)*part, p.Y + (to.Y-p.Y)*part}
}

func (p point) plus(by point) point { return point{p.X + by.X, p.Y + by.Y} }

func (p *Page) pointerAt(ctx context.Context) (point, error) {
	if err := p.input.turn.take(ctx); err != nil {
		return point{}, err
	}
	defer p.input.turn.give()
	return p.input.at, nil
}
