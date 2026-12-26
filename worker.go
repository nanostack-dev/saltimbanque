package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// Worker is a web worker of a page, or a service worker of a context.
//
//	worker, err := saltimbanque.Next(ctx, page.OnWorker, func(ctx context.Context) error {
//		_, err := page.Goto(ctx, "/search")
//		return err
//	}, nil)
//	if err != nil {
//		return err
//	}
//	var ready bool
//	err = worker.Evaluate(ctx, "() => self.indexReady === true", &ready)
//
//saltimbanquetest:wrap
type Worker struct {
	context *BrowserContext
	page    *Page // nil for a service worker
	id      driver.WorkerID
	url     string
	goneCh  chan struct{}
	heard   chan struct{} // closed when the functions have heard everything

	// Guarded by browserState.mu.
	world   driver.World  // nil while its script is not there
	changed chan struct{} // closed when there is a world, nil when nobody waits
	gone    error         // why it has ended
	fresh   bool          // the functions that listen for workers have not returned
	kept    bool          // the program can have it
	console topic[func(ConsoleMessage)]
	closed  topic[func(*Worker)]
}

var errWorkerEnded = fmt.Errorf("%w: the worker has ended", ErrClosed)

// URL returns the address of the script.
func (w *Worker) URL() string { return w.url }

// Evaluate runs JavaScript in the worker, once its script has run: an expression, or a
// function that gets args. It decodes the JSON result into out, which may be nil.
func (w *Worker) Evaluate(ctx context.Context, js string, out any, args ...any) error {
	return w.run(ctx, func(ctx context.Context, world driver.World) error {
		return evaluate(ctx, w, world, js, out, args)
	})
}

// EvaluateHandle is Evaluate for a result that stays in the worker.
func (w *Worker) EvaluateHandle(ctx context.Context, js string, args ...any) (h *JSHandle, err error) {
	err = w.run(ctx, func(ctx context.Context, world driver.World) error {
		h, err = evaluateHandle(ctx, w, world, js, args)
		return err
	})
	return h, err
}

func (w *Worker) run(ctx context.Context, run func(context.Context, driver.World) error) error {
	return w.do(ctx, "evaluate", "", nil, func(ctx context.Context) error {
		world, err := w.ready(ctx)
		if err != nil {
			return err
		}
		return run(ctx, world)
	})
}

// OnConsole calls fn for each message that the worker writes. The functions of its page and
// of the context hear them too. A function that one of OnWorker adds hears all of them.
func (w *Worker) OnConsole(fn func(ConsoleMessage)) *Listener {
	return listen(&w.console, fn, w, w.heard)
}

// OnClose calls fn when the worker has ended, also with its page.
func (w *Worker) OnClose(fn func(*Worker)) *Listener { return listen(&w.closed, fn, w, w.heard) }

// Workers returns the web workers of the page that run now, oldest first.
func (p *Page) Workers() []*Worker {
	p.browser.mu.Lock()
	defer p.browser.mu.Unlock()
	return slices.Clone(p.workers)
}

// OnWorker calls fn for each web worker that the page or one of its iframes starts, before
// its script runs. What the worker writes meanwhile waits for fn. For service workers see
// ChromiumContext.
func (p *Page) OnWorker(fn func(*Worker)) *Listener { return listen(&p.on.worker, fn, p, p.heard) }

// do runs one call of the program, and builds its error.
func (w *Worker) do(ctx context.Context, op, target string, _ error, run func(context.Context) error) error {
	in := w.context.do
	if w.page != nil {
		in = w.page.do
	}
	return in(ctx, op, target, func(ctx context.Context) error { return w.goneOr(run(ctx)) })
}

// ready waits until the script of the worker has run.
func (w *Worker) ready(ctx context.Context) (driver.World, error) {
	mu := &w.context.browser.mu
	for {
		mu.Lock()
		world, gone := w.world, w.gone
		if world == nil && w.changed == nil {
			w.changed = make(chan struct{})
		}
		changed := w.changed
		mu.Unlock()
		switch {
		case gone != nil:
			return nil, gone
		case world != nil:
			return world, nil
		}
		select {
		case <-changed:
		case <-w.goneCh:
		case <-ctx.Done():
			return nil, fmt.Errorf("the script of the worker has not run to its end: %w", ctx.Err())
		}
	}
}

func (w *Worker) ended(err error) error {
	switch {
	case errors.Is(err, driver.ErrWorldEnded):
		return fmt.Errorf("%w: the worker has started again while the script ran", ErrClosed)
	case w.page != nil:
		return w.page.driverError(err)
	}
	return w.context.browser.rootError(err)
}

// goneOr returns err, or that the worker has ended if that explains it.
func (w *Worker) goneOr(err error) error {
	w.context.browser.mu.Lock()
	defer w.context.browser.mu.Unlock()
	if w.gone != nil && err != nil {
		return w.gone
	}
	return err
}

func (w *Worker) owner() *Browser { return w.context.browser }

func (w *Worker) watch() {
	if w.page != nil {
		w.page.watch()
		return
	}
	w.kept = true
	w.context.watchWorkers()
}

func (w *Worker) around(ctx context.Context, op, target string, run func(context.Context) error) error {
	if w.page != nil {
		return w.page.around(ctx, op, target, run)
	}
	return w.context.around(ctx, op, target, run)
}

func (w *Worker) failNext(err error) error {
	if err == nil {
		err = errWorkerEnded
	}
	return w.context.failNext(err)
}

// All functions below run with browserState.mu held.

func (p *Page) onWorkerStarted(e driver.WorkerStarted) {
	w := newWorker(p.context, p, e)
	p.workers = append(p.workers, w)
	if p.hidden {
		return
	}
	w.fresh = p.held || p.on.worker.heard()
	if !w.fresh {
		return
	}
	p.tellWatch() // of what it writes, before it does
	p.callbacks.must(func() func() { return w.meet(callAll(w, &p.on.worker)) })
}

func newWorker(c *BrowserContext, p *Page, e driver.WorkerStarted) *Worker {
	return &Worker{context: c, page: p, id: e.Worker, url: cutText(e.URL), goneCh: make(chan struct{}), heard: make(chan struct{})}
}

// meet returns a call of the functions that get the new worker.
func (w *Worker) meet(call func()) func() {
	return func() {
		defer func() {
			w.context.browser.mu.Lock()
			defer w.context.browser.mu.Unlock()
			w.fresh = false
			if w.page != nil {
				w.page.watch()
			}
		}()
		call()
	}
}

func (w *Worker) setWorld(world driver.World) {
	w.world = world
	if world != nil && w.changed != nil {
		close(w.changed)
		w.changed = nil
	}
}

// end is called once, see dropWorker.
func (w *Worker) end(err error) {
	w.world, w.gone = nil, err
	close(w.goneCh)
	calls := w.calls()
	calls.must(func() func() {
		if w.fresh {
			return w.later(func() func() { return callAll(w, &w.closed) })
		}
		return callAll(w, &w.closed)
	})
	calls.mustRun(func() { close(w.heard) })
}

// later looks up the functions when the call runs: those of OnWorker may have added some.
func (w *Worker) later(find func() func()) func() {
	return func() {
		w.context.browser.mu.Lock()
		call := find()
		w.context.browser.mu.Unlock()
		call()
	}
}

// calls is the queue of the functions that hear the worker.
func (w *Worker) calls() *callbackQueue {
	if w.page != nil {
		return &w.page.callbacks
	}
	return &w.context.callbacks
}

// dropWorker ends a worker and takes it out of the list.
func dropWorker(list []*Worker, id driver.WorkerID, err error) []*Worker {
	i := slices.IndexFunc(list, func(w *Worker) bool { return w.id == id })
	if i < 0 {
		return list // it went away with its page
	}
	list[i].end(err)
	return slices.Delete(list, i, i+1)
}

func findWorker(list []*Worker, id driver.WorkerID) *Worker {
	if i := slices.IndexFunc(list, func(w *Worker) bool { return w.id == id }); i >= 0 {
		return list[i]
	}
	return nil
}

// workerHeard reports whether a function wants the messages of a worker.
func workerHeard(list []*Worker) bool {
	return slices.ContainsFunc(list, func(w *Worker) bool { return w.fresh || w.console.heard() })
}

// onWorker applies what a service worker does.
func (b *Browser) onWorker(e driver.Event) {
	switch e := e.(type) {
	case driver.WorkerStarted:
		if c := b.contexts[e.Context]; c != nil && !c.closed {
			c.onServiceWorker(e)
		}
	case driver.WorkerReady:
		if w := b.serviceWorker(e.Worker); w != nil {
			w.setWorld(e.World)
		}
	case driver.WorkerEnded:
		if w := b.serviceWorker(e.Worker); w != nil {
			w.context.workers = dropWorker(w.context.workers, w.id, errWorkerEnded)
		}
	case driver.Console:
		if w := b.serviceWorker(e.Worker); w != nil {
			w.context.onWorkerMessage(w, e)
		} else if e.Release != nil {
			e.Release()
		}
	}
}

func (b *Browser) serviceWorker(id driver.WorkerID) *Worker {
	for _, c := range b.contexts {
		if w := findWorker(c.workers, id); w != nil {
			return w
		}
	}
	return nil
}

func (c *BrowserContext) onServiceWorker(e driver.WorkerStarted) {
	w := newWorker(c, nil, e)
	c.workers = append(c.workers, w)
	if e.Earlier || !c.onWorker.heard() {
		return
	}
	w.fresh = true
	c.callbacks.must(func() func() { return w.meet(callAll(w, &c.onWorker)) })
}

// onWorkerMessage tells of a message of a service worker, which has no page. The pages in
// front of it hear it too, as in Playwright.
func (c *BrowserContext) onWorkerMessage(w *Worker, e driver.Console) {
	if e.Lost {
		c.callbacks.add(messageCalls, tooManyBytes, nil)
		return
	}
	m := newMessage(e, nil, w)
	scope := scopeOf(w.url)
	for _, p := range c.pages {
		if scope != "" && strings.HasPrefix(p.main.url, scope) && p.on.console.heard() {
			m.tell(&p.callbacks, func() func() { return callAll(m, &p.on.console) })
		}
	}
	if w.fresh || w.console.heard() || c.on.console.heard() {
		w.kept = true
		m.tell(&c.callbacks, func() func() { return callAll(m, &w.console, &c.on.console) })
	}
	m.args.done()
}

// scopeOf returns the start of the addresses that a service worker answers for.
func scopeOf(script string) string {
	at, err := url.Parse(script)
	if err != nil || at.Host == "" {
		return ""
	}
	return at.ResolveReference(&url.URL{Path: "."}).String()
}
