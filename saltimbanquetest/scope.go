package saltimbanquetest

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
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
	Log(args ...any)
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
		tests.open[t] = &test{tester: t, pictured: map[*saltimbanque.Page]bool{}}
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
// when a test fails after its end.
func (t *test) fatal(text string) {
	t.Helper()
	t.mu.Lock()
	defer t.mu.Unlock() // also when Fatal ends the goroutine
	if t.over {
		runtime.Goexit()
	}
	t.Fatal(text)
}

// scope is what the wrappers of one page have in common.
type scope struct {
	*test
	page    *saltimbanque.Page
	keep    Keep
	base    context.Context // of the function that the page called; nil in the test itself
	limit   time.Duration   // 0 for the default limits
	message string          // of an expectation
}

// call returns the context for one call. The test ends here when a function that the
// page called has failed meanwhile, but functions of t.Cleanup go on.
func (s *scope) call() (context.Context, context.CancelFunc) {
	s.mu.Lock()
	stopped := s.stopped
	s.mu.Unlock()
	if stopped && s.Context().Err() == nil {
		s.Helper()
		s.fatal("the test ends here, because a function that the page called has failed: see above")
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
	returned, done := false, make(chan struct{})
	go func() {
		defer close(done)
		fn()
		returned = true
	}()
	<-done
	s.leave(!returned && s.Failed())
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

func unwrapAll(list []*Locator) []*saltimbanque.Locator {
	return wrapAll(list, (*Locator).Unwrap)
}

// check ends the test when err is not nil.
func (s *scope) check(err error) {
	if err != nil {
		s.Helper()
		s.fail(err.Error())
	}
}

func (s *scope) fail(text string) {
	s.Helper()
	if s.message != "" {
		text = s.message + "\n" + text
	}
	if url := s.page.URL(); url != "" {
		text += "\npage: " + url
	}
	s.mu.Lock()
	waits := s.running > 0
	s.mu.Unlock()
	// The page may wait for a function, as it does with an open dialog, and then there is
	// no picture. The end of the test takes it.
	if s.keep != KeepNever && !waits {
		text += "\n" + s.picture()
	}
	s.fatal(text)
}

// end takes the picture of a test that has none of this page yet, and waits for the
// functions that the page called.
func (s *scope) end() {
	s.Helper()
	s.mu.Lock()
	has := s.pictured[s.page]
	s.mu.Unlock()
	if !has && (s.keep == KeepAlways || s.keep == KeepOnFailure && s.Failed()) {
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
	if _, isTest := s.tester.(testing.TB); isTest && !keepsArtifacts() {
		return fmt.Sprintf("screenshot: %s (deleted after the test; keep it with go test -artifacts)", path)
	}
	return "screenshot: " + path
}

func (s *scope) screenshot() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), screenshotLimit)
	defer cancel()
	picture, err := s.page.Screenshot(ctx)
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp(s.ArtifactDir(), "page-*.png")
	if err != nil {
		return "", err
	}
	_, err = f.Write(picture)
	return filepath.Clean(f.Name()), errors.Join(err, f.Close())
}

func keepsArtifacts() bool {
	f := flag.Lookup("test.artifacts")
	return f != nil && f.Value.String() == "true"
}
