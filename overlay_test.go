package saltimbanque

import (
	"context"
	"errors"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

const pageWithBanner = `<button id=b onclick="window.clicks = (window.clicks || 0) + 1">Pay</button><input id=i>
	<div id=banner style="position: fixed; inset: 0; background: white"><button id=close onclick="banner.hidden = true">Close</button></div>`

// The function clicks while the action that waits for it has the turn to use the mouse.
func TestOverlayHandlerMayClick(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	fresh(t, p, pageWithBanner)
	var calls atomic.Int32
	p.AddLocatorHandler(p.Locator("#banner"), func(ctx context.Context, l *Locator) error {
		calls.Add(1)
		return l.Locator("button").Click(ctx)
	})
	var running atomic.Int32
	failed := make(chan error, 8)
	for i := range cap(failed) {
		running.Add(1)
		go func() {
			if i%2 == 0 {
				failed <- p.Locator("#b").Click(testContext(t))
			} else {
				failed <- p.Locator("#i").Fill(testContext(t), "x")
			}
		}()
	}
	for range cap(failed) {
		do(t, <-failed)
	}
	equal(t, "calls", calls.Load(), 1)
	equal(t, "clicks", script[int](t, p, "clicks"), 4)
}

func TestOverlayHandlerThatFails(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		handler func(context.Context, *Locator) error
		note    string
	}{
		"an error":  {func(context.Context, *Locator) error { return errors.New("no luck") }, "no luck"},
		"no return": {func(context.Context, *Locator) error { runtime.Goexit(); return nil }, errNoReturn.Error()},
		"a slow click": {func(ctx context.Context, l *Locator) error {
			short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
			defer cancel()
			return l.Locator("#none").Click(short)
		}, "no element matches"},
	} {
		t.Run(name, func(t *testing.T) {
			p := openPage(t)
			fresh(t, p, pageWithBanner)
			l := p.AddLocatorHandler(p.Locator("#banner"), tt.handler)
			err := p.Locator("#b").Click(within(t, 600*time.Millisecond))
			failsWith(t, err, ErrCovered, `the overlay locator("#banner") is still visible after`)
			if e, ok := errors.AsType[*Error](err); !ok {
				t.Errorf("%T", err)
			} else {
				errorHas(t, errors.New(e.Note), tt.note)
			}
			l.Stop()
			failsWith(t, p.Locator("#b").Click(within(t, 300*time.Millisecond)), ErrCovered, "covered by")
			do(t, p.Locator("#close").Click(testContext(t)))
			do(t, p.Locator("#b").Click(testContext(t)))
		})
	}
}

func TestOverlayHandlerThatCannotWork(t *testing.T) {
	t.Parallel()
	p, other := openPage(t), openPage(t)
	fresh(t, p, pageWithBanner)
	handler := func(context.Context, *Locator) error { return nil }
	for want, add := range map[string]func() *Listener{
		"needs a locator and a function": func() *Listener { return p.AddLocatorHandler(p.Locator("p"), nil) },
		"is of another page":             func() *Listener { return p.AddLocatorHandler(other.Locator("p"), handler) },
		"the selector is empty":          func() *Listener { return p.AddLocatorHandler(p.Locator(""), handler) },
		"a number above 0, not 0":        func() *Listener { return p.AddLocatorHandler(p.Locator("p"), handler, Times(0)) },
		"css selector":                   func() *Listener { return p.AddLocatorHandler(p.Locator("p >"), handler) },
	} {
		l := add()
		failsWith(t, p.Locator("#i").Focus(testContext(t)), ErrInvalid, want)
		l.Stop()
	}
	do(t, p.Locator("#i").Focus(testContext(t)))
}

func TestOverlayInIframe(t *testing.T) {
	t.Parallel()
	s := startServer(t)
	p := openPage(t)
	openAt(t, p, s.Prefix+"/empty.html")
	fresh(t, p, `<style>iframe { position: fixed; inset: 0; width: 100%; height: 100%; background: white }</style>
		<button id=b onclick="window.clicked = true">Pay</button><iframe id=f src="`+s.Cross+`/empty.html" hidden></iframe>`)
	banner := p.FrameLocator("#f").Locator("body, head") // the head is never visible
	var calls atomic.Int32
	p.AddLocatorHandler(banner, func(ctx context.Context, _ *Locator) error {
		calls.Add(1)
		return p.Evaluate(ctx, "() => { f.hidden = true; }", nil)
	})
	do(t, p.Locator("#b").Click(testContext(t)))
	equal(t, "calls while it is hidden", calls.Load(), 0)
	// It comes in the middle of a wait that a short limit leaves one long look for.
	do(t, p.Evaluate(testContext(t), "() => { b.hidden = true; setTimeout(() => { f.hidden = false; f.contentWindow; b.hidden = false; }, 300); }", nil))
	do(t, p.Locator("#b").Click(within(t, 1200*time.Millisecond)))
	equal(t, "calls", calls.Load(), 1)
}
