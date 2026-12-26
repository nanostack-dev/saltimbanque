package saltimbanque

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

// ToHaveJSProperty compares a property of the element in the world of the page with a Go
// value, as encoding/json writes it. A dot goes into an object, as in "dataset.state". A
// time.Time is equal to a Date, and nil to null, but not to a property that is missing.
//
//	err := saltimbanque.Expect(page.Locator("video")).ToHaveJSProperty(ctx, "paused", false)
func (e *Expectation) ToHaveJSProperty(ctx context.Context, name string, want any) error {
	c := e.check("have property " + name)
	data, err := json.Marshal(want)
	_, isRegex := want.(Regex)
	switch {
	case isRegex:
		err = fmt.Errorf("%w: a property is compared with a value, not with a Regex", ErrInvalid)
	case slices.Contains(strings.Split(name, "."), ""):
		err = fmt.Errorf("%w: %q is not the name of a property", ErrInvalid, name)
	case err != nil:
		err = fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if err != nil {
		return c.locator.invalidOption(c.op, err)
	}
	// What a person has typed is not shown, as in ToHaveValue.
	c.want, c.private = shorten(string(data)), name == "value"
	c.look = func(ctx context.Context, s *spot, args injected.ExpectArgs) (r injected.ExpectResult, err error) {
		el, err := s.reach(ctx)
		if err != nil {
			return r, err
		}
		defer el.release()
		node, err := el.adopt(ctx, mainWorld)
		if err != nil {
			return r, err
		}
		defer node.release()
		err = node.call(ctx, injected.PropertyFunction(), &r, name, json.RawMessage(data))
		if r.Status == injected.Unmet && r.Holds != args.IsNot {
			r.Status = injected.OK
		}
		return r, err
	}
	return c.expect(ctx)
}
