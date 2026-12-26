package saltimbanquetest

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque"
)

// A function that the page calls runs on another goroutine, where t.Fatal cannot end the
// test.
func TestFailureOnAnotherGoroutine(t *testing.T) {
	t.Parallel()
	url := needBrowser(t)
	for name, fail := range map[string]func(t testing.TB, p *Page){
		"of a method": func(_ testing.TB, p *Page) { p.Timeout(100 * time.Millisecond).GetByText("Missing").Click() },
		"of the test": func(t testing.TB, _ *Page) { t.Fatal("click Missing") },
	} {
		t.Run(name, func(t *testing.T) {
			wentOn, cleaned := false, false
			text := failure(t, func(t testing.TB) {
				p := New(t)
				t.Cleanup(func() {
					p.Title()
					cleaned = true
				})
				p.Goto(url)
				p.OnConsole(func(saltimbanque.ConsoleMessage) {
					fail(t, p)
					wentOn = true
				})
				p.Evaluate(`console.log("now")`, nil)
				for begin := time.Now(); time.Since(begin) < 20*time.Second; {
					p.Title()
				}
				t.Fatal("the failure did not end the test")
			})
			if wentOn {
				t.Error("the function went on after its failure")
			}
			if !cleaned {
				t.Error("the failure also ended a function of Cleanup")
			}
			if !strings.Contains(text, "Missing") || !strings.Contains(text, "a function that the page called has failed") {
				t.Error(text)
			}
		})
	}
}

// A page with an open dialog cannot be drawn.
func TestFailureInADialog(t *testing.T) {
	t.Parallel()
	url := needBrowser(t)
	begin := time.Now()
	text := failure(t, func(t testing.TB) {
		p := New(t)
		p.Goto(url)
		begin = time.Now()
		p.OnDialog(func(d *Dialog) { p.Fatalf("no dialog %q", d.Message()) })
		p.Evaluate(`alert("hi")`, nil)
	})
	if !strings.Contains(text, `no dialog "hi"`) || !strings.Contains(text, "screenshot: ") || strings.Contains(text, "no screenshot") {
		t.Error(text)
	}
	if d := time.Since(begin); d > screenshotLimit {
		t.Errorf("it took %v", d)
	}
}

// The page gets an answer, also when the test fails in the function.
func TestExpose(t *testing.T) {
	t.Parallel()
	url := needBrowser(t)
	text := failure(t, func(t testing.TB) {
		p := New(t)
		p.Expose("title", func(call *Call) any {
			var suffix string
			call.Arg(0, &suffix)
			return call.Page().Title() + suffix
		})
		p.Goto(url)
		var got string
		if p.Evaluate("title('!')", &got); got != "Home!" {
			t.Errorf("title is %q", got)
		}
		p.Evaluate("title().catch(e => e.message)", &got)
	})
	if !strings.Contains(text, "there is no argument 0") || strings.Contains(text, "title is") {
		t.Error(text)
	}
}

func TestEndWaitsForFunctions(t *testing.T) {
	t.Parallel()
	url := needBrowser(t)
	text := failure(t, func(t testing.TB) {
		p := New(t)
		p.Goto(url)
		started := make(chan struct{})
		p.OnConsole(func(saltimbanque.ConsoleMessage) {
			close(started)
			p.Timeout(200 * time.Millisecond).GetByText("Missing").Click()
		})
		p.Evaluate(`console.log("now")`, nil)
		<-started
	})
	if !strings.Contains(text, "Missing") {
		t.Error(text)
	}
}

// go test panics when a test fails after its end.
func TestFailureAfterTheEnd(t *testing.T) {
	t.Parallel()
	url := needBrowser(t)
	hold, ended := make(chan struct{}), make(chan struct{})
	text, failed := pretend(t, func(t testing.TB) {
		p := New(t)
		p.Goto(url)
		started := make(chan struct{})
		p.OnConsole(func(saltimbanque.ConsoleMessage) {
			defer close(ended)
			close(started)
			<-hold
			p.Fatalf("too late")
		})
		p.Evaluate(`console.log("now")`, nil)
		<-started
	})
	if failed || !strings.Contains(text, "still runs after 5s") {
		t.Error(text)
	}
	close(hold)
	<-ended
}

func TestFunctionsStartOnlyDuringTheTest(t *testing.T) {
	t.Parallel()
	url := needBrowser(t)
	p := New(t)
	p.Goto(url)
	calls := make(chan string, 10)
	pretend(t, func(t testing.TB) {
		defer p.With(t).OnConsole(func(m saltimbanque.ConsoleMessage) { calls <- m.Text }).Stop()
		p.Evaluate(`console.log("in the subtest")`, nil)
		if got := <-calls; got != "in the subtest" {
			t.Error(got)
		}
	})
	p.Evaluate(`console.log("after it")`, nil)
	l := p.OnConsole(func(m saltimbanque.ConsoleMessage) { calls <- m.Text })
	p.Evaluate(`console.log("in the test")`, nil)
	if got := <-calls; got != "in the test" {
		t.Error(got)
	}
	l.Stop()
	p.Evaluate(`console.log("to nobody")`, nil)
	p.Title()
	if len(calls) > 0 {
		t.Error(<-calls)
	}
}

func TestNextInATest(t *testing.T) {
	t.Parallel()
	url := needBrowser(t)
	p := New(t)
	p.Goto(url)
	m := Next(p, p.OnConsole, func() { p.Evaluate(`{ console.log("a"); console.log("b") }`, nil) }, func(m saltimbanque.ConsoleMessage) bool { return m.Text == "b" })
	if m.Text != "b" {
		t.Error(m.Text)
	}
	child := Next(p, p.OnPopup, func() { p.Evaluate(`() => { window.open("") }`, nil) }, nil)
	if child.Opener().Unwrap() != p.Unwrap() {
		t.Error("the popup has another opener")
	}
	if p.Opener() != nil {
		t.Error("a page that nobody opened has an opener")
	}
	text := failure(t, func(t testing.TB) {
		p := p.With(t).Timeout(100 * time.Millisecond)
		Next(p, p.OnConsole, nil, nil)
	})
	if !strings.Contains(text, "no such event came") {
		t.Error(text)
	}
}

// What a function gets uses the context of the function, and the page hears of a failure.
func TestFunctionWithContext(t *testing.T) {
	t.Parallel()
	url := needBrowser(t)
	failure(t, func(t testing.TB) {
		p := New(t)
		p.Goto(url)
		ctx, cancel := context.WithCancel(context.Background())
		s := p.s.within(ctx)
		if err := s.elsewhere(func() { s.wrapPage(p.raw).Title() }); err != nil {
			t.Error(err)
		}
		cancel()
		if err := s.elsewhere(func() { s.wrapPage(p.raw).Title() }); !errors.Is(err, errEnded) {
			t.Error("the page did not hear of the failure:", err)
		}
	})
}

// A handle of this package is an argument too, and says so when it is inside another value.
func TestHandles(t *testing.T) {
	t.Parallel()
	p := New(t)
	p.Goto(needBrowser(t))
	list := p.EvaluateHandle("() => [{ n: 1 }, { n: 2 }]")
	var sum int
	all := list.Properties()
	p.Evaluate("(a, b) => a.n + b.n", &sum, all["0"], all["1"])
	if sum != 3 {
		t.Errorf("the sum is %d", sum)
	}
	if text := failure(t, func(t testing.TB) {
		p := New(t)
		p.Evaluate("x => x", nil, map[string]any{"list": p.EvaluateHandle("() => []")})
	}); !strings.Contains(text, "argument of its own") {
		t.Error(text)
	}
}

func TestExpectResponse(t *testing.T) {
	t.Parallel()
	url := needBrowser(t)
	text := failure(t, func(t testing.TB) {
		p := New(t, saltimbanque.BaseURL(url))
		p.Goto(url)
		p.Route("**/title", func(r *Route) {
			answer := r.Fetch(saltimbanque.Overrides{Method: http.MethodPost})
			p.ExpectResponse(answer).ToBeOK()
			r.Fulfill(saltimbanque.Reply{From: answer.Unwrap(), Status: http.StatusAccepted})
		})
		var status int
		if p.Evaluate("fetch('/title').then(r => r.status)", &status); status != http.StatusAccepted {
			t.Errorf("status is %d", status)
		}
		p.ExpectResponse(p.API().Get(url)).ToBeOK()
		p.ExpectResponse(p.API().Get(url), "the shop is closed").Not().ToBeOK()
		t.Error("never")
	})
	if !strings.Contains(text, "the shop is closed") || !strings.Contains(text, "200 OK") || strings.Contains(text, "never") || strings.Contains(text, "status is") {
		t.Error(text)
	}
}

// A route of a test may fail it, but not because the page has closed at the end.
func TestRoute(t *testing.T) {
	t.Parallel()
	url := needBrowser(t)
	text := failure(t, func(t testing.TB) {
		p := New(t)
		p.Goto(url)
		p.Route("**/title", func(r *Route) {
			r.Fulfill(saltimbanque.Reply{Body: []byte(r.Request().Method())})
		})
		var got string
		if p.Evaluate("fetch('/title').then(r => r.text())", &got); got != "GET" {
			t.Errorf("title is %q", got)
		}
		p.Route("**/title", func(r *Route) { r.Abort("nonsense") })
		p.Evaluate("fetch('/title').catch(e => e.name)", &got)
		p.Title()
	})
	if !strings.Contains(text, `no such reason: "nonsense"`) || strings.Contains(text, "title is") {
		t.Error(text)
	}
	text = failure(t, func(t testing.TB) {
		p := New(t)
		p.Goto(url)
		started, closed := make(chan struct{}), make(chan struct{})
		p.Route("**/title", func(r *Route) {
			close(started)
			<-closed
			r.Continue()
		})
		p.Evaluate("void fetch('/title')", nil)
		<-started
		p.Close()
		close(closed)
		t.Fatal("the only failure")
	})
	if !strings.Contains(text, "the only failure") || strings.Contains(text, "continue") {
		t.Error(text)
	}
}
