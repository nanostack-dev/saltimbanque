package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

const retryPause = 20 * time.Millisecond

func pause(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// refusal returns the error of the Dialer option when it refused the document.
func (f *Frame) refusal(target string, res *Response) error {
	p := f.page
	if p.browser.policy == nil {
		return nil
	}
	addresses := []string{}
	if res != nil {
		addresses = append(addresses, res.URL())
	} else {
		address, err := p.pageAddress(target)
		if err != nil {
			return nil //nolint:nilerr // reported by the caller
		}
		addresses = append(addresses, address)
	}
	p.browser.mu.Lock()
	for _, d := range []*document{f.current, f.pending} {
		if d != nil && d.request != nil {
			addresses = append(addresses, d.request.url) // the last redirect
		}
	}
	p.browser.mu.Unlock()
	for _, a := range addresses {
		if err := p.browser.policy.refusal(a); err != nil {
			return err
		}
	}
	return nil
}

// Same rules as Playwright's documentContent (injected/src/injectedScript.ts).
const contentJS = `shadow => {
	const type = document.doctype ? new XMLSerializer().serializeToString(document.doctype) : '';
	const root = document.documentElement;
	if (!root || !shadow)
		return type + (root ? root.outerHTML : '');
	const shadowRoots = [];
	const collect = scope => {
		for (const element of scope.querySelectorAll('*')) {
			if (element.shadowRoot) {
				shadowRoots.push(element.shadowRoot);
				collect(element.shadowRoot);
			}
		}
	};
	collect(document);
	// getHTML writes only what is in an element.
	const empty = root.cloneNode(false).outerHTML;
	const end = empty.lastIndexOf('</');
	return type + empty.slice(0, end) + root.getHTML({ shadowRoots }) + empty.slice(end);
}`

// read evaluates an expression without side effects, again when the frame
// navigates in the middle.
func (f *Frame) read(ctx context.Context, op, expression string, out any) error {
	return f.do(ctx, op, "", nil, func(ctx context.Context) error {
		for {
			err := f.eval(ctx, utilityWorld, expression, out)
			if err == nil || !retriable(err) || f.parent != nil && f.Detached() {
				return err
			}
			if err := pause(ctx, retryPause); err != nil {
				return f.page.fail(op, "", nil, "the page keeps navigating", err)
			}
		}
	})
}

var functionSource = regexp.MustCompile(`^(?:async)?\s*function[\s*(]`)

// evaluateUser runs an expression or a function of the caller in the page's own
// world. It never runs twice, because it can have side effects.
func (f *Frame) evaluateUser(ctx context.Context, js string, out any, args []any) error {
	x, err := f.context(ctx, mainWorld)
	if err != nil {
		return err
	}
	js = strings.TrimSpace(js)
	if functionSource.MatchString(js) {
		js = "(" + js + ")" // or it would be a declaration without a value
	}
	v, err := x.evaluate(ctx, js, true)
	if err != nil {
		return userError(err)
	}
	if value := x.wrap(v); value != nil {
		defer value.release()
		// A function is called; anything else is only converted to JSON.
		v, err = x.callFunction(ctx, value, "function(...args) { return typeof this === 'function' ? this(...args) : this }", false, args)
		if err != nil {
			return userError(err)
		}
	}
	return decodeResult(v, out)
}

func userError(err error) error {
	if errors.Is(err, errContextLost) {
		return fmt.Errorf("%w: the page navigated while the script ran", ErrNavigation)
	}
	return err
}

// expectArrival runs action and returns the popup or download that it causes.
func expectArrival[T any](ctx context.Context, p *Page, what string, list *[]*waiter[T], action func(context.Context) error) (value T, err error) {
	err = p.around(ctx, what, "", func(ctx context.Context) error {
		value, err = awaitArrival(ctx, p, what, list, action)
		return err
	})
	return value, err
}

func awaitArrival[T any](ctx context.Context, p *Page, what string, list *[]*waiter[T], action func(context.Context) error) (T, error) {
	var none T
	w := newWaiter[T]()
	mu := &p.browser.mu
	mu.Lock()
	if p.gone != nil {
		defer mu.Unlock()
		return none, &Error{Op: what, Kind: errorKind(p.gone), Reason: p.gone.Error(), Err: p.gone}
	}
	if len(p.popupWaiters) == 0 && len(p.downloadWaiters) == 0 {
		for _, o := range p.context.pages {
			o.earlier = o.earlier || o.opener == p && !o.readyDone
		}
	}
	*list = append(*list, w)
	mu.Unlock()
	defer func() {
		mu.Lock()
		*list = without(*list, w)
		mu.Unlock()
	}()
	// Goto reports a download as an error, but here it is the wanted result.
	if err := action(ctx); err != nil && !errors.Is(err, errDownload) {
		return none, err
	}
	select {
	case found := <-w.found:
		if found.err != nil {
			return none, p.fail(what, "", nil, "", found.err)
		}
		return found.value, nil
	case <-ctx.Done():
		return none, p.fail(what, "", nil, fmt.Sprintf("the action did not start a %s", what), ctx.Err())
	}
}

func errorKind(err error) error {
	for _, k := range []error{ErrCrashed, ErrClosed, ErrInvalid} {
		if errors.Is(err, k) {
			return k
		}
	}
	return nil
}

func patternText(pattern any) string {
	switch v := pattern.(type) {
	case string:
		return v
	case Regex:
		return "/" + v.Source + "/" + v.Flags
	case func(string) bool, func(*Request) bool, func(*Response) bool:
		return "" // it has no name
	}
	return fmt.Sprint(pattern)
}

// inputAction gives a raw input its limit and its error.
func (p *Page) inputAction(ctx context.Context, op, target string, run func(context.Context) error) error {
	return p.do(ctx, op, target, func(ctx context.Context) error {
		if err := p.gesture.take(ctx); err != nil {
			return p.fail(op, target, nil, "another action on this page has not ended", err)
		}
		defer p.gesture.give()
		err := run(ctx)
		if _, isTold := errors.AsType[*Error](err); !isTold && errors.Is(err, context.DeadlineExceeded) {
			return p.fail(op, target, nil, "the page did not handle the input", err)
		}
		return err
	})
}
