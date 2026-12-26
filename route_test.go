package saltimbanque

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"runtime"
	"strings"
	"testing"
	"time"
)

func route(t *testing.T, to interface {
	Route(context.Context, any, RouteHandler, ...RouteOption) (*Listener, error)
}, pattern any, handler RouteHandler) *Listener {
	t.Helper()
	l, err := to.Route(testContext(t), pattern, handler)
	do(t, err)
	return l
}

const fetchText = "u => fetch(u).then(r => r.text()).catch(e => e.name)"

// An action waits until the navigation of its page is over, and that waits for the route.
func TestRouteHandlerThatWaitsForItsOwnPage(t *testing.T) {
	s := startServer(t)
	p := openPage(t, BaseURL(s.Prefix))
	openAt(t, p, "/title.html")
	tried := make(chan error, 3)
	route(t, p, "**/empty.html", func(ctx context.Context, r *Route) error {
		tried <- p.Locator("body").Click(ctx)
		tried <- Expect(p.Locator("body")).ToBeVisible(ctx)
		err := r.Fulfill(ctx, Reply{ContentType: "text/html", Body: []byte("<title>ours</title>")})
		tried <- ExpectPage(p).ToHaveTitle(ctx, "ours") // now it has decided
		return err
	})
	start := time.Now()
	openAt(t, p, "/empty.html")
	for range 2 {
		err := <-tried
		errorHas(t, err, "this route holds the document that the page waits for: decide about the request first")
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("wrong kind: %v", err)
		}
	}
	do(t, <-tried)
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("it took %s", took)
	}
}

// A handler that fails aborts its request, and the next step that fails tells why.
func TestRouteHandlersThatFail(t *testing.T) {
	s := startServer(t)
	for name, test := range map[string]struct {
		handler RouteHandler
		note    string
	}{
		"an error":    {func(context.Context, *Route) error { return errors.New("no idea") }, "failed: no idea"},
		"no decision": {func(context.Context, *Route) error { return nil }, "call Fulfill, Continue, Fallback or Abort"},
		"no return":   {func(context.Context, *Route) error { runtime.Goexit(); return nil }, errNoReturn.Error()},
		"too slow":    {func(ctx context.Context, _ *Route) error { <-ctx.Done(); return ctx.Err() }, "has not decided within 500ms"},
		"an error and on": {func(ctx context.Context, r *Route) error {
			return errors.Join(r.Fallback(ctx), errors.New("after all"))
		}, "after all"},
	} {
		t.Run(name, func(t *testing.T) {
			p := openPage(t, BaseURL(s.Prefix), Timeouts(500*time.Millisecond, time.Second))
			openAt(t, p, "/empty.html")
			route(t, p, "**/echo", func(context.Context, *Route) error { t.Error("another route was asked"); return nil })
			route(t, p, "**/echo", test.handler)
			equal(t, "what the page gets", script[string](t, p, fetchText, "/echo"), "TypeError")
			var err error
			eventually(t, "the failure is known", func() bool {
				err = p.Locator("#none").Click(within(t, 50*time.Millisecond))
				return strings.Contains(err.Error(), "/echo")
			})
			errorHas(t, err, test.note, `the route "**/echo"`)
		})
	}
}

// Without its last route the browser lets everything go, but not what still has a handler.
func TestLastRouteGoesWhileItDecides(t *testing.T) {
	s := startServer(t)
	p := openPage(t, BaseURL(s.Prefix))
	openAt(t, p, "/empty.html")
	for name, to := range map[string]interface {
		Route(context.Context, any, RouteHandler, ...RouteOption) (*Listener, error)
	}{"page": p, "context": p.Context()} {
		asked, decide := make(chan struct{}), make(chan struct{})
		l := route(t, to, "**/echo?"+name, func(ctx context.Context, r *Route) error {
			close(asked)
			<-decide
			return r.Fulfill(ctx, Reply{Body: []byte("ours")})
		})
		script[any](t, p, "u => { window.got = fetch(u).then(r => r.text()); }", "/echo?"+name)
		<-asked
		l.Stop()
		equal(t, "the server has other requests", strings.Contains(script[string](t, p, fetchText, "/echo?other"), "other"), true)
		if !wants(p).Intercept {
			t.Error("the browser would let the request go")
		}
		close(decide)
		equal(t, "the answer", script[string](t, p, "got"), "ours")
		eventually(t, "the browser is alone again", func() bool { return !wants(p).Intercept })
		equal(t, "a request without a route", strings.Contains(script[string](t, p, fetchText, "/echo?last"), "last"), true)
	}
}

// When the page closes, its handlers get to know, and that is no failure.
func TestRouteOfAClosedPage(t *testing.T) {
	s := startServer(t)
	var log syncBuffer
	b := launchBrowser(t, Logger(slog.New(slog.NewTextHandler(&log, nil))))
	for name, act := range map[string]func(context.Context, *Route) error{
		"continue": func(ctx context.Context, r *Route) error { return r.Continue(ctx) },
		"fulfill":  func(ctx context.Context, r *Route) error { return r.Fulfill(ctx, Reply{}) },
		"abort":    func(ctx context.Context, r *Route) error { return r.Abort(ctx) },
	} {
		p := pageOf(t, b, BaseURL(s.Prefix))
		openAt(t, p, "/empty.html")
		asked, failed := make(chan struct{}), make(chan error, 1)
		route(t, p, "**/echo", func(ctx context.Context, r *Route) error {
			close(asked)
			<-ctx.Done()
			err := act(context.WithoutCancel(ctx), r)
			failed <- err
			return err
		})
		script[any](t, p, "void fetch('/echo')")
		<-asked
		do(t, p.Close())
		if err := <-failed; !errors.Is(err, ErrClosed) {
			t.Errorf("%s: %v", name, err)
		}
		_, err := p.Route(testContext(t), "**", nil)
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("without a handler: %v", err)
		}
		_, err = p.Route(testContext(t), "**", func(context.Context, *Route) error { return nil })
		if !errors.Is(err, ErrClosed) {
			t.Errorf("a route of a page that is gone: %v", err)
		}
	}
	if strings.Contains(log.String(), "/echo") {
		t.Errorf("the log has a failure: %s", log.String())
	}
}

func TestWrongRoutes(t *testing.T) {
	s := startServer(t)
	p := openPage(t, BaseURL(s.Prefix))
	pass := func(ctx context.Context, r *Route) error { return r.Continue(ctx) }
	for _, test := range []struct {
		pattern any
		opts    []RouteOption
		text    string
	}{
		{"**/{a", nil, "without }"},
		{42, nil, "an address pattern is"},
		{RE(`(?=a)b`), nil, "use a func(string) bool"},
		{"**", []RouteOption{Times(0)}, "Times needs a number above 0"},
		{"**", []RouteOption{Times(-1)}, "Times needs a number above 0"},
	} {
		_, err := p.Route(testContext(t), test.pattern, pass, test.opts...)
		errorHas(t, err, test.text)
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("%v: wrong kind: %v", test.pattern, err)
		}
	}
	equal(t, "routes", wants(p).Intercept, false)
}

// A decision that is refused is none: the handler can take another one.
func TestRefusedDecisions(t *testing.T) {
	s := startServer(t)
	p := openPage(t, BaseURL(s.Prefix))
	openAt(t, p, "/empty.html")
	refused := make(chan error, 20)
	route(t, p, "**/echo", func(ctx context.Context, r *Route) error {
		refused <- r.Fulfill(ctx, Reply{Status: 99})
		refused <- r.Fulfill(ctx, Reply{Body: []byte("a"), JSON: 1})
		refused <- r.Fulfill(ctx, Reply{Path: "no/such/file"})
		refused <- r.Fulfill(ctx, Reply{JSON: func() {}})
		refused <- r.Abort(ctx, "nonsense")
		refused <- r.Abort(ctx, "failed", "timedout")
		refused <- r.Continue(ctx, Overrides{URL: "/echo"})
		refused <- r.Fallback(ctx, Overrides{URL: "ftp://127.0.0.1/"})
		refused <- r.Continue(ctx, Overrides{Headers: http.Header{"X-Bad\n": {"1"}}})
		close(refused)
		return r.Fulfill(ctx, Reply{Body: []byte("in the end")})
	})
	equal(t, "the answer", script[string](t, p, fetchText, "/echo"), "in the end")
	n := 0
	for err := range refused {
		if n++; !errors.Is(err, ErrInvalid) {
			t.Errorf("%d: %v", n, err)
		}
	}
	equal(t, "refused", n, 9)
	// What the last handler has passed on, and the browser refuses, must not hang.
	do(t, p.UnrouteAll(testContext(t)))
	route(t, p, "**/echo", func(ctx context.Context, r *Route) error {
		return r.Fallback(ctx, Overrides{Headers: http.Header{"X-Bad\n": {"1"}}})
	})
	equal(t, "changes that the browser refuses", script[string](t, p, fetchText, "/echo"), "TypeError")
}

// A route must not be passed over because a body is long.
func TestRouteOfALongBody(t *testing.T) {
	s := startServer(t)
	p := openPage(t, BaseURL(s.Prefix))
	openAt(t, p, "/empty.html")
	var known, has bool
	route(t, p, "**/echo", func(ctx context.Context, r *Route) error {
		known, has = r.Request().Body() != nil, r.Request().JSON(nil) != nil
		return r.Fulfill(ctx, Reply{Body: []byte("ours")})
	})
	const send = "n => fetch('/echo', {method: 'POST', body: '\\u0001'.repeat(n)}).then(r => r.text())"
	for _, size := range []int{7 << 20, 9 << 20, 20 << 20} {
		equal(t, "the answer", script[string](t, p, send, size), "ours")
		equal(t, "the body is known", known, size <= 8<<20)
		equal(t, "why it is not", has, true)
	}
	equal(t, "requests to the server", s.Requests("/echo"), 0)
}

// The routes of a context decide for its service workers too, and leave them alone after.
func TestRouteOfAServiceWorker(t *testing.T) {
	url := serve(t, map[string]http.HandlerFunc{
		"/sw.js": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/javascript")
			_, _ = w.Write([]byte(`oninstall = () => skipWaiting();
				onactivate = e => e.waitUntil(clients.claim());
				onmessage = e => e.waitUntil(fetch(e.data).then(r => r.text()).then(t => e.source.postMessage(t)))`))
		},
		"/data": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("server")) },
	})
	b := launchBrowser(t)
	c, err := b.NewContext(testContext(t), BaseURL(url))
	do(t, err)
	p, err := c.NewPage(testContext(t))
	do(t, err)
	openAt(t, p, "/")
	script[any](t, p, "navigator.serviceWorker.register('/sw.js').then(() => navigator.serviceWorker.ready).then(() => {})")
	const ask = `() => new Promise(done => {
		navigator.serviceWorker.onmessage = e => done(e.data);
		navigator.serviceWorker.ready.then(r => r.active.postMessage('/data'));
	})`
	equal(t, "without a route", script[string](t, p, ask), "server")
	of := make(chan *Page, 9)
	for range 3 {
		l := route(t, c, "**/data", func(ctx context.Context, r *Route) error {
			of <- r.Request().Page()
			return r.Fulfill(ctx, Reply{Body: []byte("ours")})
		})
		route(t, p, "**/data", func(context.Context, *Route) error { t.Error("the route of the page was asked"); return nil })
		equal(t, "with a route", script[string](t, p, ask), "ours")
		equal(t, "the page of the request", <-of, nil)
		l.Stop()
		do(t, p.UnrouteAll(testContext(t)))
		equal(t, "after the route", script[string](t, p, ask), "server")
	}
}
