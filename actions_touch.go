package saltimbanque

import (
	"context"
	"fmt"
)

// Tap touches the element with one finger, for pages that listen to touch events. The page
// gets the touch first and then the mouse events and the click that a phone makes of it,
// unless it cancels the touch. Click works on such pages too.
//
// The context needs a touch screen: use Device with a phone, or Touch. Tap waits and proves
// as Click does. It takes the options Modifiers, At, Force, Trial, NoWait and NoScroll.
//
//	err := page.GetByRole("button", saltimbanque.Name("Menu")).Tap(ctx)
func (l *Locator) Tap(ctx context.Context, opts ...ActionOption) error {
	const op = "tap"
	cfg, err := newActionConfig(op, opts)
	if err == nil {
		err = l.page.needsTouch()
	}
	if err != nil {
		return l.invalidOption(op, err)
	}
	g := &pointer{cfg: cfg, finger: true}
	return l.gesture(ctx, op, cfg.force, func(ctx context.Context, s *spot) error {
		_, err := g.click(ctx, s)
		return err
	})
}

func (p *Page) needsTouch() error {
	if p.config().page.Touch {
		return nil
	}
	return fmt.Errorf("%w: the page has no touch screen: open its context with Touch, or with the Device of a phone", ErrInvalid)
}

// Touchscreen touches points of the viewport, whatever is there.
//
//saltimbanquetest:wrap
type Touchscreen struct{ page *Page }

// Tap touches a point with one finger. The context needs a touch screen, see Locator.Tap.
//
// It does not look at what the page gets. When the document of an iframe has left under a finger,
// the browser sends the taps that follow without pointer events. Locator.Tap sees that and ends it.
//
//	err := page.Touchscreen().Tap(ctx, 40, 60)
func (t *Touchscreen) Tap(ctx context.Context, x, y float64) error {
	return t.page.inputAction(ctx, "touchscreen tap", "", func(ctx context.Context) error {
		if err := t.page.needsTouch(); err != nil {
			return err
		}
		at := point{x, y}
		t.page.tellInput(ctx, &at)
		return t.page.tapAt(ctx, nil, at)
	})
}
