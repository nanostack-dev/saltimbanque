package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Keyboard sends trusted key events to the element that has the focus. It waits for a
// navigation that they start, as a click does.
//
// It does not know which field gets them. Before you type a secret, give it to
// [BrowserContext.AddSecrets], or use Locator.Fill with Secret.
//
//saltimbanquetest:wrap
type Keyboard struct{ page *Page }

// Press presses a key or a chord, such as "Enter" or "Control+A". It takes the option Delay.
func (k *Keyboard) Press(ctx context.Context, key string, opts ...ActionOption) error {
	return k.send(ctx, "press", "keyboard press", key, opts, func(ctx context.Context, cfg actionConfig) error {
		return k.page.pressKeys(ctx, key, cfg.delay)
	})
}

// Type sends each character as key events. It takes the option Delay.
func (k *Keyboard) Type(ctx context.Context, text string, opts ...ActionOption) error {
	return k.send(ctx, "type", "keyboard type", "", opts, func(ctx context.Context, cfg actionConfig) error {
		return k.page.typeText(ctx, text, cfg.delay)
	})
}

// Down presses a key and holds it until Up. Down again on a key that is held is a repeat,
// as from a finger that stays on it. Modifiers change the clicks and keys that follow.
//
//	err := page.Keyboard().Down(ctx, "Shift")
func (k *Keyboard) Down(ctx context.Context, key string) error {
	return k.send(ctx, "key down", "keyboard", key, nil, func(ctx context.Context, _ actionConfig) error { return k.page.keyDown(ctx, key) })
}

// Up releases a key.
func (k *Keyboard) Up(ctx context.Context, key string) error {
	return k.send(ctx, "key up", "keyboard", key, nil, func(ctx context.Context, _ actionConfig) error { return k.page.keyUp(ctx, key) })
}

// InsertText puts text into the focused field in one input event, as a paste does, without
// key events.
func (k *Keyboard) InsertText(ctx context.Context, text string) error {
	return k.send(ctx, "insert text", "keyboard", "", nil, func(ctx context.Context, _ actionConfig) error { return k.page.insertText(ctx, text) })
}

// send is withOptions with a wait for the navigation that the keys start.
func (k *Keyboard) send(ctx context.Context, op, row, target string, opts []ActionOption, keys func(context.Context, actionConfig) error) error {
	p := k.page
	return p.withOptions(ctx, op, row, target, opts, func(ctx context.Context, cfg actionConfig) error {
		p.tellInput(ctx, nil)
		b := p.beginBarrier()
		defer b.end()
		if err := keys(ctx, cfg); err != nil {
			return err
		}
		err := b.wait(ctx)
		switch {
		case errors.Is(err, errPageClosed): // the keys have closed it
			return nil
		case b.navigated() && errors.Is(err, context.DeadlineExceeded):
			return p.fail(op, target, ErrNavigation, reasonOf(err), err)
		}
		if o, ok := errors.AsType[*obstacle](err); ok {
			return p.fail(op, target, o.kind, o.reason, err)
		}
		return ignoreLost(err)
	})
}

// Mouse sends trusted mouse events to a point of the viewport, whatever is there.
//
//saltimbanquetest:wrap
type Mouse struct{ page *Page }

// Move moves the pointer. With the button down it drags. Steps(n) sends n moves on the way.
func (m *Mouse) Move(ctx context.Context, x, y float64, opts ...ActionOption) error {
	const op = "mouse move"
	return m.page.withOptions(ctx, op, op, "", opts, func(ctx context.Context, cfg actionConfig) error {
		to := point{x, y}
		m.page.tellInput(ctx, &to)
		if err := m.page.travel(ctx, to, cfg.steps); err != nil {
			return err
		}
		return m.page.moveMouse(ctx, nil, to)
	})
}

// Down presses a button, the left one without the option Button. It also takes ClickCount.
func (m *Mouse) Down(ctx context.Context, opts ...ActionOption) error {
	const op = "mouse down"
	return m.page.withOptions(ctx, op, op, "", opts, func(ctx context.Context, cfg actionConfig) error {
		m.tellHere(ctx)
		return m.page.pressMouse(ctx, cfg.button, max(cfg.count, 1))
	})
}

// Up releases a button. It takes the same options as Down.
func (m *Mouse) Up(ctx context.Context, opts ...ActionOption) error {
	const op = "mouse up"
	return m.page.withOptions(ctx, op, op, "", opts, func(ctx context.Context, cfg actionConfig) error {
		m.tellHere(ctx)
		return m.page.releaseMouse(ctx, cfg.button, max(cfg.count, 1))
	})
}

// Click moves to a point and clicks there. It takes Button, ClickCount and Delay.
func (m *Mouse) Click(ctx context.Context, x, y float64, opts ...ActionOption) error {
	return m.click(ctx, "mouse click", x, y, 0, opts)
}

// DblClick clicks twice at a point, which makes the page see a double click. It takes
// Button and Delay.
func (m *Mouse) DblClick(ctx context.Context, x, y float64, opts ...ActionOption) error {
	return m.click(ctx, "mouse double click", x, y, 2, opts)
}

func (m *Mouse) click(ctx context.Context, op string, x, y float64, count int, opts []ActionOption) error {
	return m.page.withOptions(ctx, op, op, "", opts, func(ctx context.Context, cfg actionConfig) error {
		at := point{x, y}
		m.page.tellInput(ctx, &at)
		return m.page.clickAt(ctx, nil, at, cfg.button, max(count, cfg.count), cfg.delay)
	})
}

// Wheel scrolls by a number of pixels at the position of the pointer.
func (m *Mouse) Wheel(ctx context.Context, dx, dy float64) error {
	return m.page.inputAction(ctx, "mouse wheel", "", func(ctx context.Context) error {
		m.tellHere(ctx)
		return m.page.wheel(ctx, dx, dy)
	})
}

// tellHere is tellInput for the place where the mouse is.
func (m *Mouse) tellHere(ctx context.Context) {
	if actionOf(ctx) == nil {
		return
	}
	if at, err := m.page.pointerAt(ctx); err == nil {
		m.page.tellInput(ctx, &at)
	}
}

// withOptions is inputAction with options. row is the one of optionsOf.
func (p *Page) withOptions(ctx context.Context, op, row, target string, opts []ActionOption, run func(context.Context, actionConfig) error) error {
	return p.inputAction(ctx, op, target, func(ctx context.Context) error {
		cfg, err := newActionConfig(row, opts)
		if err != nil {
			return err
		}
		return run(ctx, cfg)
	})
}

// travel makes all moves on the way to a point but the last one.
func (p *Page) travel(ctx context.Context, to point, steps int) error {
	if steps < 2 {
		return nil
	}
	from, err := p.pointerAt(ctx)
	for i := 1; i < steps && err == nil; i++ {
		err = p.moveMouse(ctx, nil, from.towards(to, float64(i)/float64(steps)))
	}
	return err
}

// linger waits for the time that Delay asks for: no event stands for it.
func linger(ctx context.Context, d time.Duration) error {
	if d == 0 {
		return nil
	}
	if err := pause(ctx, d); err != nil {
		return fmt.Errorf("%w: %w", errDelay, err)
	}
	return nil
}

var errDelay = errors.New("the time was over while Delay held the button or the key down")
