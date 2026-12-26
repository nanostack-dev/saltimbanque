package saltimbanquetest

import (
	"context"
	"flag"
	"fmt"
	"os"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/nanostack-dev/saltimbanque"
)

// Config configures the tests of a package. The zero value is ready.
type Config struct {
	Launch  []saltimbanque.LaunchOption
	Context []saltimbanque.ContextOption // for every New, before its own options

	// Setup runs once before the tests with a page of the shared browser, to sign in for
	// example. A failure ends the test program. Teardown runs after the last test, and a
	// failure makes the program fail.
	Setup, Teardown func(p *Page)

	// Screenshot says for which tests a picture of the page is kept, KeepOnFailure by
	// default. The variable SALTIMBANQUE_SCREENSHOT wins over it.
	Screenshot Keep

	// Trace says for which tests a trace is kept, which shows each step of the test in
	// Playwright's viewer. KeepNever is the default, because it makes every test slower: turn it
	// on where nobody can run the test again, as in CI. The variable SALTIMBANQUE_TRACE wins
	// over it.
	Trace        Keep
	TraceOptions []saltimbanque.TraceOption

	// Video says for which tests the videos of all pages are kept. KeepNever is the default. The
	// variable SALTIMBANQUE_VIDEO wins over it. A test whose context knows a secret has no video
	// without saltimbanque.VideoWithSecrets among the options.
	Video        Keep
	VideoOptions []saltimbanque.VideoOption
}

// Keep says for which tests a file is kept. It goes to the artifacts of the test: run
// go test with -artifacts, or it is deleted after the test.
type Keep string

const (
	KeepNever     Keep = "off"
	KeepOnFailure Keep = "failure"
	KeepAlways    Keep = "on"
)

// keeps returns the choice of a variable, or else that of Config, or else the default.
func keeps(variable, field string, chosen, byDefault Keep) (Keep, error) {
	where, keep := variable, Keep(os.Getenv(variable))
	if keep == "" {
		where, keep = "Config."+field, chosen
	}
	switch keep {
	case "":
		return byDefault, nil
	case KeepNever, KeepOnFailure, KeepAlways:
		return keep, nil
	}
	return "", fmt.Errorf("%w: %s is %q: use off, failure or on", saltimbanque.ErrInvalid, where, keep)
}

// Main runs the tests with one configuration and closes their browser. Call it from
// TestMain:
//
//	func TestMain(m *testing.M) {
//		saltimbanquetest.Main(m, saltimbanquetest.Config{
//			Context: []saltimbanque.ContextOption{saltimbanque.BaseURL("https://shop.test")},
//		})
//	}
//
// Statements after it run too: go test ends with the result of the tests by itself.
// Without Main, the browser starts with the defaults and ends with the test program.
func Main(m *testing.M, c Config) {
	shared.mu.Lock()
	shared.config = c
	shared.mu.Unlock()
	if !flag.Parsed() {
		flag.Parse()
	}
	if list := flag.Lookup("test.list"); list != nil && list.Value.String() != "" {
		m.Run() // it prints the names only, which needs no browser
		return
	}
	ok := runAlone("Setup", c.Setup)
	if ok {
		m.Run()
		ok = runAlone("Teardown", c.Teardown)
	}
	shared.mu.Lock()
	if shared.browser != nil {
		if err := shared.browser.Close(); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
		shared.browser = nil
	}
	shared.mu.Unlock()
	if !ok {
		os.Exit(1)
	}
}

// runAlone runs a function of Config, outside of any test, and reports its success.
func runAlone(name string, fn func(*Page)) bool {
	if fn == nil {
		return true
	}
	ctx, cancel := context.WithCancel(context.Background())
	t := &program{name: name, ctx: ctx}
	run := func(fn func()) {
		done := make(chan struct{})
		go func() { // Fatal ends the goroutine
			defer close(done)
			fn()
		}()
		<-done
	}
	run(func() { fn(newPage(t, nil)) })
	cancel()
	for _, clean := range slices.Backward(t.cleanup) {
		run(clean)
	}
	return !t.failed.Load()
}

// program stands for a test while Config.Setup or Config.Teardown runs.
type program struct {
	name    string
	ctx     context.Context
	failed  atomic.Bool
	cleanup []func()
}

func (*program) Helper()                    {}
func (p *program) Name() string             { return p.name }
func (p *program) Failed() bool             { return p.failed.Load() }
func (p *program) Cleanup(fn func())        { p.cleanup = append(p.cleanup, fn) }
func (p *program) Context() context.Context { return p.ctx }
func (p *program) Log(args ...any)          { fmt.Fprintf(os.Stderr, "%s: %s\n", p.name, fmt.Sprint(args...)) }

func (p *program) Error(args ...any) {
	p.Log(args...)
	p.failed.Store(true)
}

func (p *program) Fatal(args ...any) {
	p.Error(args...)
	runtime.Goexit()
}

// ArtifactDir returns a directory that stays, because no test deletes it.
func (p *program) ArtifactDir() string {
	dir, err := os.MkdirTemp("", "saltimbanquetest-")
	if err != nil {
		p.Fatal(err)
	}
	return dir
}
