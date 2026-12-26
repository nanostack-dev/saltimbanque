package saltimbanque

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

// inWorker starts a worker with this script.
func inWorker(js string) string {
	return "() => { new Worker(URL.createObjectURL(new Blob([`" + js + "`], { type: 'text/javascript' }))); }"
}

func startWorker(t *testing.T, p *Page, js string) *Worker {
	t.Helper()
	w, err := Next(testContext(t), p.OnWorker, func(ctx context.Context) error { return p.Evaluate(ctx, inWorker(js), nil) }, nil)
	do(t, err)
	return w
}

// A function that listens for workers can add one that hears what the script writes first.
func TestWorkerIsHeardFromTheFirstLine(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	heard, slow := make(chan string, 10), make(chan struct{})
	p.OnWorker(func(w *Worker) {
		<-slow
		w.OnConsole(func(m ConsoleMessage) {
			if m.Worker != w || m.Page != p {
				t.Errorf("%+v", m)
			}
			heard <- m.Text
		})
		w.OnClose(func(*Worker) { heard <- "closed" })
	})
	script[any](t, p, inWorker("console.log(1); console.log(2); close()"))
	eventually(t, "the worker has ended", func() bool { return len(p.Workers()) == 0 })
	close(slow)
	for _, want := range []string{"1", "2", "closed"} {
		select {
		case got := <-heard:
			equal(t, "heard", got, want)
		case <-time.After(10 * time.Second):
			t.Fatal("nothing came, want " + want)
		}
	}
}

func TestWorkerThatIsBusyOrGone(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	w := startWorker(t, p, "for (;;);")
	failsWith(t, w.Evaluate(within(t, 300*time.Millisecond), "1", nil), context.DeadlineExceeded, "the script of the worker has not run to its end")

	w = startWorker(t, p, "self.list = [1]")
	h, err := w.EvaluateHandle(testContext(t), "() => list")
	do(t, err)
	failsWith(t, p.Evaluate(testContext(t), "h => h", nil, h), ErrInvalid, "only in the document or the worker where it was made")
	waits := make(chan error, 1)
	go func() {
		_, err := Next(testContext(t), w.OnConsole, nil, nil)
		waits <- err
	}()
	ended := make(chan error, 1)
	go func() { ended <- w.Evaluate(testContext(t), "() => new Promise(() => {})", nil) }()
	do(t, w.Evaluate(testContext(t), "() => new Promise(done => setTimeout(done, 100))", nil))
	do(t, p.Close())
	failsWith(t, <-ended, ErrClosed)
	failsWith(t, <-waits, ErrClosed)
	failsWith(t, h.Evaluate(testContext(t), "h => h", nil), ErrClosed)
	equal(t, "workers", len(p.Workers()), 0)
}

func TestWorkersOfPageThatCrashes(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	w := startWorker(t, p, "1")
	closed := make(chan struct{})
	w.OnClose(func(*Worker) { close(closed) })
	_, _ = p.Goto(within(t, 5*time.Second), "chrome://crash")
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("the worker does not end")
	}
	if err := w.Evaluate(testContext(t), "1", nil); !errors.Is(err, ErrCrashed) && !errors.Is(err, ErrClosed) {
		t.Error(err) // the browser tells of the end of the worker first, or of the crash
	}
}

// The arguments of a message go when its functions have returned, unless somebody asked.
func TestArgsOfMessages(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	messages := make(chan ConsoleMessage, 10)
	var asked []*JSHandle
	hear := p.OnConsole(func(m ConsoleMessage) {
		if m.Text == "asked [1]" || strings.HasPrefix(m.Text, "asked") {
			asked = m.Args()
		}
	})
	last := p.Context().OnConsole(func(m ConsoleMessage) { messages <- m })
	write := func(js string) ConsoleMessage {
		script[any](t, p, js)
		m := <-messages
		// Its functions have returned once a second message is there.
		script[any](t, p, "() => console.log('next')")
		<-messages
		return m
	}
	m := write("() => console.log('left', [1])")
	args := m.Args()
	equal(t, "arguments", len(args), 2)
	var text string
	do(t, args[0].JSON(testContext(t), &text))
	equal(t, "a plain value", text, "left")
	failsWith(t, args[1].JSON(testContext(t), nil), ErrInvalid, "none has called Args")

	write("() => console.log('asked', [1])")
	var list []int
	do(t, asked[1].JSON(testContext(t), &list))
	equal(t, "an object", len(list), 1)
	hear.Stop()
	last.Stop()

	next, err := Next(testContext(t), p.OnConsole, func(ctx context.Context) error {
		return p.Evaluate(ctx, "() => { console.log('a', { b: 1 }); console.log('b', { b: 2 }) }", nil)
	}, func(m ConsoleMessage) bool { return m.Text[0] == 'b' })
	do(t, err)
	var got struct{ B int }
	do(t, next.Args()[1].JSON(testContext(t), &got))
	equal(t, "of Next", got.B, 2)
}

func openWithServiceWorker(t *testing.T, js string) (*Page, string) {
	t.Helper()
	s := startServer(t)
	s.Handle("/sw.js", testserver.Route{Header: map[string]string{"Content-Type": "text/javascript"}, Body: js})
	p := openPage(t)
	openAt(t, p, s.Prefix+"/empty.html")
	script[any](t, p, "() => navigator.serviceWorker.register('/sw.js').then(() => navigator.serviceWorker.ready).then(() => {})")
	return p, s.Prefix
}

// Somebody can ask late for the service workers: those that run are there, but they do not
// start for a function that listens from now on, and what they wrote before stays unheard.
func TestServiceWorkersThatRunAlready(t *testing.T) {
	t.Parallel()
	p, prefix := openWithServiceWorker(t, "console.log('old'); self.n = 1; onmessage = () => console.log('new')")
	var heard []string
	started := make(chan *Worker, 10)
	p.Context().Chromium().OnServiceWorker(func(w *Worker) { started <- w })
	messages := make(chan string, 10)
	p.Context().OnConsole(func(m ConsoleMessage) { messages <- m.Text })
	list, err := p.Context().Chromium().ServiceWorkers(testContext(t))
	do(t, err)
	if len(list) != 1 || list[0].URL() != prefix+"/sw.js" {
		t.Fatalf("%d workers", len(list))
	}
	var n int
	do(t, list[0].Evaluate(testContext(t), "() => self.n", &n))
	equal(t, "n", n, 1)
	script[any](t, p, "() => navigator.serviceWorker.ready.then(r => { r.active.postMessage(1) })")
	select {
	case text := <-messages:
		heard = append(heard, text)
	case <-time.After(10 * time.Second):
	}
	if !slices.Equal(heard, []string{"new"}) {
		t.Errorf("heard %q", heard)
	}
	equal(t, "new workers", len(started), 0)
	do(t, p.Context().Close())
	failsWith(t, list[0].Evaluate(testContext(t), "1", nil), ErrClosed)
	if _, err := p.Context().Chromium().ServiceWorkers(testContext(t)); !errors.Is(err, ErrClosed) {
		t.Error(err)
	}
}

// A service worker that a request has told of stays when nobody listens any more.
func TestServiceWorkerOfRequestStays(t *testing.T) {
	t.Parallel()
	p, _ := openWithServiceWorker(t, "self.n = 1; onmessage = () => fetch('/empty.html?asked')")
	var w *Worker
	r, err := Next(testContext(t), p.Context().OnRequest, func(ctx context.Context) error {
		return p.Evaluate(ctx, "() => navigator.serviceWorker.ready.then(r => { r.active.postMessage(1) })", nil)
	}, func(r *Request) bool { w = r.ServiceWorker(); return w != nil })
	do(t, err)
	if r.Page() != nil || r.Frame() != nil {
		t.Error("a request of a service worker has a page")
	}
	openAt(t, p, p.URL())
	var n int
	do(t, w.Evaluate(testContext(t), "() => self.n", &n))
	equal(t, "n", n, 1)
}

// A service worker that computes does not stop the page of those who begin to listen.
func TestServiceWorkerThatComputes(t *testing.T) {
	t.Parallel()
	p, _ := openWithServiceWorker(t, "onmessage = e => { e.source.postMessage(1); const end = Date.now() + 20_000; while (Date.now() < end); }")
	script[any](t, p, "() => new Promise(f => { navigator.serviceWorker.onmessage = () => f(null); navigator.serviceWorker.controller || navigator.serviceWorker.ready.then(r => r.active.postMessage(1)) })")
	p.Context().OnRequest(func(*Request) {})
	begin := time.Now()
	equal(t, "sum", script[int](t, p, "1 + 1"), 2)
	if took := time.Since(begin); took > 8*time.Second {
		t.Errorf("it took %s", took)
	}
}
