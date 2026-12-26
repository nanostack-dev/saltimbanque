package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

// socketPage opens the page whose function open connects and writes down what happens.
func socketPage(t *testing.T, b *Browser, s *testserver.Server) *Page {
	t.Helper()
	p := pageOf(t, b)
	openAt(t, p, s.Prefix+"/sockets.html")
	return p
}

func logOf(t *testing.T, p *Page) string {
	t.Helper()
	return strings.Join(script[[]string](t, p, "() => log.map(String)"), ", ")
}

// The server greets at once, and closes at once when it is told to.
func TestFirstMessagesOfAWebSocket(t *testing.T) {
	s := startServer(t)
	p := socketPage(t, launchBrowser(t), s)
	var heard notes
	p.OnWebSocket(func(ws *WebSocket) {
		runtime.Gosched()
		if err := p.Evaluate(testContext(t), "1", nil); err != nil {
			t.Error(err)
		}
		ws.OnReceived(func(m WebSocketMessage) { heard.add(m.Text()) })
		ws.OnClose(func(ws *WebSocket) { heard.add(fmt.Sprint(ws.Closed())) })
	})
	for range 5 {
		heard = notes{}
		script[any](t, p, `() => { open('/ws'); ws.onopen = () => { for (let i = 0; i < 5; i++) ws.send('n' + i); ws.send('close 1000'); } }`)
		eventually(t, "the close", func() bool { return slices.Contains(heard.all(), "true") })
		equal(t, "messages", strings.Join(heard.all(), " "), "incoming n0 n1 n2 n3 n4 true")
	}
}

func TestWebSocketsOfAPopup(t *testing.T) {
	s := startServer(t)
	// The browser of a busy computer loses some connections that a new document opens at once.
	s.Handle("/early.html", testserver.Route{Header: htmlHeader, Body: `<script>(function connect() { new WebSocket('/ws').onerror = connect; })()</script>`})
	p := pageOf(t, launchBrowser(t))
	openAt(t, p, s.Prefix+"/empty.html")
	var heard notes
	p.OnPopup(func(popup *Page) {
		popup.OnWebSocket(func(ws *WebSocket) {
			ws.OnReceived(func(m WebSocketMessage) { heard.add(m.Text()) })
			ws.OnError(func(string) { heard.add("lost") })
			ws.OnClose(func(*WebSocket) { heard.add("close") })
		})
	})
	script[any](t, p, "() => { window.child = window.open('/early.html') }")
	last := func() string { return strings.Join(heard.all(), " ") }
	eventually(t, "the greeting", func() bool { return strings.HasSuffix(last(), "incoming") })
	script[any](t, p, "() => { child.close() }")
	eventually(t, "the close", func() bool { return strings.ReplaceAll(last(), "lost close ", "") == "incoming close" })
}

// Nothing is decoded that nobody has asked for.
func TestWebSocketsAreWatchedOnlyWhenHeard(t *testing.T) {
	s := startServer(t)
	p := socketPage(t, launchBrowser(t), s)
	watched := func() (events, messages bool) {
		p.browser.mu.Lock()
		defer p.browser.mu.Unlock()
		w := p.wanted()
		return w.Sockets, w.SocketMessages
	}
	want := func(what string, events, messages bool) {
		t.Helper()
		eventually(t, what, func() bool {
			e, m := watched()
			return e == events && m == messages
		})
	}
	want("without a function", false, false)
	var ws *WebSocket
	met := make(chan struct{})
	l := p.OnWebSocket(func(s *WebSocket) { ws = s; close(met) })
	want("with OnWebSocket", true, false)
	script[any](t, p, "() => open('/ws')")
	<-met
	want("after its function", true, false)
	l.Stop()
	want("while it is open", true, false)
	on := ws.OnReceived(func(WebSocketMessage) {})
	want("with OnReceived", true, true)
	on.Stop()
	want("after Stop", true, false)
	script[any](t, p, "() => ws.close()")
	want("after the end", false, false)
	equal(t, "closed", ws.Closed(), true)
}

func TestWebSocketsOfFrames(t *testing.T) {
	s := startServer(t)
	for _, args := range [][]string{nil, {"--site-per-process"}} {
		p := pageOf(t, launchBrowser(t, WithChromium(ChromiumOptions{Args: args})))
		openAt(t, p, s.Prefix+"/empty.html")
		var heard notes
		p.OnWebSocket(func(ws *WebSocket) {
			heard.add("open")
			ws.OnClose(func(*WebSocket) { heard.add("close") })
		})
		for _, leave := range []string{"location.href = '/title.html'", "parent.postMessage('remove', '*')"} {
			heard = notes{}
			script[any](t, p, `url => {
				const f = document.createElement('iframe');
				f.src = url;
				onmessage = () => f.remove();
				document.body.append(f);
			}`, s.Cross+"/sockets.html")
			f := p.FrameLocator("iframe")
			if err := f.Locator("html").Evaluate(testContext(t), "() => { open('/ws') }", nil); err != nil {
				t.Fatal(err)
			}
			eventually(t, "a connection", func() bool { return slices.Equal(heard.all(), []string{"open"}) })
			if err := f.Locator("html").Evaluate(testContext(t), "() => { "+leave+" }", nil); err != nil && !errors.Is(err, ErrClosed) {
				t.Log(err) // the document can be gone before the answer
			}
			eventually(t, "the end with "+leave, func() bool { return slices.Equal(heard.all(), []string{"open", "close"}) })
			script[any](t, p, "() => { document.querySelector('iframe')?.remove() }")
		}
	}
}

// A worker can be in an iframe of another site, or inside of another worker. Its connections
// are those of the page all the same, and end with the worker.
func TestWebSocketsOfWorkers(t *testing.T) {
	s := startServer(t)
	connect := "const ws = new WebSocket('ws" + strings.TrimPrefix(s.Prefix, "http") + "/ws'); ws.addEventListener('message', () => ws.send(name), { once: true })"
	s.Handle("/worker.js", testserver.Route{Header: map[string]string{"Content-Type": "text/javascript"}, Body: connect + "; if (name === 'outer') new Worker('/worker.js', { name: 'inner' })"})
	s.Handle("/worker.html", testserver.Route{Header: htmlHeader, Body: "<script>window.w = new Worker('/worker.js', { name: 'outer' })</script>"})
	s.Handle("/around.html", testserver.Route{Header: htmlHeader, Body: "<iframe src=" + s.Cross + "/worker.html></iframe>"})
	b := launchBrowser(t)
	for _, path := range []string{"/worker.html", "/around.html"} {
		p := pageOf(t, b)
		var heard notes
		p.OnWebSocket(func(ws *WebSocket) {
			ws.OnSent(func(m WebSocketMessage) { heard.add(m.Text()) })
			ws.OnClose(func(*WebSocket) { heard.add("close") })
		})
		openAt(t, p, s.Prefix+path)
		eventually(t, "the messages", func() bool { return len(heard.all()) == 2 })
		do(t, p.Frames()[len(p.Frames())-1].Evaluate(testContext(t), "() => w.terminate()", nil))
		eventually(t, "the end", func() bool { return len(heard.all()) == 4 })
		got := heard.all()
		slices.Sort(got)
		equal(t, path, strings.Join(got, " "), "close close inner outer")
	}
}

func TestConnectToServerTwice(t *testing.T) {
	s := startServer(t)
	p := socketPage(t, launchBrowser(t), s)
	same := make(chan bool, 1)
	if _, err := p.RouteWebSocket(testContext(t), "**/ws", func(r *WebSocketRoute) {
		server := r.ConnectToServer()
		same <- server == r.ConnectToServer() && server == server.ConnectToServer()
	}); err != nil {
		t.Fatal(err)
	}
	script[any](t, p, "() => open('/ws')")
	equal(t, "the same side", <-same, true)
	eventually(t, "one connection", func() bool { return logOf(t, p) == "open, incoming" })
}

// After Stop, the pages that have our script talk to the server as if nothing had happened.
func TestStopOfAWebSocketRoute(t *testing.T) {
	s := startServer(t)
	b := launchBrowser(t)
	p := socketPage(t, b, s)
	ctx := testContext(t)
	refuse := func(r *WebSocketRoute) { r.Close(3000, "mock") }
	var routes []*Listener
	for range 2 {
		l, err := p.RouteWebSocket(ctx, "**/ws", refuse)
		if err != nil {
			t.Fatal(err)
		}
		routes = append(routes, l)
	}
	of, err := p.Context().RouteWebSocket(ctx, "**/ws", refuse)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range append(routes, of) {
		script[any](t, p, "() => open('/ws')")
		eventually(t, "the mock", func() bool { return logOf(t, p) == "close 3000 mock true" })
		l.Stop()
		l.Stop()
	}
	for range 2 {
		script[any](t, p, "() => open('/ws')")
		eventually(t, "the server", func() bool { return logOf(t, p) == "open, incoming" })
		openAt(t, p, s.Prefix+"/sockets.html")
	}
	equal(t, "native", script[string](t, p, "() => Function.prototype.toString.call(WebSocket)"), "function WebSocket() { [native code] }")
	b.mu.Lock()
	defer b.mu.Unlock()
	equal(t, "scripts", len(p.scripts.list)+len(p.context.scripts.list), 0)
	equal(t, "connections", len(p.sockets.routed), 0)
}

// Functions of Expose and routes share the way to Go, whichever comes first.
func TestWebSocketRouteBesideExpose(t *testing.T) {
	s := startServer(t)
	b := launchBrowser(t)
	add := []func(p *Page) error{
		func(p *Page) error {
			_, err := p.Expose(testContext(t), "double", func(_ context.Context, call *Call) (any, error) {
				var n int
				err := call.Arg(0, &n)
				return 2 * n, err
			})
			return err
		},
		func(p *Page) error {
			_, err := p.RouteWebSocket(testContext(t), "**/ws", func(r *WebSocketRoute) { r.SendText("mock") })
			return err
		},
	}
	for range 2 {
		p := pageOf(t, b)
		for _, a := range add {
			if err := a(p); err != nil {
				t.Fatal(err)
			}
		}
		openAt(t, p, s.Prefix+"/sockets.html")
		script[any](t, p, "() => open('/ws')")
		eventually(t, "the mock", func() bool { return logOf(t, p) == "open, mock" })
		equal(t, "the function", script[int](t, p, "() => double(21)"), 42)
		slices.Reverse(add)
	}
}

// A handler may end its goroutine, as t.Fatal does. The connection goes on.
func TestWebSocketRouteWhoseFunctionsEnd(t *testing.T) {
	s := startServer(t)
	p := socketPage(t, launchBrowser(t), s)
	if _, err := p.RouteWebSocket(testContext(t), "**/ws", func(r *WebSocketRoute) {
		r.HandleMessage(func(m WebSocketMessage) {
			r.SendText("got " + m.Text())
			runtime.Goexit()
		})
		runtime.Goexit()
	}); err != nil {
		t.Fatal(err)
	}
	script[any](t, p, "() => { open('/ws'); ws.onopen = () => { ws.send('a'); ws.send('b'); } }")
	eventually(t, "both answers", func() bool { return logOf(t, p) == "open, got a, got b" })
}

// The route decides about messages, so none may be lost: a connection with too many ends.
func TestWebSocketRouteThatIsTooSlow(t *testing.T) {
	if raceEnabled {
		t.Skip("72 MB take up to half a minute with the race detector")
	}
	s := startServer(t)
	p := socketPage(t, launchBrowser(t), s)
	hold := make(chan struct{})
	if _, err := p.RouteWebSocket(testContext(t), "**/ws", func(r *WebSocketRoute) {
		r.HandleMessage(func(WebSocketMessage) { <-hold })
	}); err != nil {
		t.Fatal(err)
	}
	script[any](t, p, "() => { open('/ws'); ws.onopen = () => { const m = 'x'.repeat(4 << 20); for (let i = 0; i < 18; i++) ws.send(m); } }")
	var routed *routedSocket
	eventually(t, "the limit", func() bool {
		p.browser.mu.Lock()
		defer p.browser.mu.Unlock()
		for _, routed = range p.sockets.routed {
			routed.mu.Lock()
			defer routed.mu.Unlock()
			return routed.flooded
		}
		return false
	})
	close(hold)
	eventually(t, "the end", func() bool { return logOf(t, p) == "open, close 1009  true" })
	eventually(t, "a remark", func() bool {
		p.browser.mu.Lock()
		defer p.browser.mu.Unlock()
		return strings.Contains(p.remarks, "its route has not taken 64 MB of messages")
	})
}

func TestWebSocketRouteIsWrong(t *testing.T) {
	p := pageOf(t, launchBrowser(t))
	for _, wrong := range []func() (*Listener, error){
		func() (*Listener, error) { return p.RouteWebSocket(testContext(t), "/ws", nil) },
		func() (*Listener, error) { return p.RouteWebSocket(testContext(t), 5, func(*WebSocketRoute) {}) },
		func() (*Listener, error) {
			return p.RouteWebSocket(testContext(t), "**/*.{a", func(*WebSocketRoute) {})
		},
	} {
		if l, err := wrong(); !errors.Is(err, ErrInvalid) || l != nil {
			t.Errorf("got %v and %v", l, err)
		}
	}
}
