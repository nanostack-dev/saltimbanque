package saltimbanque

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

func initScript(t *testing.T, to interface {
	AddInitScript(ctx context.Context, js string, args ...any) (*Listener, error)
}, js string, args ...any,
) *Listener {
	t.Helper()
	l, err := to.AddInitScript(testContext(t), js, args...)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func exposed(t *testing.T, to interface {
	Expose(ctx context.Context, name string, fn func(context.Context, *Call) (any, error)) (*Listener, error)
}, name string, fn func(context.Context, *Call) (any, error),
) *Listener {
	t.Helper()
	l, err := to.Expose(testContext(t), name, fn)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestInitScriptForms(t *testing.T) {
	p := openPage(t)
	const note = "(window.got = window.got || []).push"
	for _, js := range []string{
		note + "('script')",
		"() => " + note + "('arrow')",
		"async () => { " + note + "('async arrow') };\n",
		"function() { " + note + "('function') }",
		"const got = 'own scope'; " + note + "(got) // comment",
		"function declared() { " + note + "('declared') }\ndeclared()",
	} {
		initScript(t, p, js)
	}
	initScript(t, p, "function named(...args) { "+note+"(JSON.stringify(args)) }", 1, "two\u2028", nil, map[string]int{"n": 3})
	initScript(t, p, "(a, b) => { "+note+"(a + ' ' + b) }", nan(), -1/zero())
	openAt(t, p, "data:text/html,")
	got := strings.Join(script[[]string](t, p, "got"), "|")
	equal(t, "ran", got, "script|arrow|async arrow|function|own scope|declared|[1,\"two\u2028\",null,{\"n\":3}]|NaN -Infinity")
	equal(t, "scope", script[string](t, p, "typeof declared"), "undefined")
}

func zero() float64 { return 0 }

func nan() float64 { return zero() / zero() }

func TestInitScriptErrors(t *testing.T) {
	p := openPage(t)
	_, err := p.AddInitScript(testContext(t), "x => {}", func() {})
	errorHas(t, err, "add init script", "argument")
	if !errors.Is(err, ErrInvalid) {
		t.Errorf("not ErrInvalid: %v", err)
	}
	if err := p.Context().Close(); err != nil {
		t.Fatal(err)
	}
	for _, add := range []func(context.Context, string, ...any) (*Listener, error){p.AddInitScript, p.Context().AddInitScript} {
		l, err := add(testContext(t), "1")
		if !errors.Is(err, ErrClosed) || l != nil {
			t.Errorf("after the end: %v", err)
		}
	}
	var none *Listener
	none.Stop()
}

// The program does not see the pages that read the storage, and its scripts must not run
// there: they could change what is read.
func TestInitScriptsStayOutOfStoragePages(t *testing.T) {
	s := startServer(t)
	p := openPage(t)
	var calls atomic.Int32
	exposed(t, p.Context(), "tell", func(context.Context, *Call) (any, error) { calls.Add(1); return nil, nil })
	initScript(t, p.Context(), "localStorage.setItem('ran', 'yes'); tell()")
	openAt(t, p, s.Prefix+"/empty.html")
	eventually(t, "the page has called", func() bool { return calls.Load() == 1 })
	script[any](t, p, "localStorage.setItem('ran', 'changed')")
	openAt(t, p, s.Cross+"/empty.html")
	eventually(t, "the other page has called", func() bool { return calls.Load() == 2 })
	state, err := p.Context().StorageState(testContext(t))
	if err != nil {
		t.Fatal(err)
	}
	if text := fmt.Sprint(state.Origins); !strings.Contains(text, "changed") {
		t.Errorf("a script ran in the page that reads the storage: %s", text)
	}
	equal(t, "calls", calls.Load(), 2)
}

func TestExposedCall(t *testing.T) {
	s := startServer(t)
	p := openPage(t)
	calls := make(chan *Call, 1)
	exposed(t, p, "tell", func(_ context.Context, call *Call) (any, error) { calls <- call; return nil, nil })
	openAt(t, p, s.Prefix+"/frames/one-frame.html")
	if err := p.Evaluate(testContext(t), "frames[0].tell(7, 'seven')", nil); err != nil {
		t.Fatal(err)
	}
	call := <-calls
	if call.Page() != p || call.Frame() != p.frames()[1] {
		t.Error("the call has another page or frame")
	}
	var n int
	var text string
	if err := errors.Join(call.Arg(0, &n), call.Arg(1, &text)); err != nil || n != 7 || text != "seven" {
		t.Errorf("arguments %d %q %v", n, text, err)
	}
	for i, part := range map[int]string{-1: "no argument -1", 2: "no argument 2, the page gave 2", 1: "argument 1"} {
		err := call.Arg(i, &n)
		errorHas(t, err, part)
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("not ErrInvalid: %v", err)
		}
	}
}

func TestExposeErrors(t *testing.T) {
	p := openPage(t)
	fn := func(context.Context, *Call) (any, error) { return nil, nil }
	_, err := p.Expose(testContext(t), "", fn)
	errorHas(t, err, "expose", "name")
	_, err = p.Expose(testContext(t), injected.Binding, fn)
	errorHas(t, err, "name of its own")
	_, err = p.Context().Expose(testContext(t), "fn", nil)
	errorHas(t, err, "expose fn", "nil")
	exposed(t, p, "bad", func(context.Context, *Call) (any, error) { return make(chan int), nil })
	errorHas(t, p.Evaluate(testContext(t), "bad()", nil), "the function returned no JSON value")
	exposed(t, p, "raw", func(context.Context, *Call) (any, error) { return json.RawMessage(`{"a":[1]}`), nil })
	equal(t, "raw", script[string](t, p, "raw().then(v => JSON.stringify(v))"), `{"a":[1]}`)
	errorHas(t, p.Evaluate(testContext(t), "raw(1n)", nil), "argument 1 of raw is no JSON value")
	errorHas(t, p.Evaluate(testContext(t), "raw('x'.repeat(3 << 20))", nil), "the arguments of raw have more than")
	equal(t, "large", script[int](t, p, "raw('x'.repeat(1 << 20)).then(() => 1)"), 1)
}

// A function can use the page that waits for it, and its page can go away under it.
func TestExposedFunctionUsesThePage(t *testing.T) {
	s := startServer(t)
	p := openPage(t)
	exposed(t, p, "address", func(ctx context.Context, call *Call) (any, error) {
		var path string
		err := call.Page().Evaluate(ctx, "location.pathname", &path)
		return path, err
	})
	ended := make(chan error, 1)
	exposed(t, p, "leave", func(ctx context.Context, call *Call) (any, error) {
		_, err := call.Page().Goto(ctx, s.Prefix+"/title.html")
		ended <- err
		return "nobody hears this", nil
	})
	waits := make(chan error, 1)
	exposed(t, p, "wait", func(ctx context.Context, _ *Call) (any, error) {
		<-ctx.Done()
		waits <- context.Cause(ctx)
		return nil, ctx.Err()
	})
	openAt(t, p, s.Prefix+"/empty.html")
	equal(t, "address", script[string](t, p, "address()"), "/empty.html")
	script[any](t, p, "void setTimeout(leave)") // or the answer of this script can be lost with its document
	if err := <-ended; err != nil {
		t.Errorf("a navigation ended the function that made it: %v", err)
	}
	equal(t, "address after it", script[string](t, p, "address()"), "/title.html")
	script[any](t, p, "void wait()")
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-waits; !errors.Is(err, ErrClosed) {
		t.Errorf("the page is closed, but the function got %v", err)
	}
}

func TestTooManyCalls(t *testing.T) {
	p := openPage(t)
	release := make(chan struct{})
	exposed(t, p, "slow", func(context.Context, *Call) (any, error) { <-release; return 1, nil })
	err := p.Evaluate(testContext(t), fmt.Sprintf("window.all = Array.from({length: %d}, slow); slow()", maxCalls), nil)
	errorHas(t, err, "1000 calls of functions have not returned yet")
	close(release)
	equal(t, "answers", script[int](t, p, "Promise.all(all).then(list => list.reduce((a, b) => a + b))"), maxCalls)
	equal(t, "one more", script[int](t, p, "slow()"), 1)
}

// The scripts of saltimbanque have functions that the page does not see.
func TestHiddenFunction(t *testing.T) {
	p := openPage(t)
	stop, err := bind(testContext(t), p, "hidden", true, func(_ context.Context, call *Call) (any, error) { return call.Args(), nil })
	if err != nil {
		t.Fatal(err)
	}
	const names = "Object.keys(window).concat(typeof window.hidden).filter(k => /hidden|saltimbanque/.test(k)).join()"
	const call = injected.Binding + ".call('hidden', 1, 'two').then(JSON.stringify)"
	for range 2 {
		equal(t, "names", script[string](t, p, names), "")
		equal(t, "answer", script[string](t, p, call), `[1,"two"]`)
		openAt(t, p, "data:text/html,")
	}
	stop()
	errorHas(t, p.Evaluate(testContext(t), call, nil), "not a function")
}

// Whatever a page sends through the binding, the program goes on.
func TestForgedCalls(t *testing.T) {
	p := openPage(t)
	exposed(t, p, "one", func(context.Context, *Call) (any, error) { return 1, nil })
	errorHas(t, p.Evaluate(testContext(t), injected.Binding+".call('two')", nil), "")
	for _, text := range []string{"", "{", "[]", "{}", `{"name":"two","number":1}`, `{"name":"one","number":-1}`, "\x00"} {
		w := p.main.worlds[mainWorld].js
		p.browser.receive(p.id, driver.BindingCalled{Frame: p.main.id, World: w, Text: text})
	}
	equal(t, "still works", script[int](t, p, "one()"), 1)
}

// The page goes away while Expose waits: it is there, or it says that the page is closed.
func TestExposeWhileThePageCloses(t *testing.T) {
	b := launchBrowser(t)
	for range 10 {
		p := pageOf(t, b)
		var done sync.WaitGroup
		done.Go(func() { _ = p.Close() })
		_, err := p.Expose(testContext(t), "foo", func(context.Context, *Call) (any, error) { return nil, nil })
		if err != nil && !errors.Is(err, ErrClosed) {
			t.Errorf("wrong error: %v", err)
		}
		done.Wait()
	}
}

// An iframe with a process of its own goes away while a script is on its way to it.
func TestExposeWhileAnIframeGoes(t *testing.T) {
	s := startServer(t)
	p := isolatedPage(t)
	for i := range 10 {
		openAt(t, p, s.Prefix+"/dynamic-oopif.html")
		eventually(t, "the iframe has a process", func() bool { return processes(p) == 1 })
		script[any](t, p, "void setTimeout(() => document.querySelector('iframe').remove())")
		name := fmt.Sprint("fn", i)
		exposed(t, p, name, func(context.Context, *Call) (any, error) { return i, nil })
		equal(t, "answer", script[int](t, p, "window."+name+"()"), i)
	}
}

func TestExposeLimit(t *testing.T) {
	p := openPage(t)
	ctx, cancel := context.WithTimeout(testContext(t), time.Nanosecond)
	defer cancel()
	fn := func(context.Context, *Call) (any, error) { return 1, nil }
	if l, err := p.Expose(ctx, "late", fn); !errors.Is(err, context.DeadlineExceeded) || l != nil {
		t.Errorf("no time: %v", err)
	}
	exposed(t, p, "late", fn) // the name is free again
	equal(t, "answer", script[int](t, p, "late()"), 1)
}
