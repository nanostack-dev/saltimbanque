package chromium

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// site answers /echo with what it got, /slow never, /late after /release, and other addresses
// with content.
func site(t *testing.T, content map[string]string) string {
	t.Helper()
	ended, released := make(chan struct{}), make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/echo":
			body, _ := io.ReadAll(r.Body)
			_, _ = fmt.Fprintf(w, "%s %s %s", r.Method, r.Header.Get("X-Test"), body)
		case "/slow":
			select {
			case <-ended:
			case <-r.Context().Done():
			}
		case "/late":
			<-released
			_, _ = io.WriteString(w, "late")
		case "/release":
			close(released)
		case "/empty":
			w.WriteHeader(http.StatusNoContent)
		case "/redirect":
			http.SetCookie(w, &http.Cookie{Name: "way", Value: "1"})
			http.Redirect(w, r, "/echo", http.StatusFound)
		default:
			text, ok := content[r.URL.Path]
			if !ok {
				http.NotFound(w, r)
				return
			}
			if strings.HasSuffix(r.URL.Path, ".js") {
				w.Header().Set("Content-Type", "text/javascript")
			}
			w.Header().Set("Cache-Control", "no-store")
			_, _ = io.WriteString(w, text)
		}
	}))
	t.Cleanup(func() {
		close(ended)
		s.Close()
	})
	return s.URL
}

type testPage struct {
	driver.Page
	t   *testing.T
	e   *engine
	id  driver.PageID
	top driver.FrameID
}

func watchedPage(t *testing.T, w driver.Watch, args ...string) *testPage {
	t.Helper()
	b, e := open(t, args...)
	id := newTestPage(t, b, e)
	opened := find[driver.PageOpened](t, e, id, nil)
	p := &testPage{opened.Page, t, e, id, opened.Frame}
	p.set(w)
	return p
}

// set waits until all processes know.
func (p *testPage) set(w driver.Watch) {
	p.t.Helper()
	done := make(chan struct{})
	p.SetWatch(w, func() { close(done) })
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		p.t.Fatal("the watch did not come into force")
	}
}

func (p *testPage) open(address string) {
	p.t.Helper()
	id, err := p.Navigate(p.t.Context(), p.top, address, "")
	if err != nil {
		p.t.Fatal(err)
	}
	find(p.t, p.e, p.id, func(n driver.Navigated) bool { return n.ID == id })
}

// world returns that of the document that the page shows.
func (p *testPage) world() (world driver.World) {
	eventually(p.t, "the page has a world", func() bool {
		p.e.mu.Lock()
		defer p.e.mu.Unlock()
		for _, event := range p.e.events[p.id] {
			switch event := event.(type) {
			case driver.Navigated:
				if event.Frame == p.top && !event.SameDocument {
					world = nil
				}
			case driver.WorldCreated:
				if event.World.Kind() == driver.Main && event.Frame == p.top {
					world = event.World
				}
			}
		}
		return world != nil
	})
	return world
}

func (p *testPage) run(source string) string {
	p.t.Helper()
	v, err := p.world().Call(p.t.Context(), driver.Call{Source: source})
	if err != nil {
		p.t.Fatal(err)
	}
	return string(v.JSON)
}

func (p *testPage) started(path string) driver.RequestStarted {
	p.t.Helper()
	return find(p.t, p.e, p.id, func(r driver.RequestStarted) bool { return strings.HasSuffix(r.URL, path) })
}

func (p *testPage) answered(id driver.RequestID) driver.ResponseStarted {
	p.t.Helper()
	return find(p.t, p.e, p.id, func(r driver.ResponseStarted) bool { return r.ID == id })
}

func (p *testPage) known(id driver.RequestID) driver.HeadersKnown {
	p.t.Helper()
	return find(p.t, p.e, p.id, func(r driver.HeadersKnown) bool { return r.ID == id })
}

func (p *testPage) ended(id driver.RequestID) driver.RequestEnded {
	p.t.Helper()
	return find(p.t, p.e, p.id, func(r driver.RequestEnded) bool { return r.ID == id })
}

func readContent(c driver.Content) (data []byte, err error) {
	done := make(chan struct{})
	c.Read(func(d []byte, e error) {
		data, err = d, e
		close(done)
	})
	<-done
	return data, err
}

// story returns what came for each request, and complains when the order is wrong.
func (p *testPage) story() map[driver.RequestID]string {
	p.t.Helper()
	p.e.mu.Lock()
	defer p.e.mu.Unlock()
	story := map[driver.RequestID]string{}
	for _, event := range p.e.events[p.id] {
		var id driver.RequestID
		var word string
		switch event := event.(type) {
		case driver.RequestStarted:
			id, word = event.ID, "started"
			if event.Method == http.MethodOptions {
				p.t.Errorf("told of %s %s", event.Method, event.URL)
			}
		case driver.ResponseStarted:
			id, word = event.ID, "answered"
		case driver.HeadersKnown:
			id, word = event.ID, "known"
		case driver.RequestEnded:
			id, word = event.ID, "ended"
		default:
			continue
		}
		if (story[id] == "") != (word == "started") || strings.Contains(story[id], word) {
			p.t.Errorf("%s: %s after %q", id, word, story[id])
		}
		story[id] += word + " "
	}
	return story
}

func TestRequestsOfAPage(t *testing.T) {
	p := watchedPage(t, driver.Watch{Requests: true})
	address := site(t, map[string]string{"/page": "<script src=/a.js></script>", "/a.js": "'x'"})
	p.open(address + "/page")
	p.run(`(async () => {
		await fetch('/redirect');
		await fetch('/empty');
		await fetch('/echo?post', {method: 'POST', headers: {'x-test': 'yes'}, body: 'hello'});
		await fetch('http://127.0.0.1:1/refused').catch(() => {});
	})()`)

	document := p.started("/page")
	if document.Navigation == "" || document.Frame != p.top || document.Type != "document" || document.Method != http.MethodGet {
		t.Errorf("document: %+v", document)
	}
	if script := p.started("/a.js"); script.Navigation != "" || script.Type != "script" {
		t.Errorf("script: %+v", script)
	}
	post := p.started("/echo?post")
	if post.Method != http.MethodPost || string(post.Body) != "hello" || headerOf(post.Headers, "x-test") != "yes" || post.Type != "fetch" {
		t.Errorf("post: %+v", post)
	}
	if sent := p.known(post.ID); headerOf(sent.Request, "cookie") != "way=1" || headerOf(sent.Response, "content-length") == "" || sent.ResponseSize < 50 {
		t.Errorf("headers of the network: %+v", sent)
	}
	first := p.started("/redirect")
	next := p.started("/echo")
	if next.RedirectedFrom != first.ID || next.ID == first.ID {
		t.Errorf("redirect: %+v", next)
	}
	if a := p.answered(first.ID); a.Status != http.StatusFound || a.StatusText != "Found" || a.Protocol != "http/1.1" || a.Timing.Start.IsZero() || !strings.HasPrefix(a.RemoteAddr, "127.0.0.1:") {
		t.Errorf("answer: %+v", a)
	}
	if h := p.known(first.ID); headerOf(h.Response, "set-cookie") != "way=1" {
		t.Errorf("headers of the redirect: %+v", h)
	}
	if e := p.ended(p.started("/empty").ID); e.Failure != "" || e.Canceled {
		t.Errorf("204: %+v", e)
	}
	if e := p.ended(p.started("/refused").ID); e.Failure != "net::ERR_CONNECTION_REFUSED" && e.Failure != "net::ERR_UNSAFE_PORT" {
		t.Errorf("refused: %+v", e)
	}
	p.known(p.started("/refused").ID)
	if e := p.ended(post.ID); e.At <= 0 || e.Size <= 0 {
		t.Errorf("end: %+v", e)
	}
	p.ended(next.ID)
	for id, story := range p.story() {
		if len(strings.Fields(story)) != 4 && id != p.started("/refused").ID {
			t.Errorf("%s: %s", id, story)
		}
	}
	page := p.Page.(*Page)
	page.mu.Lock()
	defer page.mu.Unlock()
	if n := len(page.net.exchanges); n != 0 {
		t.Errorf("%d requests are still known", n)
	}
}

// Without a watch only the documents come, and nothing stays behind.
func TestUnwatchedRequests(t *testing.T) {
	p := watchedPage(t, driver.Watch{})
	address := site(t, map[string]string{"/page": "<iframe src=/frame></iframe><script src=/a.js></script>", "/frame": "x", "/a.js": "'x'"})
	p.open(address + "/page")
	p.run("fetch('/echo').then(r => r.text())")
	p.ended(p.started("/frame").ID)
	p.ended(p.started("/page").ID)
	if story := p.story(); len(story) != 2 {
		t.Error(story)
	}
	page := p.Page.(*Page)
	missed := func() int {
		page.mu.Lock()
		defer page.mu.Unlock()
		return len(page.net.missed)
	}
	p.run("void fetch('/slow?page')")
	p.run("void document.querySelector('iframe').contentWindow.fetch('/slow?frame')")
	eventually(t, "the driver remembers what is open", func() bool { return missed() == 2 })
	p.run("document.querySelector('iframe').remove()")
	eventually(t, "the request of the iframe is forgotten", func() bool { return missed() == 1 })
	p.open(address + "/echo")
	p.ended(p.started("/echo").ID)
	eventually(t, "the request of the page is forgotten", func() bool { return missed() == 0 })
	page.mu.Lock()
	defer page.mu.Unlock()
	if n := len(page.net.exchanges); n != 0 {
		t.Errorf("%d requests are still known", n)
	}
}

// The browser does not say what became of the requests of a document that has gone.
func TestRequestsOfAnOldDocument(t *testing.T) {
	p := watchedPage(t, driver.Watch{Requests: true})
	address := site(t, map[string]string{"/page": "<iframe src=/frame></iframe>", "/frame": "x"})
	for i, next := range []string{address, strings.Replace(address, "127.0.0.1", "localhost", 1)} {
		p.open(address + "/page")
		query := fmt.Sprintf("/slow?%d", i)
		p.run("void fetch('" + query + "')")
		p.run("void document.querySelector('iframe').contentWindow.fetch('" + query + "frame')")
		frame, main := p.started(query+"frame"), p.started(query)
		p.run("document.querySelector('iframe').remove()")
		if e := p.ended(frame.ID); !e.Canceled || e.Failure != abortedError {
			t.Errorf("frame: %+v", e)
		}
		p.open(next + "/page")
		if e := p.ended(main.ID); !e.Canceled || e.Failure != abortedError {
			t.Errorf("page: %+v", e)
		}
		p.known(main.ID)
	}
	p.story()
}

// An iframe of another site asks for its document in the process of its parent and gets it
// in its own. A worker has a connection of its own too.
func TestRequestsOfOtherProcesses(t *testing.T) {
	const worker = `fetch('/echo?worker', {method: 'POST', body: 'of the worker'});
		onmessage = e => fetch(e.data, {headers: {'x-test': 'far'}}).catch(() => {}).then(() => postMessage(0))`
	p := watchedPage(t, driver.Watch{Requests: true, Bodies: 1 << 20}, "--site-per-process")
	address := site(t, map[string]string{
		"/frame": "<script>fetch('/echo?frame', {method: 'POST', body: 'of the frame'})</script>",
		"/w.js":  worker,
	})
	other := strings.Replace(address, "127.0.0.1", "localhost", 1)
	p.open(address + "/echo")
	p.run("document.body.innerHTML = '<iframe src=" + other + "/frame></iframe>'; window.worker = new Worker('/w.js'); 0")
	for path, content := range map[string]string{
		"/frame": "<script>fetch('/echo?frame', {method: 'POST', body: 'of the frame'})</script>",
		"/w.js":  worker, "/echo?frame": "POST  of the frame", "/echo?worker": "POST  of the worker",
	} {
		r := p.started(path)
		if e := p.ended(r.ID); e.Failure != "" {
			t.Errorf("%s: %+v", path, e)
		}
		p.known(r.ID)
		body, err := readContent(p.answered(r.ID).Content)
		if err != nil || string(body) != content {
			t.Errorf("%s: %q, %v", path, body, err)
		}
	}
	p.run("window.answer = new Promise(done => worker.onmessage = done); worker.postMessage('" + other + "/echo?far'); answer.then(() => 0)")
	if e := p.ended(p.started("/echo?far").ID); e.Failure == "" {
		t.Errorf("a request that the other site does not allow: %+v", e)
	}
	p.story()
}

func TestContent(t *testing.T) {
	p := watchedPage(t, driver.Watch{Requests: true})
	address := site(t, map[string]string{"/large": strings.Repeat("x", 3000)})
	p.open(address + "/echo")
	read := func(path string) ([]byte, error) {
		p.run("fetch('" + path + "').then(r => r.text())")
		r := p.started(path)
		p.ended(r.ID)
		a := p.answered(r.ID)
		if a.Content == nil {
			return nil, errors.New("not kept")
		}
		return readContent(a.Content)
	}
	if _, err := read("/echo?1"); err == nil || err.Error() != "not kept" {
		t.Error(err)
	}
	p.set(driver.Watch{Requests: true, Bodies: 1000})
	if b, err := read("/echo?2"); string(b) != "GET  " || err != nil {
		t.Errorf("%q, %v", b, err)
	}
	p.set(driver.Watch{Requests: true})
	p.run("window.late = fetch('/late').then(r => r.text()); 0")
	late := p.started("/late")
	p.set(driver.Watch{Requests: true, Bodies: 1000})
	p.run("fetch('/release').then(() => late)")
	p.ended(late.ID)
	if a := p.answered(late.ID); a.Content == nil {
		t.Error("the content of an answer that came later is not kept")
	} else if b, err := readContent(a.Content); string(b) != "late" || err != nil {
		t.Errorf("%q, %v", b, err)
	}
	if _, err := read("/large"); !errors.Is(err, driver.ErrTooLarge) {
		t.Error(err)
	}
	p.set(driver.Watch{Requests: true})
	if _, err := readContent(p.answered(p.started("/echo?2").ID).Content); !errors.Is(err, driver.ErrTooLarge) {
		t.Error(err)
	}
	p.set(driver.Watch{Requests: true, Bodies: 1000})
	if _, err := read("/echo?3"); err != nil {
		t.Error(err)
	}
	for _, next := range []string{address, strings.Replace(address, "127.0.0.1", "localhost", 1)} {
		p.open(next + "/echo?next")
		if b, err := readContent(p.answered(p.started("/echo?3").ID).Content); !errors.Is(err, driver.ErrForgotten) {
			t.Errorf("%q, %v", b, err)
		}
	}
}

func TestInterception(t *testing.T) {
	p := watchedPage(t, driver.Watch{Requests: true, Intercept: true})
	address := site(t, map[string]string{"/w.js": "fetch('/echo?worker').then(r => r.text()).then(postMessage)"})
	decide := func(path string, with func(driver.Route)) {
		t.Helper()
		r := p.started(path)
		if r.Route == nil {
			t.Fatalf("%s has no route", path)
		}
		with(r.Route)
	}
	pass := func(r driver.Route) { r.Continue(driver.Changes{}, nil) }
	opened := make(chan struct{})
	go func() {
		defer close(opened)
		_, _ = p.Navigate(context.Background(), p.top, address+"/echo", "")
	}()
	decide("/echo", pass)
	<-opened
	find(t, p.e, p.id, func(n driver.Navigated) bool { return strings.HasSuffix(n.URL, "/echo") })
	ask := func(name, call string) {
		p.run("window." + name + " = " + call + ".then(r => r.text()).catch(String); 0")
	}

	ask("changed", "fetch('/echo?1', {method: 'POST', body: 'a'})")
	failed := make(chan error, 1)
	decide("/echo?1", func(r driver.Route) {
		r.Continue(driver.Changes{Method: "PUT", Headers: []driver.Header{{Name: "X-Test", Value: "yes"}}, Body: []byte("b")}, func(err error) { failed <- err })
		pass(r) // too late
	})
	if err := <-failed; err != nil {
		t.Error(err)
	}
	ask("filled", "fetch('/none')")
	decide("/none", func(r driver.Route) {
		r.Fulfill(driver.Reply{Status: 200, Headers: []driver.Header{{Name: "Content-Type", Value: "text/plain"}}, Body: []byte("ours")}, nil)
	})
	ask("aborted", "fetch('/echo?2')")
	decide("/echo?2", func(r driver.Route) {
		if err := r.Abort("nonsense", nil); err == nil {
			t.Error("an unknown reason was accepted")
		}
		if err := r.Abort("timedout", nil); err != nil {
			t.Error(err)
		}
	})
	if e := p.ended(p.started("/echo?2").ID); e.Failure != "net::ERR_TIMED_OUT" {
		t.Errorf("%+v", e)
	}
	// The question before a request to another site is not the program's business.
	other := strings.Replace(address, "127.0.0.1", "localhost", 1)
	ask("asked", "fetch('"+other+"/echo?3', {method: 'DELETE', headers: {'x-test': 'far'}})")
	decide("/echo?3", func(r driver.Route) {
		r.Fulfill(driver.Reply{Status: 200, Headers: []driver.Header{{Name: "Access-Control-Allow-Origin", Value: "*"}}, Body: []byte("far")}, nil)
	})
	// Only the first request of a redirect has a route, and its headers stay.
	ask("redirected", "fetch('/redirect')")
	decide("/redirect", func(r driver.Route) {
		r.Continue(driver.Changes{Headers: []driver.Header{{Name: "X-Test", Value: "kept"}}}, nil)
	})
	ask("worker", "new Promise(done => new Worker('/w.js').onmessage = e => done({text: () => e.data}))")
	decide("/w.js", pass)
	decide("/echo?worker", pass)

	got := p.run("Promise.all([changed, filled, aborted, asked, redirected, worker])")
	if want := `["PUT yes b","ours","TypeError: Failed to fetch","far","GET kept ","GET  "]`; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	redirects := 0
	p.e.mu.Lock()
	for _, event := range p.e.events[p.id] {
		if r, ok := event.(driver.RequestStarted); ok && r.RedirectedFrom != "" {
			if redirects++; r.Route != nil {
				t.Error("a redirect has a route")
			}
		}
	}
	p.e.mu.Unlock()
	if redirects != 1 {
		t.Errorf("%d redirects", redirects)
	}

	// A body that is too long to keep, or even for an event, changes nothing for the route.
	for _, size := range []int{13 << 20, 40 << 20} {
		path := fmt.Sprintf("/echo?large%d", size)
		ask("large", fmt.Sprintf("fetch('%s', {method: 'POST', headers: {'x-test': 'old'}, body: 'x'.repeat(%d)})", path, size))
		r := p.started(path)
		if r.Route == nil || r.Body != nil || !r.HasBody || headerOf(r.Headers, "x-test") != "old" {
			t.Fatalf("large: %v, %d bytes, %v, %v", r.Route, len(r.Body), r.HasBody, r.Headers)
		}
		r.Route.Continue(driver.Changes{Headers: []driver.Header{{Name: "X-Test", Value: "new"}}}, nil)
		if got := p.run("large.then(t => [t.slice(0, 9), t.length])"); got != fmt.Sprintf(`["POST new ",%d]`, len("POST new ")+size) {
			t.Errorf("large: %.100s", got)
		}
	}

	ask("waiting", "fetch('/echo?4')")
	late := p.started("/echo?4")
	p.set(driver.Watch{Requests: true})
	late.Route.Continue(driver.Changes{}, func(err error) { failed <- err })
	if err := <-failed; err != nil {
		t.Error(err)
	}
	if got := p.run("waiting"); got != `"GET  "` {
		t.Errorf("after the end of the interception: %s", got)
	}
	ask("free", "fetch('/echo?5')")
	if r := p.started("/echo?5"); r.Route != nil {
		t.Error("there is still a route")
	}
	p.story()
}

// The document of an iframe waits in the process of its parent, the rest in its own.
func TestInterceptionInAnIframe(t *testing.T) {
	p := watchedPage(t, driver.Watch{Requests: true, Intercept: true}, "--site-per-process")
	address := site(t, map[string]string{"/frame": "<script>fetch('/echo?inside')</script>"})
	go func() { _, _ = p.Navigate(context.Background(), p.top, address+"/echo", "") }()
	p.started("/echo").Route.Continue(driver.Changes{}, nil)
	p.ended(p.started("/echo").ID)
	p.run("document.body.innerHTML = '<iframe src=" + strings.Replace(address, "127.0.0.1", "localhost", 1) + "/frame></iframe>'; 0")
	for _, path := range []string{"/frame", "/echo?inside"} {
		r := p.started(path)
		if r.Route == nil {
			t.Fatalf("%s has no route", path)
		}
		r.Route.Continue(driver.Changes{}, nil)
		if e := p.ended(r.ID); e.Failure != "" {
			t.Errorf("%s: %+v", path, e)
		}
	}
	p.story()
}

// The debugger of a service worker is there only while somebody wants its requests.
func TestRequestsOfServiceWorkers(t *testing.T) {
	b, e := open(t)
	c, err := b.NewContext(t.Context(), driver.Settings{Size: driver.Size{Width: 800, Height: 600}})
	if err != nil {
		t.Fatal(err)
	}
	id, err := c.NewPage(t.Context(), driver.NewPage{})
	if err != nil {
		t.Fatal(err)
	}
	find[driver.PageReady](t, e, id, nil)
	opened := find[driver.PageOpened](t, e, id, nil)
	p := &testPage{opened.Page, t, e, id, opened.Frame}
	address := site(t, map[string]string{"/page": "x", "/sw.js": `
		oninstall = () => skipWaiting();
		onactivate = e => e.waitUntil(clients.claim());
		onmessage = e => e.waitUntil(fetch(e.data).then(r => r.text()).then(t => e.source.postMessage(t)));`})
	p.open(address + "/page")
	p.run("navigator.serviceWorker.register('/sw.js').then(() => navigator.serviceWorker.ready).then(() => 0)")
	ask := func(path string) {
		t.Helper()
		if got := p.run(`new Promise(done => {
			navigator.serviceWorker.onmessage = e => done(e.data);
			navigator.serviceWorker.ready.then(r => r.active.postMessage('` + path + `'));
		})`); got != `"GET  "` {
			t.Fatal(got)
		}
	}
	workers := func() (requests []driver.RequestStarted) {
		e.mu.Lock()
		defer e.mu.Unlock()
		for _, event := range e.events[""] {
			if r, ok := event.(driver.RequestStarted); ok {
				requests = append(requests, r)
			}
		}
		return requests
	}
	ask("/echo?1")
	attached := func() bool {
		done := make(chan bool)
		b.conn.Post(func() { done <- len(b.serviceWorkers) > 0 })
		return <-done
	}
	if attached() {
		t.Error("the worker has a debugger that nobody asked for")
	}
	set := func(w driver.Watch) {
		done := make(chan struct{})
		c.SetWatch(w, func() { close(done) })
		<-done
	}
	set(driver.Watch{Requests: true, Bodies: 1 << 20})
	if !attached() {
		t.Error("the worker is not watched")
	}
	ask("/echo?2")
	eventually(t, "a request is seen", func() bool { return len(workers()) > 0 })
	r := workers()[0]
	if r.Context != c.ID() || !strings.HasSuffix(r.URL, "/echo?2") {
		t.Errorf("%+v", r)
	}
	find(t, e, "", func(end driver.RequestEnded) bool { return end.ID == r.ID })
	answer := find(t, e, "", func(a driver.ResponseStarted) bool { return a.ID == r.ID })
	if body, err := readContent(answer.Content); string(body) != "GET  " || err != nil {
		t.Errorf("%q, %v", body, err)
	}
	set(driver.Watch{})
	eventually(t, "the worker is alone", func() bool { return !attached() })
	before := len(workers())
	ask("/echo?3")
	if slices.ContainsFunc(workers(), func(r driver.RequestStarted) bool { return strings.HasSuffix(r.URL, "/echo?3") }) || len(workers()) != before {
		t.Error("a request came after the end")
	}
}
