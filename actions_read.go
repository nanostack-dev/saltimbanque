package saltimbanque

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

// read reads one value of the element. ok is false when the value is null.
func read[T any](ctx context.Context, s *spot, what, name string) (value T, ok bool, err error) {
	var r injected.ReadResult
	if err := s.frame.ask(ctx, injected.Read, injected.ReadArgs{Query: s.query(), What: what, Name: name}, &r); err != nil {
		return value, false, err
	}
	if err := s.verdict(r.Result); err != nil {
		return value, false, err
	}
	if len(r.Value) == 0 || string(r.Value) == "null" {
		return value, false, nil
	}
	return value, true, json.Unmarshal(r.Value, &value)
}

func (s *spot) flag(ctx context.Context, state string) (bool, error) {
	v, _, err := read[bool](ctx, s, state, "")
	return v, err
}

// readOne waits for the element and reads one value of it.
func readOne[T any](ctx context.Context, l *Locator, op, what string) (value T, err error) {
	err = l.act(ctx, op, func(ctx context.Context, s *spot) error {
		value, _, err = read[T](ctx, s, what, "")
		return err
	})
	return value, err
}

// readNow reads what is there at this moment. none is the answer when an iframe on
// the way is missing.
func readNow[T any](ctx context.Context, l *Locator, op, what string, none T) (value T, err error) {
	err = l.perform(ctx, op, func(ctx context.Context) error {
		ctx, cancel := l.page.actionContext(ctx)
		defer cancel()
		err := attempts{op: op, locator: l, instant: true}.run(ctx, func(ctx context.Context, s *spot) (err error) {
			value, _, err = read[T](ctx, s, what, "")
			return err
		})
		if noFrame(err) {
			value = none
			return nil
		}
		return err
	})
	return value, err
}

// Reads wait for one element, except Count, All, AllInnerTexts, IsVisible and
// IsHidden, which answer at once.

// TextContent returns the text of the element and of everything in it, hidden or not.
func (l *Locator) TextContent(ctx context.Context) (string, error) {
	return readOne[string](ctx, l, "read text", injected.ReadTextContent)
}

// InnerText returns the text as the page shows it.
func (l *Locator) InnerText(ctx context.Context) (string, error) {
	return readOne[string](ctx, l, "read text", injected.ReadInnerText)
}

// InnerHTML returns the HTML inside the element.
func (l *Locator) InnerHTML(ctx context.Context) (string, error) {
	return readOne[string](ctx, l, "read HTML", injected.ReadInnerHTML)
}

// InputValue returns the value of an input, textarea or select, or of the control
// that a label is for.
func (l *Locator) InputValue(ctx context.Context) (string, error) {
	return readOne[string](ctx, l, "read value", injected.ReadInputValue)
}

// GetAttribute returns the value and whether the attribute exists.
func (l *Locator) GetAttribute(ctx context.Context, name string) (value string, ok bool, err error) {
	err = l.act(ctx, "read attribute "+name, func(ctx context.Context, s *spot) error {
		value, ok, err = read[string](ctx, s, injected.ReadAttribute, name)
		return err
	})
	return value, ok, err
}

// Count returns the number of elements that match now.
func (l *Locator) Count(ctx context.Context) (int, error) {
	return readNow(ctx, l, "count", injected.ReadCount, 0)
}

// AllInnerTexts returns the text of every element that matches now.
func (l *Locator) AllInnerTexts(ctx context.Context) ([]string, error) {
	return readNow(ctx, l, "read texts", injected.ReadInnerTexts, []string{})
}

// All returns one locator per element that matches now.
func (l *Locator) All(ctx context.Context) ([]*Locator, error) {
	n, err := l.Count(ctx)
	if err != nil {
		return nil, err
	}
	all := make([]*Locator, n)
	for i := range all {
		all[i] = l.Nth(i)
	}
	return all, nil
}

// IsVisible reports whether the element is there and visible now.
func (l *Locator) IsVisible(ctx context.Context) (bool, error) {
	return readNow(ctx, l, "read visibility", injected.ReadVisible, false)
}

// IsHidden is the opposite of IsVisible.
func (l *Locator) IsHidden(ctx context.Context) (bool, error) {
	return readNow(ctx, l, "read visibility", injected.ReadHidden, true)
}

// IsEnabled reports whether the control can be used.
func (l *Locator) IsEnabled(ctx context.Context) (bool, error) {
	return readOne[bool](ctx, l, "read state", injected.ReadEnabled)
}

// IsDisabled is the opposite of IsEnabled.
func (l *Locator) IsDisabled(ctx context.Context) (bool, error) {
	return readOne[bool](ctx, l, "read state", injected.ReadDisabled)
}

// IsEditable reports whether the field is enabled and not read only.
func (l *Locator) IsEditable(ctx context.Context) (bool, error) {
	return readOne[bool](ctx, l, "read state", injected.ReadEditable)
}

// IsChecked reports whether a checkbox, radio button or switch is on.
func (l *Locator) IsChecked(ctx context.Context) (bool, error) {
	return readOne[bool](ctx, l, "read state", injected.ReadChecked)
}

// BoundingBox returns the box, or nil when the element is not rendered.
func (l *Locator) BoundingBox(ctx context.Context) (*Rect, error) {
	var box *Rect
	err := l.act(ctx, "read box", func(ctx context.Context, s *spot) error {
		el, err := s.reach(ctx)
		if err != nil {
			return err
		}
		defer el.release()
		b, err := el.box(ctx)
		if errors.Is(err, errNoLayout) {
			return nil
		}
		if err != nil {
			return err
		}
		r := b.bounds()
		box = &r
		return nil
	})
	return box, err
}

// AriaSnapshot returns the accessibility tree as YAML.
func (l *Locator) AriaSnapshot(ctx context.Context) (string, error) {
	return readOne[string](ctx, l, "read accessibility tree", injected.ReadAriaSnapshot)
}

// Evaluate calls a JavaScript function with the element as first argument, in the
// page's own world, and decodes its JSON result into out, which may be nil.
func (l *Locator) Evaluate(ctx context.Context, js string, out any, args ...any) error {
	return l.act(ctx, "evaluate", func(ctx context.Context, s *spot) error {
		el, err := s.reach(ctx)
		if err != nil {
			return err
		}
		defer el.release()
		node, err := el.adopt(ctx, mainWorld)
		if err != nil {
			return err
		}
		defer node.release()
		// The new line ends a comment at the end of js.
		fn := "function(...args) { const f = (" + js + "\n); return typeof f === 'function' ? f(this, ...args) : f }"
		// It is never repeated, because it can have side effects.
		return userError(node.call(ctx, fn, out, args...))
	})
}

// State is a condition of an element.
type State string

const (
	StateVisible  State = "visible"  // it has a box and is not hidden
	StateHidden   State = "hidden"   // it is not visible, or missing
	StateAttached State = "attached" // it is in the page, visible or not
	StateDetached State = "detached" // it is not in the page
)

// WaitFor waits until the element is in the state.
func (l *Locator) WaitFor(ctx context.Context, state State) error {
	op := "wait for " + string(state)
	switch state {
	case StateVisible:
		return l.waitFor(ctx, op, injected.StateVisible)
	case StateAttached:
		return l.waitFor(ctx, op)
	case StateHidden, StateDetached:
		return l.waitUntilGone(ctx, op, "to.be."+string(state))
	}
	return l.page.fail("wait", l.String(), ErrInvalid, fmt.Sprintf("unknown state %q: use visible, hidden, attached or detached", state), nil)
}

func (l *Locator) waitFor(ctx context.Context, op string, states ...string) error {
	return l.act(ctx, op, func(ctx context.Context, s *spot) error {
		_, err := s.wait(ctx, states...)
		return err
	})
}

func (l *Locator) waitUntilGone(ctx context.Context, op, expression string) error {
	c := &check{op: op, locator: l, args: injected.ExpectArgs{Expression: expression}, kind: ErrNotReady}
	return l.perform(ctx, op, func(ctx context.Context) error {
		ctx, cancel := l.page.actionContext(ctx)
		defer cancel()
		return c.run(ctx)
	})
}

// ScrollIntoViewIfNeeded scrolls until the element is visible on the screen.
func (l *Locator) ScrollIntoViewIfNeeded(ctx context.Context) error {
	return l.act(ctx, "scroll", func(ctx context.Context, s *spot) error {
		el, err := s.reach(ctx, hoverStates...)
		if err != nil {
			return err
		}
		defer el.release()
		if err := el.scrollIntoView(ctx); !errors.Is(err, errNoLayout) {
			return err
		}
		return &obstacle{kind: ErrNotReady, reason: errNoLayout.Error()}
	})
}

// Screenshot captures the element, after it was scrolled into view.
func (l *Locator) Screenshot(ctx context.Context, opts ...ScreenshotOption) ([]byte, error) {
	const op = "screenshot"
	if newScreenshotConfig(opts).fullPage {
		return nil, l.invalidOption(op, fmt.Errorf("%w: FullPage does not work with an element, use the Screenshot method of the page", ErrInvalid))
	}
	var image []byte
	err := l.act(ctx, op, func(ctx context.Context, s *spot) error {
		el, err := s.reach(ctx, hoverStates...)
		if err != nil {
			return err
		}
		defer el.release()
		image, err = el.screenshot(ctx, opts...)
		if errors.Is(err, errNoLayout) {
			return &obstacle{kind: ErrNotReady, reason: errNoLayout.Error()}
		}
		return err
	})
	return image, err
}
