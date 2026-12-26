package saltimbanquetest

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque"
)

const (
	// screenshotLimit bounds the picture of a failure: the page may be the problem.
	screenshotLimit = 5 * time.Second
	// functionLimit is how long the end of a test waits for functions that the page
	// called and that still run.
	functionLimit = 5 * time.Second
)

// tester is what this package needs of a testing.TB. Config.Setup and Config.Teardown
// run without a test, so they have their own.
type tester interface {
	Helper()
	Name() string
	Log(args ...any)
	Error(args ...any)
	Fatal(args ...any)
	Failed() bool
	Cleanup(fn func())
	Context() context.Context
	ArtifactDir() string
}

// test is one test with what all its pages share.
type test struct {
	tester
	mu       sync.Mutex
	running  int                         // functions that the page called and that have not returned
	idle     chan struct{}               // from finish on; closed when none of them runs any more
	stopped  bool                        // one of them failed, so the test must end too
	over     bool                        // one did not return in time: its failure would come too late
	pictured map[*saltimbanque.Page]bool // one picture of each is enough
	written  map[string]bool             // expected files, by their path

	traces map[*saltimbanque.Tracing]*ownTrace // that record for Config.Trace
}

// tests holds the tests that have a page.
var tests struct {
	mu   sync.Mutex
	open map[tester]*test
}

func testOf(t tester) *test {
	tests.mu.Lock()
	defer tests.mu.Unlock()
	if tests.open[t] == nil {
		if tests.open == nil {
			tests.open = map[tester]*test{}
		}
		tests.open[t] = &test{tester: t, pictured: map[*saltimbanque.Page]bool{}, traces: map[*saltimbanque.Tracing]*ownTrace{}}
	}
	return tests.open[t]
}

// finish starts no function any more and waits for those that run. It is safe to call
// twice.
func (t *test) finish() {
	t.Helper()
	tests.mu.Lock()
	delete(tests.open, t.tester)
	tests.mu.Unlock()

	t.mu.Lock()
	if t.idle == nil {
		t.idle = make(chan struct{})
		if t.running == 0 {
			close(t.idle)
		}
	}
	t.mu.Unlock()
	select {
	case <-t.idle:
	case <-time.After(functionLimit):
		t.mu.Lock()
		defer t.mu.Unlock()
		if !t.over {
			t.over = true
			t.Log(fmt.Sprintf("a function that the page called still runs after %v: what fails in it now is not reported", functionLimit))
		}
	}
}

// enter counts a function that starts. It reports false when the test has ended.
func (t *test) enter() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.idle != nil {
		return false
	}
	t.running++
	return true
}

func (t *test) leave(failed bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.stopped = t.stopped || failed
	if t.running--; t.running == 0 && t.idle != nil {
		close(t.idle)
	}
}

// fatal ends the test, or only the goroutine when the test has ended: go test panics
// when a test fails after its end. A soft failure lets the test go on.
func (t *test) fatal(text string, soft bool) {
	t.Helper()
	t.mu.Lock()
	defer t.mu.Unlock() // also when Fatal ends the goroutine
	switch {
	case t.over:
		runtime.Goexit()
	case soft:
		t.Error(text)
	default:
		t.Fatal(text)
	}
}

// scope is what the wrappers of one page have in common.
type scope struct {
	*test
	page    *saltimbanque.Page
	keep    artifacts
	base    context.Context // of the function that the page called; nil in the test itself
	limit   time.Duration   // 0 for the default limits
	message string          // of an expectation
	soft    bool            // an expectation whose failure does not end the test
	try     *try            // of Eventually; nil outside of it
}

// call returns the context for one call. The test ends here when a function that the
// page called has failed meanwhile, but functions of t.Cleanup go on.
func (s *scope) call() (context.Context, context.CancelFunc) {
	s.mu.Lock()
	stopped := s.stopped
	s.mu.Unlock()
	if stopped && s.Context().Err() == nil {
		s.Helper()
		s.fatal("the test ends here, because a function that the page called has failed: see above", false)
	}
	if s.try != nil {
		s.try.goOn()
	}
	ctx := s.base
	if ctx == nil {
		// Not the context of the test: it has ended when functions of t.Cleanup run.
		ctx = context.Background()
	}
	if s.limit > 0 {
		return context.WithTimeout(ctx, s.limit)
	}
	return ctx, func() {}
}

// within returns the scope of a function that the page calls with ctx.
func (s *scope) within(ctx context.Context) *scope {
	inner := *s
	inner.base = ctx
	return &inner
}

var errEnded = errors.New("the test has ended")

// elsewhere runs a function that the page calls. It has a goroutine of its own, because
// a failure ends that. The error is for the page: nobody else has an answer for it.
func (s *scope) elsewhere(fn func()) error {
	if !s.enter() {
		return errEnded
	}
	returned, inTry, done := false, false, make(chan struct{})
	go func() {
		defer close(done)
		defer func() {
			caught := recover()
			if _, inTry = caught.(*try); caught != nil && !inTry {
				panic(caught)
			}
		}()
		fn()
		returned = true
	}()
	<-done
	s.leave(!returned && !inTry && s.Failed())
	if !returned {
		return errEnded
	}
	return nil
}

// orNil returns nil in place of a function that calls nil.
func orNil[F any](isNil bool, fn F) (none F) {
	if isNil {
		return none
	}
	return fn
}

// wrapPage returns nil for nil: not every page has an opener.
func (s *scope) wrapPage(p *saltimbanque.Page) *Page {
	if p == nil {
		return nil
	}
	inner := *s
	inner.page = p
	return &Page{&inner, p}
}

func wrapAll[Raw, Wrapped any](list []Raw, wrap func(Raw) Wrapped) []Wrapped {
	out := make([]Wrapped, len(list))
	for i, raw := range list {
		out[i] = wrap(raw)
	}
	return out
}

func wrapMap[Raw, Wrapped any](all map[string]Raw, wrap func(Raw) Wrapped) map[string]Wrapped {
	out := make(map[string]Wrapped, len(all))
	for name, raw := range all {
		out[name] = wrap(raw)
	}
	return out
}

func unwrapAll(list []*Locator) []*saltimbanque.Locator {
	return wrapAll(list, (*Locator).Unwrap)
}

// check ends the test when err is not nil. A function that learns that its page is closed only
// ends itself: the test did that.
func (s *scope) check(err error) {
	if err != nil {
		s.Helper()
		if s.base != nil && s.base.Err() != nil && errors.Is(err, saltimbanque.ErrClosed) {
			runtime.Goexit()
		}
		s.failWith(err)
	}
}

func (s *scope) fail(text string) {
	s.Helper()
	s.failWith(errors.New(text))
}

func (s *scope) failWith(err error) {
	s.Helper()
	if s.message != "" {
		err = fmt.Errorf("%s\n%w", s.message, err)
	}
	if s.try != nil {
		if s.try.note(err, s.soft) {
			if !s.soft {
				panic(s.try)
			}
			return
		}
		outer := *s.try.outer
		outer.soft = s.soft
		outer.failWith(err)
		return
	}
	text := err.Error()
	if url := s.page.URL(); url != "" {
		text += "\npage: " + url
	}
	s.mu.Lock()
	waits := s.running > 0
	s.mu.Unlock()
	// The page may wait for a function, as it does with an open dialog, and then there is
	// no picture. The end of the test takes it.
	if s.keep.screenshot != KeepNever && !waits {
		text += "\n" + s.picture()
	}
	s.fatal(text, s.soft)
}

// end takes the picture of a test that has none of this page yet, and waits for the
// functions that the page called.
func (s *scope) end() {
	s.Helper()
	s.mu.Lock()
	has := s.pictured[s.page]
	s.mu.Unlock()
	if !has && s.keep.screenshot.wants(s.Failed()) {
		s.Log(s.picture())
	}
	s.finish()
}

// picture saves a screenshot and returns a line that says where.
func (s *scope) picture() string {
	s.mu.Lock()
	s.pictured[s.page] = true
	s.mu.Unlock()
	path, err := s.screenshot()
	if err != nil {
		return fmt.Sprintf("no screenshot: %v", err)
	}
	return "screenshot: " + path + s.fate()
}

// fate says what becomes of a file in the directory of artifacts.
func (s *scope) fate() string {
	if _, isTest := s.tester.(testing.TB); isTest && !keepsArtifacts() {
		return " (deleted after the test; keep it with go test -artifacts)"
	}
	return ""
}

func (s *scope) screenshot() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), screenshotLimit)
	defer cancel()
	picture, err := s.page.Screenshot(ctx)
	if err != nil {
		return "", err
	}
	path, err := s.newFile("page-*.png")
	if err != nil {
		return "", err
	}
	return path, os.WriteFile(path, picture, 0o600)
}

func keepsArtifacts() bool {
	f := flag.Lookup("test.artifacts")
	return f != nil && f.Value.String() == "true"
}
