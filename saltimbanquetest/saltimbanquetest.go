// Package saltimbanquetest drives a browser in tests. It has the methods of package
// saltimbanque without the context and the error: a failure ends the test, with the
// reason and a screenshot.
//
//	func TestSignIn(t *testing.T) {
//		p := saltimbanquetest.New(t, saltimbanque.BaseURL(server.URL))
//		p.Goto("/login")
//		p.GetByLabel("Email").Fill("ada@example.com")
//		p.GetByRole("button", saltimbanque.Name("Sign in")).Click()
//		p.Expect(p.GetByRole("heading", saltimbanque.Name("Welcome"))).ToBeVisible()
//	}
//
// All tests of a package share one browser, which starts with the first test that
// needs it. Each test has its own context, so tests can run in parallel. Main sets
// options for all of them, and signs in once.
//
// The page calls the functions of OnConsole, OnDialog and the like while the test goes
// on. When one of them fails, by a method of this package or by t.Fatal, it ends there,
// the test counts as failed, and the next call of the test ends it too. At its end a
// test waits up to 5 seconds for such functions.
package saltimbanquetest

//go:generate go run ./internal/gen

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque"
)

// shared is the browser of the test program.
var shared struct {
	mu      sync.Mutex
	config  Config
	browser *saltimbanque.Browser
}

// New opens a page in a new context. Both close when the test ends.
func New(t testing.TB, opts ...saltimbanque.ContextOption) *Page {
	t.Helper()
	return newPage(t, opts)
}

func newPage(t tester, opts []saltimbanque.ContextOption) *Page {
	t.Helper()
	keep, err := keepScreenshot()
	if err != nil {
		t.Fatal(err)
	}
	page, err := open(opts)
	if err != nil {
		t.Fatal(err)
	}
	p := (&scope{test: testOf(t), keep: keep}).wrapPage(page)
	t.Cleanup(func() {
		t.Helper()
		p.s.end()
		if err := page.Context().Close(); err != nil && !errors.Is(err, saltimbanque.ErrClosed) {
			t.Fatal(fmt.Sprintf("close the page: %v", err))
		}
	})
	return p
}

func open(opts []saltimbanque.ContextOption) (*saltimbanque.Page, error) {
	shared.mu.Lock()
	opts = slices.Concat(shared.config.Context, opts)
	shared.mu.Unlock()
	b, err := browser(nil)
	if err != nil {
		return nil, err
	}
	page, err := b.NewPage(context.Background(), opts...)
	if errors.Is(err, saltimbanque.ErrClosed) { // it crashed in an earlier test
		if b, err = browser(b); err != nil {
			return nil, err
		}
		page, err = b.NewPage(context.Background(), opts...)
	}
	return page, err
}

// browser returns the shared browser. It starts one when there is none, or when the
// shared one is still broken.
func browser(broken *saltimbanque.Browser) (*saltimbanque.Browser, error) {
	shared.mu.Lock()
	defer shared.mu.Unlock()
	if shared.browser != nil && shared.browser == broken {
		_ = broken.Close() // it is gone; this only cleans up
		shared.browser = nil
	}
	if shared.browser == nil {
		b, err := saltimbanque.Launch(context.Background(), shared.config.Launch...)
		if err != nil {
			return nil, err
		}
		shared.browser = b
	}
	return shared.browser, nil
}

// With returns the same page for a subtest, so that a failure ends the subtest.
func (p *Page) With(t testing.TB) *Page {
	inner := *p.s
	inner.test = testOf(t)
	t.Cleanup(inner.end)
	return &Page{&inner, p.raw}
}

// Timeout returns the same page with another time limit for each call, also for the
// locators that it creates.
func (p *Page) Timeout(d time.Duration) *Page {
	inner := *p.s
	inner.limit = d
	return &Page{&inner, p.raw}
}

// Expect starts an expectation on an element. A message comes first in the failure:
//
//	p.Expect(menu, "should be signed in").ToBeVisible()
func (p *Page) Expect(l *Locator, message ...string) *Expectation {
	inner := *l.s
	inner.test = p.s.test
	inner.base = p.s.base
	if p.s.limit > 0 {
		inner.limit = p.s.limit
	}
	inner.message = strings.Join(message, " ")
	return &Expectation{&inner, saltimbanque.Expect(l.raw)}
}

// ExpectPage starts an expectation on the page, with a message as in Expect.
func (p *Page) ExpectPage(message ...string) *PageExpectation {
	inner := *p.s
	inner.message = strings.Join(message, " ")
	return &PageExpectation{&inner, saltimbanque.ExpectPage(p.raw)}
}

// Next is saltimbanque.Next: it runs action and returns the first event for which match
// returns true.
//
//	msg := saltimbanquetest.Next(p, p.OnConsole, func() { save.Click() }, nil)
func Next[E any](p *Page, on func(func(E)) *saltimbanque.Listener, action func(), match func(E) bool) E {
	p.s.Helper()
	ctx, cancel := p.s.call()
	defer cancel()
	event, err := saltimbanque.Next(ctx, on, func(context.Context) error {
		if action != nil {
			action()
		}
		return nil
	}, match)
	p.s.check(err)
	return event
}

// Fatalf ends the test as a method of p does that fails: with the address of the page
// and a screenshot.
func (p *Page) Fatalf(format string, args ...any) {
	p.s.Helper()
	p.s.fail(fmt.Sprintf(format, args...))
}
