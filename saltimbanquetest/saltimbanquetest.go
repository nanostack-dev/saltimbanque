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
	"github.com/nanostack-dev/saltimbanque/internal/bridge"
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
	keep, err := chosenArtifacts()
	if err != nil {
		t.Fatal(err)
	}
	page, err := open(keep, opts)
	if err != nil {
		t.Fatal(err)
	}
	p := (&scope{test: testOf(t), keep: keep}).wrapPage(page)
	t.Cleanup(func() {
		t.Helper()
		p.s.end()
		p.s.endTrace()
		if keep.video != KeepNever && !keep.video.wants(p.s.Failed()) {
			bridge.DropVideos(page.Context()) // the close does not wait for their last picture then
		}
		if err := page.Context().Close(); err != nil && !errors.Is(err, saltimbanque.ErrClosed) {
			t.Fatal(fmt.Sprintf("close the page: %v", err))
		}
		p.s.saveVideos()
	})
	if err := p.s.startTrace(); err != nil {
		t.Fatal(err)
	}
	return p
}

func open(keep artifacts, opts []saltimbanque.ContextOption) (*saltimbanque.Page, error) {
	shared.mu.Lock()
	first := shared.config.Context
	if keep.video != KeepNever {
		first = append(slices.Clone(first), saltimbanque.RecordVideo(shared.config.VideoOptions...))
	}
	opts = slices.Concat(first, opts)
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

// Scope is a *Locator or a *FrameLocator, for Within.
type Scope interface{ unwrapScope() saltimbanque.Scope }

func (l *Locator) unwrapScope() saltimbanque.Scope      { return l.raw }
func (f *FrameLocator) unwrapScope() saltimbanque.Scope { return f.raw }

// Within finds the same elements, but only inside an element that outer finds, or inside its
// iframe when outer is a FrameLocator. First, Last and Nth then count inside each of them.
//
//	second := p.GetByRole("cell").Nth(1)
//	p.Expect(second.Within(p.GetByRole("row"))).ToHaveText([]string{"Ada", "Bob"})
func (l *Locator) Within(outer Scope) *Locator {
	return &Locator{l.s, l.raw.Within(outer.unwrapScope())}
}

// Expect starts an expectation on an element. A message comes first in the failure:
//
//	p.Expect(menu, "should be signed in").ToBeVisible()
func (p *Page) Expect(l *Locator, message ...string) *Expectation {
	inner := *l.s
	inner.test, inner.base, inner.try = p.s.test, p.s.base, p.s.try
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

// ExpectResponse starts an expectation on an answer to an APIContext, with a message as in
// Expect.
//
//	p.ExpectResponse(p.API().Get("/health")).ToBeOK()
func (p *Page) ExpectResponse(r *APIResponse, message ...string) *ResponseExpectation {
	inner := *p.s
	inner.message = strings.Join(message, " ")
	return &ResponseExpectation{&inner, saltimbanque.ExpectResponse(r.raw)}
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

// MarshalJSON fails, as that of saltimbanque.JSHandle does.
func (h *JSHandle) MarshalJSON() ([]byte, error) { return h.raw.MarshalJSON() }
