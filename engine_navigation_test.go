package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

// Ids in comments are those of Playwright's test suite.

func TestGotoLoads(t *testing.T) {
	s := startServer(t)
	p := openPage(t)
	res := openAt(t, p, s.Prefix+"/empty.html") // NA-001
	equal(t, "status", res.Status(), 200)
	equal(t, "URL", p.URL(), s.Prefix+"/empty.html")
	main := p.mainFrame()

	res = openAt(t, p, s.Cross+"/title.html") // NA-006: another process
	equal(t, "URL", res.URL(), s.Cross+"/title.html")
	equal(t, "address of the document", script[string](t, p, "location.href"), s.Cross+"/title.html")
	equal(t, "main frame kept", p.mainFrame(), main)
	title, err := p.Title(testContext(t))
	if err != nil || title == "" {
		t.Errorf("title %q, %v", title, err)
	}
}

func TestGotoAnswers(t *testing.T) {
	s := startServer(t)
	s.Handle("/missing", testserver.Route{Status: 404, Body: "nothing here"})
	s.Handle("/missing-empty", testserver.Route{Status: 404})
	s.Handle("/broken-empty", testserver.Route{Status: 500})
	s.Handle("/hop1", testserver.Route{Redirect: "/hop2"})
	s.Handle("/hop2", testserver.Route{Redirect: "/title.html"})
	p := openPage(t)
	for _, c := range []struct {
		path, end string
		status    int
	}{
		{"/missing", "/missing", 404},
		{"/missing-empty", "/missing-empty", 404},
		{"/broken-empty", "/broken-empty", 500},
		{"/hop1", "/title.html", 200},
	} {
		res := openAt(t, p, s.Prefix+c.path)
		if res == nil {
			t.Fatalf("%s: no response", c.path)
		}
		equal(t, c.path+" status", res.Status(), c.status)
		equal(t, c.path+" URL", res.URL(), s.Prefix+c.end)
	}
}

func closedPort(t *testing.T) string {
	t.Helper()
	return "http://127.0.0.1:" + testserver.ClosedPort(t)
}

// The error page of a refused address commits after the failure is known. In
// Playwright 1.66.1 it makes the next goto fail, ten times out of ten.
func TestGotoAfterRefusedGoto(t *testing.T) {
	s := startServer(t)
	p := openPage(t)
	refused := closedPort(t)
	for i := range 20 {
		_, err := p.Goto(testContext(t), refused+"/x")
		if !errors.Is(err, ErrNavigation) {
			t.Fatalf("round %d: %v", i, err)
		}
		errorHas(t, err, "net::ERR_CONNECTION_REFUSED", refused)
		openAt(t, p, s.Prefix+"/empty.html")
		equal(t, "URL", p.URL(), s.Prefix+"/empty.html")
	}
}

// The same without the pause that Goto makes after a failure.
func TestLateErrorPageIsIgnored(t *testing.T) {
	s := startServer(t)
	p := openPage(t)
	refused := closedPort(t)
	f := p.mainFrame()
	for i := range 20 {
		short, cancel := context.WithCancel(testContext(t))
		id, err := p.driver.Navigate(short, f.currentID(), refused, "")
		failure, ok := errors.AsType[*driver.LoadError](err)
		if !ok {
			t.Fatal(err)
		}
		cancel()
		p.browser.mu.Lock()
		events := f.collect()
		p.browser.mu.Unlock()
		f.failedNavigation(short, events, id, failure)
		if _, err := p.Goto(testContext(t), s.Prefix+"/empty.html"); err != nil {
			t.Fatalf("round %d: %v", i, err)
		}
	}
}

func TestGotoWithoutDocument(t *testing.T) {
	s := startServer(t)
	s.Handle("/204", testserver.Route{Status: 204})
	s.Handle("/reset", testserver.Route{Destroy: true})
	p := openPage(t)
	openAt(t, p, s.Prefix+"/title.html")
	_, err := p.Goto(testContext(t), s.Prefix+"/204") // NA-020
	errorHas(t, err, "net::ERR_ABORTED")
	equal(t, "the old page stays", p.URL(), s.Prefix+"/title.html")
	_, err = p.Goto(testContext(t), s.Prefix+"/reset")
	errorHas(t, err, "net::ERR_EMPTY_RESPONSE")
	openAt(t, p, s.Prefix+"/empty.html")
}

func TestGotoRejectsAddresses(t *testing.T) {
	p := openPage(t)
	for _, address := range []string{"example.com", "/path", "http://bad host/", "chrome://settings", "view-source:chrome://settings/"} {
		if _, err := p.Goto(testContext(t), address); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", address, err)
		}
	}
	_, err := p.Goto(testContext(t), "asdf://qwerty") // NA-023
	errorHas(t, err, "net::ERR")
}

func TestGotoTimeout(t *testing.T) {
	s := startServer(t)
	s.Handle("/stall.html", testserver.Route{Stall: true})
	s.Handle("/stall.css", testserver.Route{Stall: true})
	s.Handle("/slow.html", testserver.Route{Body: "<link rel=stylesheet href=/stall.css>"})
	p := openPage(t)
	for path, reason := range map[string]string{"/stall.html": "the server did not answer", "/slow.html": `did not reach "load"`} {
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		_, err := p.Goto(ctx, s.Prefix+path) // NA-030
		cancel()
		errorHas(t, err, s.Prefix+path, reason, "timed out")
		if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, ErrNavigation) {
			t.Errorf("%s: kinds of %v", path, err)
		}
	}
	// NA-064: commit does not wait for the style sheet.
	openAt(t, p, s.Prefix+"/slow.html", Until(Commit))
	openAt(t, p, s.Prefix+"/slow.html?again", Until(DOMContentLoaded))
}

func TestGotoSameDocument(t *testing.T) {
	s := startServer(t)
	p := openPage(t)
	openAt(t, p, s.Prefix+"/empty.html")
	script[bool](t, p, "window.kept = true")
	for _, part := range []string{"#foo", "#bar", "#bar", "#a%20b", "#é"} { // NA-014
		const limit = 300 * time.Millisecond
		from, took := p.URL(), time.Hour
		for tries := 0; tries < 5 && took > limit; tries++ {
			if tries > 0 { // again from where it came: the same part twice is another case
				openAt(t, p, from)
			}
			took = min(took, quickest(time.Hour, func() {
				if res := openAt(t, p, s.Prefix+"/empty.html"+part); res != nil {
					t.Errorf("%s: got a response", part)
				}
			}))
		}
		if took > limit {
			t.Errorf("%s took %s", part, took)
		}
	}
	equal(t, "same document", script[bool](t, p, "window.kept"), true)
	if !strings.HasSuffix(p.URL(), "#%C3%A9") {
		t.Errorf("URL %s", p.URL())
	}
}

func TestGotoSuperseded(t *testing.T) {
	s := startServer(t)
	s.Handle("/stall.html", testserver.Route{Stall: true})
	p := openPage(t)
	first := make(chan error, 1)
	go func() {
		_, err := p.Goto(testContext(t), s.Prefix+"/stall.html")
		first <- err
	}()
	if err := s.WaitRequest(testContext(t), "/stall.html"); err != nil {
		t.Fatal(err)
	}
	openAt(t, p, s.Prefix+"/one-style.html") // NA-037
	errorHas(t, <-first, "net::ERR_ABORTED")
}

// A goto that ran out of time leaves its navigation running. If that commits while
// the next goto starts, it is not an interruption.
func TestGotoAfterTimeout(t *testing.T) {
	s := startServer(t)
	p := openPage(t)
	for i := range 15 {
		path := fmt.Sprintf("/late%d.html", i)
		s.Handle(path, testserver.Route{Body: "late", Delay: 30 * time.Millisecond})
		ctx, cancel := context.WithTimeout(t.Context(), 25*time.Millisecond)
		_, _ = p.Goto(ctx, s.Prefix+path)
		cancel()
		openAt(t, p, s.Prefix+"/empty.html")
	}
}

// A page starts to navigate just before Goto. The navigation of the page can still
// commit then, and it is not an interruption. Several pages at once make its
// events late enough.
func TestGotoAfterNavigationOfThePage(t *testing.T) {
	s := startServer(t)
	b := launchBrowser(t)
	var group sync.WaitGroup
	for range 8 {
		p := pageOf(t, b)
		group.Go(func() {
			for range 10 {
				_, err := p.Goto(testContext(t), s.Prefix+"/title.html")
				if err == nil {
					err = p.Evaluate(testContext(t), "u => { location.href = u }", nil, s.Prefix+"/empty.html")
				}
				if err == nil {
					_, err = p.Goto(testContext(t), s.Cross+"/title.html")
				}
				if err != nil && strings.Contains(err.Error(), "net::ERR_ABORTED") {
					return // the page's request reached the browser after ours, so it did win
				}
				if err != nil {
					t.Error(err)
				}
			}
		})
	}
	group.Wait()
}

func TestGotoScriptRedirect(t *testing.T) {
	s := startServer(t)
	s.Handle("/first.html", testserver.Route{Body: "<script>location.href = '/title.html'</script><img src=/slow.png>"})
	s.Handle("/slow.png", testserver.Route{Delay: 300 * time.Millisecond})
	p := openPage(t)
	res := openAt(t, p, s.Prefix+"/first.html") // NA-063
	equal(t, "response of the first page", res.URL(), s.Prefix+"/first.html")
	equal(t, "address of the second page", p.URL(), s.Prefix+"/title.html")
}

// NA-062: after window.stop() the load event never comes.
func TestGotoWindowStop(t *testing.T) {
	s := startServer(t)
	s.Handle("/module.js", testserver.Route{Stall: true})
	p := openPage(t)
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	_, err := p.Goto(ctx, s.Prefix+"/window-stop.html")
	errorHas(t, err, `did not reach "load"`)
	openAt(t, p, s.Prefix+"/empty.html")
}

func TestGotoBaseURL(t *testing.T) {
	s := startServer(t)
	p := openPage(t, BaseURL(s.Prefix+"/frames/"))
	openAt(t, p, "/title.html")
	equal(t, "from the root", p.URL(), s.Prefix+"/title.html")
	openAt(t, p, "frame.html")
	equal(t, "relative", p.URL(), s.Prefix+"/frames/frame.html")
	openAt(t, p, strings.TrimPrefix(s.Prefix, "http://")+"/empty.html")
	equal(t, "host only", p.URL(), s.Prefix+"/empty.html")
}

func TestHistory(t *testing.T) {
	s := startServer(t)
	p := openPage(t)
	ctx := testContext(t)
	if res, err := p.GoForward(ctx); res != nil || err != nil {
		t.Errorf("forward without an entry: %v, %v", res, err)
	}
	openAt(t, p, s.Prefix+"/empty.html")
	openAt(t, p, s.Prefix+"/grid.html")
	res, err := p.GoBack(ctx)
	if err != nil || res == nil || !strings.HasSuffix(res.URL(), "/empty.html") {
		t.Fatalf("back: %v, %v", res, err)
	}
	res, err = p.GoForward(ctx)
	if err != nil || res == nil || !strings.HasSuffix(res.URL(), "/grid.html") {
		t.Fatalf("forward: %v, %v", res, err)
	}
	// NA-072: entries of the same document.
	openAt(t, p, s.Prefix+"/empty.html")
	script[any](t, p, "history.pushState({}, '', '/first.html'), history.pushState({}, '', '/second.html'), 0")
	for _, step := range []struct {
		run func(context.Context, ...GotoOption) (*Response, error)
		end string
	}{{p.GoBack, "/first.html"}, {p.GoBack, "/empty.html"}, {p.GoForward, "/first.html"}} {
		if _, err := step.run(ctx); err != nil {
			t.Fatal(err)
		}
		equal(t, "URL", p.URL(), s.Prefix+step.end)
	}
	if _, err := p.Reload(ctx); err == nil {
		equal(t, "URL after reload", p.URL(), s.Prefix+"/first.html")
	}
}

func TestReload(t *testing.T) {
	s := startServer(t)
	p := openPage(t)
	openAt(t, p, s.Prefix+"/empty.html")
	script[int](t, p, "window.mark = 10")
	res, err := p.Reload(testContext(t))
	if err != nil || res == nil || res.Status() != 200 {
		t.Fatalf("%v, %v", res, err)
	}
	equal(t, "mark is gone", script[bool](t, p, "window.mark === undefined"), true)
	// A pushState during the reload is not the reload.
	script[any](t, p, "addEventListener('beforeunload', () => history.pushState({}, '', '#x')), 0")
	if res, err := p.Reload(testContext(t)); err != nil || res == nil {
		t.Fatalf("%v, %v", res, err)
	}
}

func TestBackForwardCacheIsOff(t *testing.T) {
	s := startServer(t)
	p := openPage(t)
	openAt(t, p, s.Prefix+"/cached/bfcached.html") // NA-074
	openAt(t, p, s.Prefix+"/empty.html")
	res, err := p.GoBack(testContext(t))
	if err != nil || res == nil {
		t.Fatalf("%v, %v", res, err)
	}
	equal(t, "persisted", script[bool](t, p, "window.didShow.persisted"), false)
}

func TestWaitForURL(t *testing.T) {
	s := startServer(t)
	p := openPage(t, BaseURL(s.Prefix))
	openAt(t, p, "/empty.html")
	ctx := testContext(t)
	for _, now := range []any{"", "/empty.html", "**/empty.html", Regex{Source: `EMPTY\.html$`, Flags: "i"}, Regex{Source: `(?<=/)empty\.html$`}} {
		if err := p.WaitForURL(ctx, now); err != nil {
			t.Errorf("%v: %v", now, err)
		}
	}
	later := func(js string) { script[any](t, p, "setTimeout(() => {"+js+"}, 50), 0") }
	later("location.href = '/grid.html'")
	if err := p.WaitForURL(ctx, "**/grid.html"); err != nil {
		t.Error(err)
	}
	equal(t, "loaded", script[string](t, p, "document.readyState"), "complete")
	later("history.pushState({}, '', 'wow.html')") // WA-116
	if err := p.WaitForURL(ctx, "**/wow.html"); err != nil {
		t.Error(err)
	}
	later("location.hash = 'part'") // WA-115
	if err := p.WaitForURL(ctx, Regex{Source: "#part$"}); err != nil {
		t.Error(err)
	}
	later("history.pushState({}, '', 'moment.html'); history.pushState({}, '', 'after.html')")
	if err := p.WaitForURL(ctx, "**/moment.html"); err != nil {
		t.Error("an address that lasts a moment:", err)
	}
	later("location.href = '" + closedPort(t) + "'")
	errorHas(t, p.WaitForURL(ctx, "**/never.html"), "**/never.html", "ERR_CONNECTION_REFUSED")

	short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	openAt(t, p, "/empty.html")
	errorHas(t, p.WaitForURL(short, "**/never.html"), "/empty.html", "timed out")
	if err := p.WaitForURL(ctx, 7); !errors.Is(err, ErrInvalid) {
		t.Errorf("a number as pattern: %v", err)
	}
}

func TestWaitForLoadState(t *testing.T) {
	s := startServer(t)
	s.Handle("/stall.css", testserver.Route{Stall: true})
	s.Handle("/slow.html", testserver.Route{Body: "<link rel=stylesheet href=/stall.css>"})
	p := openPage(t)
	openAt(t, p, s.Prefix+"/slow.html", Until(Commit))
	ctx := testContext(t)
	if err := p.WaitForLoadState(ctx, Commit); err != nil {
		t.Error(err)
	}
	if err := p.WaitForLoadState(ctx, DOMContentLoaded); err != nil {
		t.Error(err)
	}
	time.AfterFunc(50*time.Millisecond, func() { s.Release("/stall.css") })
	if err := p.WaitForLoadState(ctx, Load); err != nil {
		t.Error(err)
	}
	if err := p.WaitForLoadState(ctx, "networkidle"); !errors.Is(err, ErrInvalid) {
		t.Errorf("unknown state: %v", err)
	}
	fresh, err := p.Context().NewPage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := fresh.WaitForLoadState(ctx, Load); err != nil {
		t.Error("a new page:", err)
	}
}

func TestSetContent(t *testing.T) {
	s := startServer(t)
	s.Handle("/late.css", testserver.Route{Delay: 200 * time.Millisecond, Header: map[string]string{"Content-Type": "text/css"}, Body: "body { color: rgb(1, 2, 3) }"})
	p := openPage(t)
	content(t, p, "<!doctype html><title>One</title><p>text</p>")
	html, err := p.Content(testContext(t))
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "content", html, "<!DOCTYPE html><html><head><title>One</title></head><body><p>text</p></body></html>")
	content(t, p, "<link rel=stylesheet href='"+s.Prefix+"/late.css'>text")
	equal(t, "style is loaded", script[string](t, p, "getComputedStyle(document.body).color"), "rgb(1, 2, 3)")
	content(t, p, "<script>window.ran = 5</script>")
	equal(t, "script ran", script[int](t, p, "window.ran"), 5)
	content(t, p, "")
	// Scripts of the page cannot confuse it.
	content(t, p, "<script>console.debug = console.log = () => {}; document.write = () => {}</script>")
	content(t, p, "<b>still works</b>")
	equal(t, "text", script[string](t, p, "document.body.textContent"), "still works")
	// The content navigates away.
	content(t, p, "<script>location.href = '"+s.Prefix+"/title.html'</script>")
	if err := p.WaitForURL(testContext(t), "**/title.html"); err != nil {
		t.Error(err)
	}
}

func TestEvaluate(t *testing.T) {
	s := startServer(t)
	p := openPage(t)
	openAt(t, p, s.Prefix+"/empty.html")
	equal(t, "expression", script[int](t, p, "7 * 3"), 21)
	equal(t, "arrow with arguments", script[int](t, p, "(a, b) => a * b.n", 3, map[string]int{"n": 5}), 15)
	equal(t, "zero values arrive", script[string](t, p, "(...a) => JSON.stringify(a)", 0, "", false, nil), `[0,"",false,null]`)
	equal(t, "async function", script[string](t, p, "async function(x) { await 0; return x + '!' }", "a"), "a!")
	equal(t, "named function", script[int](t, p, "function f(x) { return x }", 4), 4)
	equal(t, "promise", script[int](t, p, "Promise.resolve(8)"), 8)
	equal(t, "statements", script[int](t, p, "var q = 2; q + 1"), 3)
	equal(t, "object", script[map[string]int](t, p, "({a: 1})")["a"], 1)
	equal(t, "infinity", script[float64](t, p, "-1/0") < 0, true)
	if v := script[*int](t, p, "undefined"); v != nil {
		t.Errorf("undefined gave %v", *v)
	}
	ctx := testContext(t)
	errorHas(t, p.Evaluate(ctx, "() => { throw new Error('boom') }", nil), "evaluate", "boom")
	errorHas(t, p.Evaluate(ctx, "throw 'text'", nil), "text")
	errorHas(t, p.Evaluate(ctx, "Promise.reject(new TypeError('no'))", nil), "TypeError: no")
	errorHas(t, p.Evaluate(ctx, "a.b.c", nil), "a is not defined")
	errorHas(t, p.Evaluate(ctx, "const o = {}; o.o = o; o", nil), "JSON")
	if err := p.Evaluate(ctx, "x => x", nil, make(chan int)); !errors.Is(err, ErrInvalid) {
		t.Errorf("a channel as argument: %v", err)
	}
	err := p.Evaluate(ctx, "location.href = '/title.html'; new Promise(() => {})", nil)
	if !errors.Is(err, ErrNavigation) {
		t.Errorf("navigation during a script: %v", err)
	}
}

func TestEvaluateUnderPolicy(t *testing.T) {
	s := startServer(t)
	s.Handle("/csp.html", testserver.Route{
		Header: map[string]string{"Content-Security-Policy": "default-src 'none'; script-src 'self'; require-trusted-types-for 'script'", "Content-Type": "text/html"},
		Body:   "<title>csp</title><input>",
	})
	p := openPage(t)
	openAt(t, p, s.Prefix+"/csp.html")
	equal(t, "function", script[int](t, p, "(a) => a + 1", 1), 2)
	if _, err := p.Screenshot(testContext(t)); err != nil {
		t.Error(err)
	}
	// Known: document.write is a script sink, so trusted types refuse the content.
	if err := p.SetContent(testContext(t), "<b>x</b>"); err != nil {
		errorHas(t, err, "TrustedHTML")
	}
}

// contextId numbers are used again in the next renderer process. A stale world
// must fail, never answer from the new page.
func TestStaleWorld(t *testing.T) {
	s := startServer(t)
	p := openPage(t)
	for i := range 6 {
		openAt(t, p, []string{s.Prefix, s.Cross}[i%2]+"/empty.html")
		ctx := testContext(t)
		x, err := p.mainFrame().context(ctx, utilityWorld)
		if err != nil {
			t.Fatal(err)
		}
		h := element(t, p.mainFrame(), "body")
		openAt(t, p, []string{s.Cross, s.Prefix}[i%2]+"/title.html")
		if _, err := x.evaluate(ctx, "location.href", false); !errors.Is(err, errContextLost) {
			t.Errorf("evaluate in a stale world: %v", err)
		}
		if err := h.call(ctx, "function() { return 1 }", nil); !retriable(err) {
			t.Errorf("call on a stale handle: %v", err)
		}
		if _, err := h.adopt(ctx, mainWorld); !retriable(err) {
			t.Errorf("adopt a stale handle: %v", err)
		}
	}
}

func TestBarrier(t *testing.T) {
	s := startServer(t)
	s.Handle("/slow.html", testserver.Route{Body: "slow", Delay: 200 * time.Millisecond})
	s.Handle("/204", testserver.Route{Status: 204, Delay: 100 * time.Millisecond})
	s.Handle("/file", testserver.Route{Header: map[string]string{"Content-Disposition": "attachment; filename=a.txt"}, Body: "x", Delay: 100 * time.Millisecond})
	p := openPage(t)
	link := func(href string) string { return "<a style='display:block;height:50px' href='" + href + "'>go</a>" }
	for _, c := range []struct{ name, html, end string }{
		{"slow page", link("/slow.html"), "/slow.html"}, // AW-001
		{"another site", link(s.Cross + "/slow.html"), s.Cross + "/slow.html"},
		{"form", "<form action=/slow.html><button>go</button></form>", "/slow.html?"},
		{"script", "<button onclick=\"location.href='/slow.html'\">go</button>", "/slow.html"},
		{"no content", link("/204"), "/empty.html"},
		{"download", link("/file"), "/empty.html"},
		{"mail", link("mailto:a@example.com"), "/empty.html"},
		{"unknown protocol", link("saltimbanque-test://x"), "/empty.html"},
		{"hash", link("#x"), "/empty.html#x"},
		{"javascript", link("javascript:void(0)"), "/empty.html"},
		{"refused", link(closedPort(t)), "chrome-error://chromewebdata/"},
		{"bad certificate", link(s.HTTPS + "/empty.html"), "chrome-error://chromewebdata/"}, // AW-013
		{"new tab", "<a target=_blank style='display:block;height:50px' href=/slow.html>go</a>", "/empty.html"},
		{"frame", "<a target=f style='display:block;height:50px' href=/slow.html>go</a><iframe name=f></iframe>", "/empty.html"},
	} {
		t.Run(c.name, func(t *testing.T) {
			openAt(t, p, s.Prefix+"/empty.html")
			script[any](t, p, "html => { document.body.innerHTML = html; return 0 }", c.html)
			start := time.Now()
			pressCSS(t, p, "a, button")
			if d := time.Since(start); d > 3*time.Second {
				t.Errorf("took %s", d)
			}
			if err := p.settle(testContext(t)); err != nil {
				t.Error(err)
			}
			want := c.end
			if strings.HasPrefix(want, "/") {
				want = s.Prefix + want
			}
			if c.name == "refused" || c.name == "bad certificate" {
				eventually(t, "error page", func() bool { return p.URL() == want })
			}
			equal(t, "URL", p.URL(), want)
		})
	}
}

// AW-022: a page that handles the navigation itself with the Navigation API.
func TestBarrierIntercepted(t *testing.T) {
	s := startServer(t)
	s.Handle("/intercept.html", testserver.Route{Header: map[string]string{"Content-Type": "text/html"}, Body: `
		<a id=go href=/other>go</a><div id=status></div>
		<script>navigation.addEventListener('navigate', e => e.intercept({ handler: async () => {
			await new Promise(f => setTimeout(f, 50));
			document.querySelector('#status').textContent = 'intercepted:' + new URL(e.destination.url).pathname;
		} }))</script>`})
	p := openPage(t)
	openAt(t, p, s.Prefix+"/intercept.html")
	pressCSS(t, p, "#go")
	if err := p.settle(testContext(t)); err != nil {
		t.Fatal(err)
	}
	eventually(t, "handler ran", func() bool {
		return script[string](t, p, "document.querySelector('#status').textContent") == "intercepted:/other"
	})
	equal(t, "URL", p.URL(), s.Prefix+"/other")
}

func TestSettle(t *testing.T) {
	s := startServer(t)
	s.Handle("/stall.html", testserver.Route{Body: "hello world", Stall: true})
	p := openPage(t)
	openAt(t, p, s.Prefix+"/one-style.html")
	script[any](t, p, "setTimeout(() => location.href = '/stall.html'), 0")
	if err := s.WaitRequest(testContext(t), "/stall.html"); err != nil {
		t.Fatal(err)
	}
	// The server can have the request before the event about it is here.
	do(t, p.await(testContext(t), func() bool { return p.main.pending != nil }))
	short, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	err := p.settle(short)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "/stall.html") {
		t.Errorf("settle with a stalled navigation: %v", err)
	}
	time.AfterFunc(50*time.Millisecond, func() { s.Release("/stall.html") }) // AW-021
	if err := p.settle(testContext(t)); err != nil {
		t.Fatal(err)
	}
	equal(t, "URL", p.URL(), s.Prefix+"/stall.html")
}

func TestVerdictIsInterrupted(t *testing.T) {
	s := startServer(t)
	s.Handle("/stall.html", testserver.Route{Stall: true})
	p := openPage(t)
	openAt(t, p, s.Prefix+"/empty.html")
	b := p.beginBarrier()
	defer b.end()
	script[any](t, p, "setTimeout(() => location.href = '/stall.html', 30), 0")
	err := b.unlessNavigated(testContext(t), func(ctx context.Context) error {
		return p.mainFrame().eval(ctx, utilityWorld, "new Promise(() => {})", nil)
	})
	if !errors.Is(err, errInterrupted) {
		t.Errorf("got %v", err)
	}
	if err := b.unlessNavigated(testContext(t), func(context.Context) error { return errNoLayout }); !errors.Is(err, errInterrupted) && !errors.Is(err, errNoLayout) {
		t.Errorf("got %v", err)
	}
}

// The browser can drop a navigation that the page asked for, and nothing else comes of it.
func TestDroppedNavigation(t *testing.T) {
	p := openPage(t)
	content(t, p, `<button onclick="this.textContent = 'done'">b</button>`)
	frame := p.main.id
	p.browser.receive(p.id, driver.NavigationRequested{Frame: frame})
	errorHas(t, p.Locator("button").Click(within(t, 200*time.Millisecond)), "a navigation to", "has started")
	p.browser.receive(p.id, driver.NavigationDropped{Frame: frame})
	do(t, p.Locator("button").Click(testContext(t)))
	equal(t, "text", script[string](t, p, "document.querySelector('button').textContent"), "done")
	// One that has a request goes on.
	p.browser.receive(p.id, driver.NavigationRequested{Frame: frame}, driver.RequestStarted{ID: "x", Frame: frame, Navigation: "x", URL: "http://a.example/"}, driver.NavigationDropped{Frame: frame})
	if !p.navigating() {
		t.Error("a navigation with a request was dropped")
	}
}

// A browser that we have not started can ignore a link. The click has done nothing then, and
// says so.
func TestLinkThatTheBrowserIgnores(t *testing.T) {
	p := openPage(t)
	content(t, p, `<button>b</button>`)
	frame := driver.NavigationRequested{Frame: p.main.id}
	for name, act := range map[string]func(context.Context) error{
		"click": func(ctx context.Context) error { return p.Locator("button").Click(ctx) },
		"key":   func(ctx context.Context) error { return p.Locator("button").Press(ctx, "Enter") },
		"keys":  func(ctx context.Context) error { return p.Keyboard().Press(ctx, "Enter") },
	} {
		p.hooks.beforeInput = func() {
			p.hooks.beforeInput = nil
			p.browser.receive(p.id, frame, driver.NavigationDropped{Frame: frame.Frame, Why: "ignored for a test"})
		}
		t.Log(name)
		failsWith(t, act(testContext(t)), ErrNavigation, "ignored for a test")
		do(t, act(testContext(t)))
	}
}

// The same download again and again. The page can be late to know that the one before is over.
func TestSameDownloadAgain(t *testing.T) {
	s := startServer(t)
	s.Handle("/file", testserver.Route{Header: map[string]string{"Content-Disposition": "attachment; filename=a.txt"}, Body: "hello"})
	p := openPage(t, HydrationGrace(0))
	openAt(t, p, s.Prefix+"/empty.html")
	content(t, p, `<a href="/file">get</a>`)
	for range 40 {
		d, err := p.Download(testContext(t), func(ctx context.Context) error { return p.Locator("a").Click(ctx) })
		do(t, err)
		do(t, d.Delete(testContext(t)))
	}
	equal(t, "requests", s.Requests("/file"), 40)
}
