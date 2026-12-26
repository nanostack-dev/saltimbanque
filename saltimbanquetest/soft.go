package saltimbanquetest

import (
	"context"
	"errors"
	"sync"

	"github.com/nanostack-dev/saltimbanque"
)

// ExpectSoft is Expect for a check whose failure marks the test as failed and lets it go on,
// so that one run shows all that is wrong. Only checks can be soft, never actions.
//
//	p.ExpectSoft(p.GetByTestID("total")).ToHaveText("12.00")
//	p.ExpectSoft(p.GetByTestID("tax")).ToHaveText("1.80")
func (p *Page) ExpectSoft(l *Locator, message ...string) *Expectation {
	e := p.Expect(l, message...)
	e.s.soft = true
	return e
}

// ExpectPageSoft is ExpectPage for a soft check, as in ExpectSoft.
func (p *Page) ExpectPageSoft(message ...string) *PageExpectation {
	e := p.ExpectPage(message...)
	e.s.soft = true
	return e
}

// Step runs fn and writes the name to the log of the test before. In a trace, the actions of fn
// stand under it.
//
//	p.Step("fill the cart", func() {
//		p.Goto("/product/7")
//		p.GetByRole("button", saltimbanque.Name("Add")).Click()
//	})
func (p *Page) Step(name string, fn func()) {
	p.s.Helper()
	p.s.Log("step: " + name)
	defer p.raw.Context().Tracing().Group(name)()
	fn()
}

// Eventually calls check until nothing in it fails, for a condition that no single Expect can
// describe. A failure of the p that check gets, and of what comes from it, ends the try and
// not the test. The last one is reported when the time is over, which is after
// saltimbanque.DefaultExpectTimeout or the time of Page.Timeout.
//
//	p.Timeout(30 * time.Second).Eventually(func(p *saltimbanquetest.Page) {
//		p.Reload()
//		p.Timeout(time.Second).ExpectPage().ToHaveTitle("Export is ready")
//	}, saltimbanque.Every(time.Second))
//
// Use the p of check: a failure of the one outside ends the test. A call in check waits by
// itself as long as it can, so give it less time than Eventually has, as above. check runs
// again and again, so it should read and not write.
func (p *Page) Eventually(check func(p *Page), opts ...saltimbanque.PollOption) {
	p.s.Helper()
	ctx, cancel := p.s.call()
	defer cancel()
	if check == nil {
		p.s.fail("Eventually needs a function")
	}
	p.s.check(saltimbanque.Eventually(ctx, func(ctx context.Context) error {
		inner := p.s.within(ctx)
		inner.limit = 0
		inner.try = &try{outer: p.s}
		return inner.try.run(func() { check(&Page{inner, p.raw}) })
	}, opts...))
}

// try is one call of the function of Eventually. A failure in it is a panic with the try
// itself, which run catches, and scope.elsewhere on other goroutines.
type try struct {
	outer *scope // of the page whose Eventually it is

	mu       sync.Mutex
	failures []error
	stopped  bool // by a failure that is not soft
	over     bool
}

func (t *try) run(check func()) (err error) {
	defer func() {
		if caught := recover(); caught != nil && caught != any(t) {
			panic(caught)
		}
		t.mu.Lock()
		defer t.mu.Unlock()
		t.over = true
		err = errors.Join(t.failures...)
	}()
	check()
	return nil
}

// note keeps a failure. It reports false when the try is over, as for a function that the
// page calls later.
func (t *try) note(err error, soft bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.over {
		return false
	}
	t.failures = append(t.failures, err)
	t.stopped = t.stopped || !soft
	return true
}

// goOn ends the try when a function that the page called has failed.
func (t *try) goOn() {
	t.mu.Lock()
	stopped := t.stopped && !t.over
	t.mu.Unlock()
	if stopped {
		panic(t)
	}
}
