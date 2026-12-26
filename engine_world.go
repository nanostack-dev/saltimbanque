package saltimbanque

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// execContext is one JavaScript world of one document.
type execContext struct {
	frame *Frame
	js    driver.World

	// Guarded by browserState.mu.
	objects map[string]*lazyObject
	secret  bool // a field in it holds a secret
}

type lazyObject struct {
	done   chan struct{}
	handle *handle
	err    error
}

// decodeResult decodes a plain result into out, which may be nil. undefined leaves it as
// it is. Only a float64 or an any can hold NaN and the infinities.
func decodeResult(v driver.Value, out any) error {
	if v.Number != "" && v.JSON == nil {
		n, err := strconv.ParseFloat(v.Number, 64)
		if err != nil {
			return err
		}
		switch dst := out.(type) {
		case nil:
		case *float64:
			*dst = n
		case *any:
			*dst = n
		default:
			return errors.New("the script returned " + v.Number)
		}
		return nil
	}
	if out == nil || v.JSON == nil {
		return nil
	}
	return json.Unmarshal(v.JSON, out)
}

// driverError gives the end of something the reason that the page knows. A document or
// a frame that is gone can come back in another process; the end of the page is final.
func (p *Page) driverError(err error) error {
	if sent, ok := errors.AsType[*sentError](err); ok {
		return &sentError{Err: p.driverError(sent.Err)}
	}
	switch {
	case errors.Is(err, driver.ErrClosed):
		<-p.browser.lost // about to close: then the page knows why
		return p.goneOr(errBrowserGone)
	case errors.Is(err, driver.ErrCrashed):
		return p.goneOr(ErrCrashed)
	case errors.Is(err, driver.ErrWorldEnded), errors.Is(err, driver.ErrFrameGone):
		return p.goneOr(err)
	}
	return err
}

func (p *Page) goneOr(err error) error {
	p.browser.mu.Lock()
	defer p.browser.mu.Unlock()
	if p.gone != nil {
		return p.gone
	}
	return err
}

// callArguments prepares the arguments of a script that runs in world.
func callArguments(world driver.World, args []any) ([]driver.Value, error) {
	list := make([]driver.Value, len(args))
	for i, a := range args {
		if h, ok := asHandle(a); ok {
			var err error
			if list[i], err = h.in(world); err != nil {
				return nil, err
			}
			continue
		}
		switch v := a.(type) {
		case *handle:
			if v != nil {
				list[i].Object = &v.object
				continue
			}
		case float64:
			if math.IsNaN(v) || math.IsInf(v, 0) {
				list[i].Number = jsNumber(v)
				continue
			}
		}
		raw, err := json.Marshal(a)
		if err != nil {
			return nil, fmt.Errorf("%w: script argument: %w", ErrInvalid, err)
		}
		list[i].JSON = raw
	}
	return list, nil
}

func jsNumber(v float64) string {
	switch {
	case math.IsNaN(v):
		return "NaN"
	case v > 0:
		return "Infinity"
	default:
		return "-Infinity"
	}
}

func (x *execContext) call(ctx context.Context, c driver.Call) (driver.Value, error) {
	v, err := x.js.Call(ctx, c)
	return v, x.frame.page.driverError(err)
}

// callFunction calls fn with "this" bound to an object, or to the global object when it
// is nil. With keep, an object stays in the page; otherwise the result is JSON.
func (x *execContext) callFunction(ctx context.Context, this *handle, fn string, keep bool, args []any) (driver.Value, error) {
	list, err := callArguments(x.js, args)
	if err != nil {
		return driver.Value{}, err
	}
	c := driver.Call{Source: fn, Function: true, Args: list, Keep: keep}
	if this != nil {
		c.This = &this.object
	}
	return x.call(ctx, c)
}

func (x *execContext) evaluate(ctx context.Context, expression string, keep bool) (driver.Value, error) {
	return x.call(ctx, driver.Call{Source: expression, Keep: keep})
}

// context returns the live world of the frame, waiting for one while the frame navigates.
func (f *Frame) context(ctx context.Context, w world) (*execContext, error) {
	var x *execContext
	err := f.await(ctx, func() bool {
		x = f.worlds[w]
		return x != nil
	})
	return x, err
}

// wrap returns a result that stays in the page, nil for a plain value.
func (x *execContext) wrap(v driver.Value) *handle {
	if v.Object == nil {
		return nil
	}
	return &handle{ctx: x, object: *v.Object}
}

// lazy builds an object once per world. A builder whose own ctx ends does not
// spoil it for the others.
func (x *execContext) lazy(ctx context.Context, name, source string) (*handle, error) {
	mu := &x.frame.page.browser.mu
	for {
		mu.Lock()
		o := x.objects[name]
		if o == nil {
			o = &lazyObject{done: make(chan struct{})}
			x.objects[name] = o
			mu.Unlock()
			o.handle, o.err = x.build(ctx, source)
			if o.err != nil {
				mu.Lock()
				delete(x.objects, name)
				mu.Unlock()
			}
			close(o.done)
			return o.handle, o.err
		}
		mu.Unlock()
		select {
		case <-o.done:
			if o.err == nil {
				return o.handle, nil
			}
			if !errors.Is(o.err, context.Canceled) && !errors.Is(o.err, context.DeadlineExceeded) {
				return nil, o.err
			}
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (x *execContext) build(ctx context.Context, source string) (*handle, error) {
	v, err := x.evaluate(ctx, source, true)
	if err != nil {
		return nil, err
	}
	if v.Object == nil {
		return nil, &scriptError{Message: "the helper script returned no object"}
	}
	return x.wrap(v), nil
}
