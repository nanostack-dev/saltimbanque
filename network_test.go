package saltimbanque

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

// serve starts a server with functions for its paths.
func serve(t *testing.T, paths map[string]http.HandlerFunc) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/{$}", func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("Content-Type", "text/html") })
	for path, fn := range paths {
		mux.HandleFunc(path, fn)
	}
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s.URL
}

// asked returns the request that a script makes.
func asked(t *testing.T, p *Page, js string) *Request {
	t.Helper()
	q, err := p.WaitForRequest(testContext(t), "", soon(p, js))
	do(t, err)
	return q
}

func bodyOf(t *testing.T, r *Response) string {
	t.Helper()
	text, err := r.Text(testContext(t))
	do(t, err)
	return text
}

// wants returns what the page tells its driver now.
func wants(p *Page) driver.Watch {
	p.browser.mu.Lock()
	defer p.browser.mu.Unlock()
	return p.wanted()
}

func TestWaitForResponse(t *testing.T) {
	s := startServer(t)
	p := openPage(t, BaseURL(s.Prefix))
	openAt(t, p, "/empty.html")
	for name, match := range map[string]any{
		"glob":               "/title.html",
		"regular expression": Regex{Source: `title\.html$`},
		"look ahead":         Regex{Source: `title(?=\.html$)`}, // runs in the page
		"address":            func(url string) bool { return strings.HasSuffix(url, "/title.html") },
		"response":           func(r *Response) bool { return r.Request().ResourceType() == "fetch" && r.OK() },
	} {
		t.Run(name, func(t *testing.T) {
			r, err := p.WaitForResponse(testContext(t), match, soon(p, "fetch('/none'); fetch('/title.html').then(r => r.text())"))
			do(t, err)
			equal(t, "address", r.URL(), s.Prefix+"/title.html")
			equal(t, "content", strings.Contains(bodyOf(t, r), "Woof-Woof"), true)
		})
	}
	eventually(t, "nothing is watched any more", func() bool { return wants(p) == driver.Watch{} })

	short := within(t, 200*time.Millisecond)
	_, err := p.WaitForResponse(short, "/title.html", nil)
	failsWith(t, err, ErrExpectation, "wait for a response /title.html", "no such response came", "timed out")
	_, err = p.WaitForRequest(within(t, 200*time.Millisecond), func(*Request) bool { return false }, nil)
	failsWith(t, err, ErrExpectation, "wait for a request: no such request came")
	_, err = p.WaitForRequest(testContext(t), func(*Response) bool { return true }, nil)
	failsWith(t, err, ErrInvalid, "a request is found by an address pattern or a func(*saltimbanque.Request) bool, not by func(*saltimbanque.Response) bool")
	_, err = p.WaitForRequest(testContext(t), nil, nil)
	failsWith(t, err, ErrInvalid)
	own := errors.New("own error")
	if _, err = p.WaitForRequest(testContext(t), "", func(context.Context) error { return own }); !errors.Is(err, own) {
		t.Errorf("got %v", err)
	}
	_, err = p.WaitForRequest(testContext(t), "/never", func(context.Context) error { return p.Close() })
	failsWith(t, err, ErrClosed)
}

func TestFunctionAsAddressPattern(t *testing.T) {
	s := startServer(t)
	p := openPage(t)
	openAt(t, p, s.Prefix+"/title.html")
	ends := func(url string) bool { return strings.HasSuffix(url, "/title.html") }
	do(t, p.WaitForURL(testContext(t), ends))
	do(t, ExpectPage(p).ToHaveURL(testContext(t), ends))
	failsWith(t, p.WaitForURL(within(t, 200*time.Millisecond), func(string) bool { return false }), ErrNavigation)
}

// Content that somebody waits for is there at any later time. Nobody else pays for it.
func TestContentOfResponses(t *testing.T) {
	s := startServer(t)
	s.Handle("/stream", testserver.Route{Endless: true, Body: "hello"})
	p := openPage(t)
	ctx := testContext(t)

	plain := openAt(t, p, s.Prefix+"/title.html")
	_, err := plain.Body(ctx)
	errorHas(t, err, "read the body of "+s.Prefix+"/title.html", "nobody asked for the content before the answer came; use WaitForResponse, KeepBody or KeepBodies")
	for _, address := range []string{s.Prefix, s.Cross, s.Cross} {
		kept := openAt(t, p, address+"/title.html", KeepBody())
		openAt(t, p, s.Prefix+"/empty.html")
		equal(t, "a document", strings.Contains(bodyOf(t, kept), "Woof-Woof"), true)
	}
	back, err := p.GoBack(ctx, KeepBody())
	do(t, err)
	equal(t, "an earlier document", strings.Contains(bodyOf(t, back), "Woof-Woof"), true)
	equal(t, "leases", wants(p).Bodies, int64(0))

	// One that never ends holds the wait of nobody, but the browser keeps what it may need.
	stream, err := p.WaitForResponse(ctx, "**/stream", soon(p, "fetch('/stream')"))
	do(t, err)
	equal(t, "a stream needs the buffers", wants(p).Bodies, int64(bodyLimit))
	_, err = stream.Body(within(t, 100*time.Millisecond))
	errorHas(t, err, "the answer has not ended", "timed out")
	openAt(t, p, s.Prefix+"/empty.html")
	_, err = stream.Body(ctx)
	errorHas(t, err, "the transfer broke")
	equal(t, "the stream has ended", wants(p).Bodies, int64(0))

	var texts notes
	l := p.OnResponse(func(r *Response) {
		text, err := r.Text(ctx)
		if err != nil {
			text = err.Error()
		}
		texts.add(strings.TrimSpace(text))
	})
	equal(t, "for functions", wants(p), driver.Watch{Requests: true, Bodies: bodyLimit})
	r, err := p.WaitForResponse(ctx, "", soon(p, "fetch('/file-to-upload.txt').then(r => r.text())"))
	do(t, err)
	do(t, r.Finished(ctx))
	eventually(t, "the function has the content", func() bool { return texts.text() == "contents of the file" })
	l.Stop()
	equal(t, "after Stop", wants(p), driver.Watch{})
	do(t, p.Close())
	equal(t, "after the page", bodyOf(t, r), "contents of the file")
}

// heldContent is content that a test gives when it wants to.
type heldContent struct{ asked chan func([]byte, error) }

func (c heldContent) Read(done func([]byte, error)) { c.asked <- done }

// A function that listens can read a body just before WaitForResponse asks for a copy of it. The
// copy that comes later does not touch what the function has got.
func TestCopyOfABodyThatIsRead(t *testing.T) {
	s := startServer(t)
	p := openPage(t, History())
	r := openAt(t, p, s.Prefix+"/title.html")
	do(t, r.Finished(testContext(t)))
	c := heldContent{asked: make(chan func([]byte, error), 2)}
	r.content = c
	first := make(chan []byte)
	go func() {
		body, err := r.Body(testContext(t))
		if err != nil {
			t.Error(err)
		}
		first <- body
	}()
	answer := <-c.asked
	p.browser.mu.Lock()
	r.keep()
	p.browser.mu.Unlock()
	copied := <-c.asked
	go answer([]byte("one"), nil)
	body := <-first
	copied([]byte("one"), nil)
	again, err := r.Body(testContext(t))
	do(t, err)
	if string(body) != "one" || &body[0] != &again[0] {
		t.Errorf("the body was replaced: %q, %q", body, again)
	}
}

// endingContext calls at when somebody asks why it has ended.
type endingContext struct {
	context.Context
	over chan struct{}
	at   func()
}

func (c endingContext) Done() <-chan struct{} { return c.over }

func (c endingContext) Err() error {
	if !isClosed(c.over) {
		return nil
	}
	c.at()
	return context.Canceled
}

// The answer can come while Response gives up. It is not there then, beside the error.
func TestResponseThatComesAtTheLimit(t *testing.T) {
	p := openPage(t)
	r := &Request{context: p.context, page: p}
	r.asked.Store(&question{url: "http://a.test/"})
	mu := &p.browser.mu
	ctx := endingContext{Context: t.Context(), over: make(chan struct{}), at: func() {
		mu.Lock()
		defer mu.Unlock()
		r.response = &Response{request: r}
	}}
	go func() {
		defer close(ctx.over)
		for waits := false; !waits; time.Sleep(time.Millisecond) {
			mu.Lock()
			waits = r.changed != nil
			mu.Unlock()
		}
	}()
	got, err := r.Response(ctx)
	failsWith(t, err, context.Canceled, "wait for the response of")
	if got != nil {
		t.Error("there is an answer beside the error")
	}
}

func TestKeepBodies(t *testing.T) {
	s := startServer(t)
	s.Handle("/large", testserver.Route{Body: strings.Repeat("x", 3000)})
	p := openPage(t, KeepBodies(2000), History())
	first := openAt(t, p, s.Prefix+"/title.html")
	equal(t, "a document", strings.Contains(bodyOf(t, first), "Woof-Woof"), true)
	script[any](t, p, "() => fetch('/large').then(r => r.text()).then(() => null)")
	all, err := p.Requests()
	do(t, err)
	equal(t, "requests", len(all), 2)
	large, err := all[1].Response(testContext(t))
	do(t, err)
	_, err = large.Body(testContext(t))
	errorHas(t, err, "larger than what the browser keeps", "KeepBodies with more bytes")
	script[any](t, p, "() => fetch('/title.html').then(r => r.text()).then(() => null)")
	all, err = p.Requests()
	do(t, err)
	openAt(t, p, s.Prefix+"/empty.html")
	_, err = all[2].ResponseNow().Body(testContext(t))
	errorHas(t, err, "the page has left; read the body before")
	equal(t, "read before", strings.Contains(bodyOf(t, first), "Woof-Woof"), true)

	_, err = p.browser.NewContext(testContext(t), KeepBodies(-1))
	failsWith(t, err, ErrInvalid, "KeepBodies of -1 bytes")
	_, err = openPage(t).Requests()
	failsWith(t, err, ErrInvalid, "without the option History")
}

// What the browser reports is what the server has seen and sent.
func TestHeadersOnTheWire(t *testing.T) {
	var seen http.Header
	address := serve(t, map[string]http.HandlerFunc{
		"/headers": func(w http.ResponseWriter, r *http.Request) {
			seen = r.Header.Clone()
			w.Header()["Name-A"] = []string{"v1", "v2, v3"}
			http.SetCookie(w, &http.Cookie{Name: "a", Value: "1"})
			http.SetCookie(w, &http.Cookie{Name: "b", Value: "2"})
		},
	})
	p := openPage(t)
	openAt(t, p, address)
	do(t, p.Evaluate(testContext(t), "document.cookie = 'c=3'", nil))
	r, err := p.WaitForResponse(testContext(t), "**/headers", soon(p, "fetch('/headers', {method: 'POST', body: 'x', headers: {'X-One': 'one'}})"))
	do(t, err)
	sent, err := r.Request().AllHeaders(testContext(t))
	do(t, err)
	for name := range seen {
		equal(t, name, strings.Join(sent.Values(name), "|"), strings.Join(seen.Values(name), "|"))
	}
	equal(t, "the cookie", sent.Get("Cookie"), "c=3")
	equal(t, "a cookie that scripts cannot see", r.Request().Headers().Get("Cookie"), "")
	got, err := r.AllHeaders(testContext(t))
	do(t, err)
	equal(t, "several values", strings.Join(got.Values("Name-A"), "|"), "v1|v2, v3")
	equal(t, "several cookies", strings.Join(got.Values("Set-Cookie"), "|"), "a=1|b=2")
	equal(t, "cookies that scripts cannot see", r.Headers().Get("Set-Cookie"), "")
	r.Headers().Set("Name-A", "changed")
	equal(t, "a copy", r.Headers().Get("Name-A") == "changed", false)
}

func TestCompressedContent(t *testing.T) {
	var packed bytes.Buffer
	z := gzip.NewWriter(&packed)
	_, _ = io.WriteString(z, strings.Repeat("text ", 1000))
	do(t, z.Close())
	address := serve(t, map[string]http.HandlerFunc{"/packed": func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write(packed.Bytes())
	}})
	r := openAt(t, openPage(t), address+"/packed", KeepBody())
	equal(t, "content", bodyOf(t, r), strings.Repeat("text ", 1000))
	sizes, err := r.Request().Sizes(testContext(t))
	do(t, err)
	equal(t, "bytes on the wire", sizes.ResponseBody, int64(packed.Len()))
}

func TestSecureResponse(t *testing.T) {
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("Content-Type", "text/html") }))
	s.EnableHTTP2 = true
	s.Config.ErrorLog = log.New(io.Discard, "", 0) // the browser tries again without a check
	s.StartTLS()
	defer s.Close()
	r := openAt(t, openPage(t, IgnoreHTTPSErrors()), s.URL)
	ctx := testContext(t)
	version, err := r.HTTPVersion(ctx)
	do(t, err)
	equal(t, "version", version, "HTTP/2.0")
	server, err := r.RemoteAddr(ctx)
	do(t, err)
	equal(t, "server", server, s.Listener.Addr().String())
	info, err := r.TLS(ctx)
	do(t, err)
	if info == nil || !strings.HasPrefix(info.Protocol, "TLS") || !info.ValidFrom.Equal(s.Certificate().NotBefore) || !info.ValidTo.Equal(s.Certificate().NotAfter) {
		t.Errorf("certificate: %+v", info)
	}
	if timing := r.Request().Timing(); timing.TLSStart < timing.ConnectStart || timing.ConnectEnd < timing.TLSStart || time.Since(timing.Start) > time.Minute {
		t.Errorf("timing: %+v", timing)
	}

	plain := openAt(t, openPage(t), serve(t, nil))
	info, err = plain.TLS(ctx)
	do(t, err)
	if info != nil {
		t.Errorf("a certificate without TLS: %+v", info)
	}
}

func TestBodyOfARequest(t *testing.T) {
	s := startServer(t)
	p := openPage(t)
	openAt(t, p, s.Prefix+"/empty.html")
	var sent struct{ A int }
	q := asked(t, p, `fetch('/post', {method: 'POST', body: '{"a": 1}'})`)
	do(t, q.JSON(&sent))
	equal(t, "value", sent.A, 1)
	errorHas(t, asked(t, p, "fetch('/post')").JSON(&sent), "read the body of "+s.Prefix+"/post", "it has none")
	errorHas(t, asked(t, p, "fetch('/post', {method: 'POST', body: '<no>'})").JSON(&sent), "it is no JSON")
	for _, body := range []string{"new File(['a'], 'a.txt')", "'x'.repeat(13 << 20)"} {
		q := asked(t, p, "fetch('/post', {method: 'POST', body: "+body+"})")
		if q.Body() != nil {
			t.Errorf("%s: %d bytes", body, len(q.Body()))
		}
		errorHas(t, q.JSON(&sent), "it is a file, or larger than 8 MiB")
	}
}

// The browser writes a body twice into its event, with up to 6 bytes for each. It sends none
// when nobody listens.
func TestLargeBodyOfARequest(t *testing.T) {
	url := serve(t, map[string]http.HandlerFunc{"/up": func(_ http.ResponseWriter, r *http.Request) { _, _ = io.Copy(io.Discard, r.Body) }})
	var size atomic.Int64
	p := pageOf(t, launchBrowser(t, logLargest("cdp event", &size)))
	openAt(t, p, url)
	const limit = 8 << 20
	send := func(body string) func(context.Context) error {
		return func(ctx context.Context) error {
			return p.Evaluate(ctx, "() => fetch('/up', { method: 'POST', body: "+body+" })", nil)
		}
	}
	for body, want := range map[string]int{
		"new Uint8Array(8 * 2 ** 20 - 1)": limit - 1, "'x'.repeat(8 * 2 ** 20 - 1)": limit - 1, "'x'.repeat(8 * 2 ** 20 + 1)": 0,
	} {
		q, err := p.WaitForRequest(testContext(t), "**/up", send(body))
		do(t, err)
		equal(t, body, len(q.Body()), want)
	}
	size.Store(0)
	do(t, send("new Uint8Array(1e6)")(testContext(t)))
	if n := size.Load(); n > 100_000 {
		t.Errorf("a message of %d bytes, although nobody listens", n)
	}
}

// A worker that computes answers no command. Nothing waits for it.
func TestWaitBesideABusyWorker(t *testing.T) {
	s := startServer(t)
	p := openPage(t)
	openAt(t, p, s.Prefix+"/empty.html")
	script[any](t, p, "() => new Promise(done => { new Worker(URL.createObjectURL(new Blob(['postMessage(1); while (true);']))).onmessage = () => done() })")
	r, err := p.WaitForResponse(within(t, 10*time.Second), "**/title.html", soon(p, "fetch('/title.html').then(r => r.text())"))
	do(t, err)
	equal(t, "content", strings.Contains(bodyOf(t, r), "Woof-Woof"), true)
	_, err = p.Goto(within(t, 10*time.Second), s.Prefix+"/title.html", KeepBody())
	do(t, err)
}

// What a wait or a function has got goes on when nobody listens any more.
func TestRequestAfterTheWait(t *testing.T) {
	release := make(chan struct{})
	url := serve(t, map[string]http.HandlerFunc{
		"/slow": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.RawQuery == "stream" {
				_, _ = io.WriteString(w, "head ")
				w.(http.Flusher).Flush()
			}
			select {
			case <-release:
			case <-r.Context().Done():
			}
			_, _ = io.WriteString(w, "tail")
		},
		"/sw.js": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/javascript")
			_, _ = io.WriteString(w, "onmessage = e => { fetch(e.data).then(r => r.text()) }")
		},
	})
	p := openPage(t)
	openAt(t, p, url)
	do(t, p.Evaluate(testContext(t), `() => {
		window.worker = new Worker('/sw.js');
		return navigator.serviceWorker.register('/sw.js').then(() => navigator.serviceWorker.ready).then(r => { window.serviceWorker = r.active });
	}`, nil))
	ask := func(who, path string) func(context.Context) error {
		return func(ctx context.Context) error {
			return p.Evaluate(ctx, "path => { "+who+".postMessage(path) }", nil, path)
		}
	}
	byWorker, err := p.WaitForRequest(testContext(t), "**/slow", ask("worker", "/slow"))
	do(t, err)
	stream, err := p.WaitForResponse(testContext(t), "**/slow?stream", ask("worker", "/slow?stream"))
	do(t, err)
	byServiceWorker, err := Next(testContext(t), p.Context().OnRequest, ask("serviceWorker", "/slow"), func(q *Request) bool { return q.Page() == nil })
	do(t, err)
	close(release)
	for name, q := range map[string]*Request{"worker": byWorker, "service worker": byServiceWorker} {
		r, err := q.Response(testContext(t))
		do(t, err)
		if r == nil {
			t.Fatalf("%s: no response, but %q", name, q.Failure())
		}
		do(t, r.Finished(testContext(t)))
	}
	equal(t, "content", bodyOf(t, stream), "head tail")
}

// The end of a page or a context ends what waits for a request.
func TestRequestsOfAClosedPage(t *testing.T) {
	s := startServer(t)
	s.Handle("/slow", testserver.Route{Stall: true})
	b := launchBrowser(t)
	for name, end := range map[string]func(*Page) error{
		"page":    func(p *Page) error { return p.Close() },
		"context": func(p *Page) error { return p.Context().Close() },
	} {
		p := pageOf(t, b)
		openAt(t, p, s.Prefix+"/empty.html")
		p.Context().AddSecrets("hidden-word")
		q := asked(t, p, "fetch('/slow?hidden-word')")
		failed := make(chan error, 1)
		go func() {
			_, err := q.Response(testContext(t))
			failed <- err
		}()
		do(t, end(p))
		err := <-failed
		failsWith(t, err, ErrClosed, "wait for the response of "+s.Prefix+"/slow?")
		if strings.Contains(err.Error(), "hidden-word") {
			t.Errorf("%s: a secret in %v", name, err)
		}
		_, err = q.AllHeaders(testContext(t))
		failsWith(t, err, ErrClosed)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	equal(t, "requests that the browser still knows", len(b.traffic), 0)
}

// The requests of a service worker have no page. Their functions run before those that hear
// of the end of the context.
func TestRequestsOfAServiceWorker(t *testing.T) {
	s := startServer(t)
	s.Handle("/sw.js", testserver.Route{Header: map[string]string{"Content-Type": "text/javascript"}, Body: "onmessage = e => { fetch(e.data).then(r => r.text()) }"})
	s.Handle("/slow", testserver.Route{Stall: true})
	p := isolatedPage(t)
	c := p.Context()
	openAt(t, p, s.Prefix+"/empty.html")
	do(t, p.Evaluate(testContext(t), "() => navigator.serviceWorker.register('/sw.js').then(() => navigator.serviceWorker.ready).then(r => { window.worker = r.active })", nil))
	ask := func(path string) func(context.Context) error {
		return func(ctx context.Context) error {
			return p.Evaluate(ctx, "path => { worker.postMessage(path) }", nil, path)
		}
	}
	var texts notes
	l := c.OnResponse(func(r *Response) {
		if r.Request().Page() == nil {
			text, err := r.Text(testContext(t))
			if err != nil {
				text = err.Error()
			}
			texts.add(text)
		}
	})
	do(t, ask("/file-to-upload.txt")(testContext(t))) // it runs already, and nothing is missed
	eventually(t, "the worker is heard", func() bool { return strings.HasPrefix(texts.text(), "contents of the file") })
	l.Stop()

	q, err := Next(testContext(t), c.OnRequest, ask("/slow"), func(q *Request) bool { return strings.HasSuffix(q.URL(), "/slow") })
	do(t, err)
	do(t, c.Close())
	if r, err := q.Response(testContext(t)); r != nil || q.Failure() == "" && !errors.Is(err, ErrClosed) {
		t.Errorf("after the end: %v, %v, %q", r, err, q.Failure())
	}
}

// The headers of the network can come before or after the next request of a redirect.
func TestRedirectsKnowEachOther(t *testing.T) {
	p := openPage(t)
	for name, late := range map[string]bool{"headers before": false, "headers after": true} {
		events := []driver.Event{
			driver.RequestStarted{ID: "a", URL: "http://a/"},
			driver.ResponseStarted{ID: "a", Status: 302},
			driver.HeadersKnown{ID: "a"},
			driver.RequestEnded{ID: "a", Redirected: true},
			driver.RequestStarted{ID: "b", URL: "http://b/", RedirectedFrom: "a"},
		}
		if late {
			events = append(slices.Delete(events, 2, 3), driver.HeadersKnown{ID: "a"})
		}
		var last *Request
		p.browser.receive(p.id, events[0])
		p.browser.mu.Lock()
		first := p.browser.traffic["a"]
		p.browser.mu.Unlock()
		p.browser.receive(p.id, events[1:]...)
		p.browser.mu.Lock()
		last = p.browser.traffic["b"]
		equal(t, name+": requests that the browser still knows", len(p.browser.traffic), 1)
		p.browser.mu.Unlock()
		if last.RedirectedFrom() != first || first.RedirectedTo() != last {
			t.Errorf("%s: from %v, to %v", name, last.RedirectedFrom(), first.RedirectedTo())
		}
		p.browser.receive(p.id, driver.RequestEnded{ID: "b"}, driver.HeadersKnown{ID: "b"})
	}
}
