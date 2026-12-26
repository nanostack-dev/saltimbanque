package saltimbanque

import (
	"context"
	"errors"

	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

// AllTextContents returns the text of every element that matches now, hidden or not.
func (l *Locator) AllTextContents(ctx context.Context) ([]string, error) {
	return readNow(ctx, l, "read texts", injected.ReadTextContents, []string{})
}

// The locator searches in our own world, and the script runs in that of the page. No value
// goes from one to the other, but an event does, and it brings its element along.
const (
	gatherJS = `function(type) {
		const found = [];
		const take = event => {
			event.stopImmediatePropagation();
			found.push(event.composedPath()[0]);
		};
		EventTarget.prototype.addEventListener.call(window, type, take, true);
		return { found, end: () => EventTarget.prototype.removeEventListener.call(window, type, take, true) };
	}`
	presentJS = `function(type, selector) {
		for (const element of this.elements(selector))
			EventTarget.prototype.dispatchEvent.call(element, new Event(type, { composed: true }));
	}`
)

// EvaluateAll calls a JavaScript function with the array of all elements that match now,
// in the page's own world, and decodes its JSON result into out, which may be nil. It does
// not wait for an element: the array can be empty.
//
//	var total float64
//	err := page.Locator(".price").EvaluateAll(ctx, "all => all.reduce((sum, e) => sum + Number(e.textContent), 0)", &total)
func (l *Locator) EvaluateAll(ctx context.Context, js string, out any, args ...any) error {
	const op = "evaluate all"
	// The new line ends a comment at the end of js. It is never repeated, because it can have
	// side effects.
	fn := "function(...args) { this.end(); const f = (" + js + "\n); return typeof f === 'function' ? f(this.found, ...args) : f }"
	return l.perform(ctx, op, func(ctx context.Context) error {
		ctx, cancel := l.page.actionContext(ctx)
		defer cancel()
		err := attempts{op: op, locator: l, instant: true}.run(ctx, func(ctx context.Context, s *spot) error {
			a, err := s.frame.adapter(ctx) // first: it fails when the next world is of another document
			if err != nil {
				return err
			}
			event := "saltimbanque-" + randomID()
			all, _, err := s.frame.evalHandle(ctx, mainWorld, gatherJS, event)
			if err != nil {
				return err
			}
			defer all.release()
			err = a.call(ctx, presentJS, nil, event, s.selector)
			if thrown, ok := errors.AsType[*scriptError](err); ok {
				return &obstacle{kind: ErrInvalid, final: true, reason: thrown.Message}
			}
			if err != nil {
				return err
			}
			return userError(all.call(ctx, fn, out, args...))
		})
		if !noFrame(err) {
			return err
		}
		none, _, err := l.page.mainFrame().evalHandle(ctx, mainWorld, gatherJS, "saltimbanque-none")
		if err != nil {
			return err
		}
		defer none.release()
		return userError(none.call(ctx, fn, out, args...))
	})
}
