package saltimbanque

import (
	"context"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

const waitForFunction = "wait for a function"

// WaitForFunction runs js again and again until it returns a truthy value, and decodes that
// into out, which may be nil. js is an expression, or a function that gets args and may be
// async. The page looks with each picture that it draws, and at least every 100
// milliseconds. The wait goes on when the page navigates.
//
//	var orders int
//	err := page.WaitForFunction(ctx, "min => window.orders >= min && window.orders", &orders, 3)
//
// Where the page shows what you wait for, an expectation such as ToHaveText says more when it
// fails.
func (p *Page) WaitForFunction(ctx context.Context, js string, out any, args ...any) error {
	return p.mainFrame().WaitForFunction(ctx, js, out, args...)
}

// WaitForFunction is that of Page for the documents of the frame.
func (f *Frame) WaitForFunction(ctx context.Context, js string, out any, args ...any) error {
	return f.do(ctx, waitForFunction, "", nil, func(ctx context.Context) error {
		for {
			found := false
			x, err := f.context(ctx, mainWorld)
			if err == nil {
				found, err = x.look(ctx, js, x.lookFor(-1), nil, out, args)
			}
			switch {
			case err == nil && found:
				return nil
			case err == nil:
				// Without the scripts of the page, one look at a time.
			case ctx.Err() != nil:
				return f.page.fail(waitForFunction, "", ErrExpectation, nothingFound, endOf(ctx))
			case !retriable(err) || f.parent != nil && f.Detached():
				return err
			}
			if err := pause(ctx, retryPause); err != nil {
				return f.page.fail(waitForFunction, "", ErrExpectation, nothingFound, err)
			}
		}
	})
}

// WaitForFunction calls js with the element, and with args, until it returns a truthy value,
// and decodes that into out, which may be nil. It looks up the element again all the time, so
// the page may put another one in its place.
//
//	err := page.GetByRole("slider").WaitForFunction(ctx, "(slider, min) => slider.valueAsNumber > min", nil, 50)
func (l *Locator) WaitForFunction(ctx context.Context, js string, out any, args ...any) error {
	return l.act(ctx, waitForFunction, func(ctx context.Context, s *spot) error {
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
		// Then the locator looks up the element again.
		slice := node.ctx.lookFor(min(s.budget().Milliseconds(), 100))
		found, err := node.ctx.look(ctx, js, slice, node, out, append([]any{node}, args...))
		if err == nil && !found || ctx.Err() != nil {
			err = &obstacle{kind: ErrExpectation, reason: nothingFound}
		}
		return err
	})
}

const nothingFound = "the script has not returned a truthy value"

// lookFor returns ms, or 0 in a page whose scripts are off: no timer runs there.
func (x *execContext) lookFor(ms int64) int64 {
	if x.frame.page.config().page.NoJavaScript {
		return 0
	}
	return ms
}

// look runs a script until it finds something, for this many milliseconds: once for 0, and
// without a limit for -1. An element that leaves the page is the end too.
func (x *execContext) look(ctx context.Context, js string, ms int64, element *handle, out any, args []any) (found bool, err error) {
	v, err := x.callFunction(ctx, nil, injected.Wait(js), true, args)
	if err != nil {
		return false, err
	}
	looker := x.wrap(v)
	defer looker.release()
	limit := &ms
	if ms < 0 {
		limit = nil
	}
	v, err = x.callFunction(ctx, looker, injected.Look, false, []any{limit, element, out != nil})
	if ctx.Err() != nil {
		x.js.Post(driver.Call{Source: injected.StopLooking, Function: true, This: &looker.object})
	}
	if err != nil || v.JSON == nil && v.Number == "" || string(v.JSON) == "false" {
		return false, err
	}
	if out == nil {
		return true, nil
	}
	return true, decodeResult(v, out)
}

// RequestGC asks the browser to collect the garbage of the page and its iframes, so that a
// WeakRef tells whether the page still holds on to an object.
func (p *Page) RequestGC(ctx context.Context) error {
	return p.do(ctx, "collect garbage", "", func(ctx context.Context) error {
		return p.driverError(p.driver.CollectGarbage(ctx))
	})
}
