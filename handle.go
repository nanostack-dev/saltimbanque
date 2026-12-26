package saltimbanque

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync/atomic"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// JSHandle is a value that stays in the page, or in a worker, instead of coming back as
// JSON. Scripts of the same document take it as an argument, and so does DispatchEvent as a
// field of its event. The page keeps the value until Release, or until its document is gone.
//
//	data, err := page.EvaluateHandle(ctx, "() => new DataTransfer()")
//	if err != nil {
//		return err
//	}
//	defer data.Release()
//	return page.Locator("#target").DispatchEvent(ctx, "drop", map[string]any{"dataTransfer": data})
//
//saltimbanquetest:wrap
type JSHandle struct {
	home     home
	world    driver.World
	value    driver.Value
	released atomic.Bool
}

// home is a place where scripts of the program run: a frame or a worker.
type home interface {
	// do runs one call of the program with the default limit, and builds its error.
	do(ctx context.Context, op, target string, kind error, run func(context.Context) error) error

	// ended gives the end of a world the reason that a person knows.
	ended(err error) error
}

func (f *Frame) ended(err error) error { return userError(f.page.driverError(err)) }

// EvaluateHandle is Evaluate for a result that stays in the page.
//
//	menu, err := page.EvaluateHandle(ctx, "() => window.app.menu")
//	if err != nil {
//		return err
//	}
//	return menu.Evaluate(ctx, "(menu, name) => menu.open(name)", nil, "File")
func (p *Page) EvaluateHandle(ctx context.Context, js string, args ...any) (*JSHandle, error) {
	return p.mainFrame().EvaluateHandle(ctx, js, args...)
}

// EvaluateHandle is Evaluate for a result that stays in the page.
func (f *Frame) EvaluateHandle(ctx context.Context, js string, args ...any) (h *JSHandle, err error) {
	err = f.do(ctx, "evaluate", "", nil, func(ctx context.Context) error {
		x, err := f.context(ctx, mainWorld)
		if err == nil {
			h, err = evaluateHandle(ctx, f, x.js, js, args)
		}
		return err
	})
	return h, err
}

// evaluateUser runs a script of the caller in the page's own world.
func (f *Frame) evaluateUser(ctx context.Context, js string, out any, args []any) error {
	x, err := f.context(ctx, mainWorld)
	if err != nil {
		return err
	}
	return evaluate(ctx, f, x.js, js, out, args)
}

// EvaluateHandle is Evaluate for a result that stays in the page.
func (l *Locator) EvaluateHandle(ctx context.Context, js string, args ...any) (h *JSHandle, err error) {
	err = l.evaluate(ctx, js, true, args, func(home home, world driver.World, v driver.Value) error {
		h = &JSHandle{home: home, world: world, value: v}
		return nil
	})
	return h, err
}

// evaluate calls a function with the element.
func (l *Locator) evaluate(ctx context.Context, js string, keep bool, args []any, done func(home, driver.World, driver.Value) error) error {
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
		v, err := node.ctx.callFunction(ctx, node, fn, keep, args)
		if err != nil {
			return userError(err)
		}
		return done(node.frame(), node.ctx.js, v)
	})
}

// Evaluate runs a JavaScript function with the value as first argument, or an expression,
// and decodes its JSON result into out, which may be nil.
func (h *JSHandle) Evaluate(ctx context.Context, js string, out any, args ...any) error {
	return h.do(ctx, "evaluate", "", func(ctx context.Context) error {
		return evaluate(ctx, h.home, h.world, js, out, append([]any{h}, args...))
	})
}

// EvaluateHandle is Evaluate for a result that stays in the page.
func (h *JSHandle) EvaluateHandle(ctx context.Context, js string, args ...any) (found *JSHandle, err error) {
	err = h.do(ctx, "evaluate", "", func(ctx context.Context) error {
		found, err = evaluateHandle(ctx, h.home, h.world, js, append([]any{h}, args...))
		return err
	})
	return found, err
}

// JSON decodes the value into out as JSON.stringify writes it: a date is a text, and what
// JSON does not have, such as a function, is left out. undefined leaves out as it is.
func (h *JSHandle) JSON(ctx context.Context, out any) error {
	return h.do(ctx, "read the value", "", func(ctx context.Context) error {
		if h.value.Object == nil {
			return decodeResult(h.value, out)
		}
		v, err := h.world.Call(ctx, driver.Call{Source: "function() { return JSON.stringify(this) }", Function: true, This: h.value.Object})
		if err != nil {
			return h.home.ended(err)
		}
		var text *string
		if err := decodeResult(v, &text); err != nil || text == nil {
			return err
		}
		if out == nil {
			return nil
		}
		return json.Unmarshal([]byte(*text), out)
	})
}

// Property returns one property of the value, also one that it inherits. It holds undefined
// when there is none.
func (h *JSHandle) Property(ctx context.Context, name string) (found *JSHandle, err error) {
	err = h.do(ctx, "read the property", name, func(ctx context.Context) error {
		// In an object of its own, or a promise would be waited for.
		box, err := evaluateHandle(ctx, h.home, h.world, "(value, name) => ({ __proto__: null, value: value[name] })", []any{h, name})
		if err != nil {
			return err
		}
		defer box.Release()
		all, err := box.properties(ctx)
		found = all["value"]
		return err
	})
	return found, err
}

// Properties returns the properties that the value has itself, by name, without those that a
// getter computes. A list has its places: "0", "1" and so on. Release each one.
func (h *JSHandle) Properties(ctx context.Context) (all map[string]*JSHandle, err error) {
	err = h.do(ctx, "read the properties", "", func(ctx context.Context) error {
		all, err = h.properties(ctx)
		return err
	})
	return all, err
}

func (h *JSHandle) properties(ctx context.Context) (map[string]*JSHandle, error) {
	all := map[string]*JSHandle{}
	if h.value.Object == nil {
		return all, nil
	}
	list, err := h.world.Properties(ctx, *h.value.Object)
	if err != nil {
		return nil, h.home.ended(err)
	}
	for _, p := range list {
		all[p.Name] = &JSHandle{home: h.home, world: h.world, value: p.Value}
	}
	return all, nil
}

// Release lets the page forget the value. The handle cannot be used any more.
func (h *JSHandle) Release() {
	if h != nil && !h.released.Swap(true) && h.value.Object != nil {
		h.world.Release(*h.value.Object)
	}
}

var errReleased = fmt.Errorf("%w: the JSHandle was released. Those of a ConsoleMessage are when the functions of OnConsole have returned and none has called Args", ErrInvalid)

// MarshalJSON fails: a handle inside another value would reach the page as an empty object.
//
//saltimbanquetest:plain
func (h *JSHandle) MarshalJSON() ([]byte, error) {
	return nil, errors.New("a JSHandle has to be an argument of its own, as in Evaluate(ctx, \"(a, b) => ...\", &out, a, b)")
}

func (h *JSHandle) do(ctx context.Context, op, target string, run func(context.Context) error) error {
	return h.home.do(ctx, op, target, nil, func(ctx context.Context) error {
		if h.released.Load() {
			return errReleased
		}
		return run(ctx)
	})
}

// in returns the value for a script of a world.
func (h *JSHandle) in(world driver.World) (driver.Value, error) {
	switch {
	case h == nil:
		return driver.Value{JSON: json.RawMessage("null")}, nil
	case h.released.Load():
		return driver.Value{}, errReleased
	case h.value.Object != nil && h.world != world:
		return driver.Value{}, fmt.Errorf("%w: a JSHandle can be used only in the document or the worker where it was made: this one is from another frame, or the page has navigated since", ErrInvalid)
	}
	return h.value, nil
}

// asHandle finds a JSHandle, or one of package saltimbanquetest.
func asHandle(arg any) (*JSHandle, bool) {
	switch v := arg.(type) {
	case *JSHandle:
		return v, true
	case interface{ Unwrap() *JSHandle }:
		return v.Unwrap(), true
	}
	return nil, false
}

var functionSource = regexp.MustCompile(`^(?:async)?\s*function[\s*(]`)

// evaluate runs an expression or a function of the caller, and decodes its result.
func evaluate(ctx context.Context, at home, world driver.World, js string, out any, args []any) error {
	v, err := run(ctx, at, world, js, false, args)
	if err != nil {
		return err
	}
	return decodeResult(v, out)
}

func evaluateHandle(ctx context.Context, at home, world driver.World, js string, args []any) (*JSHandle, error) {
	v, err := run(ctx, at, world, js, true, args)
	if err != nil {
		return nil, err
	}
	return &JSHandle{home: at, world: world, value: v}, nil
}

// run runs an expression or a function of the caller. It never runs twice, because it can
// have side effects.
func run(ctx context.Context, at home, world driver.World, js string, keep bool, args []any) (driver.Value, error) {
	list, err := callArguments(world, args)
	if err != nil {
		return driver.Value{}, err
	}
	js = strings.TrimSpace(js)
	if functionSource.MatchString(js) {
		js = "(" + js + ")" // or it would be a declaration without a value
	}
	v, err := world.Call(ctx, driver.Call{Source: js, Keep: true})
	if err != nil || v.Object == nil {
		return v, at.ended(err)
	}
	defer world.Release(*v.Object)
	// A function is called; anything else is only converted.
	const call = "function(...args) { return typeof this === 'function' ? this(...args) : this }"
	v, err = world.Call(ctx, driver.Call{Source: call, Function: true, This: v.Object, Args: list, Keep: keep})
	return v, at.ended(err)
}
