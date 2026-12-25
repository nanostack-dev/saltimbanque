package chromium

import (
	"encoding/json"
	"strings"
	"sync"

	"github.com/nanostack-dev/saltimbanque/internal/chromium/cdp"
	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// serviceWorker is a worker that answers for the pages of a context. We are its debugger
// only while somebody asks for its requests.
type serviceWorker struct {
	context *Context
	source  source

	mu     sync.Mutex
	events []driver.Event // that this change has caused
	net    network
}

// SetWatch starts or stops to listen to the service workers of the context.
func (c *Context) SetWatch(w driver.Watch, done func()) {
	b := c.browser
	b.mu.Lock()
	c.watch = w
	b.mu.Unlock()
	b.conn.Post(func() { c.watchServiceWorkers(done) })
}

// watchServiceWorkers runs on the dispatcher.
func (c *Context) watchServiceWorkers(done func()) {
	b := c.browser
	watch := c.watched()
	for id, w := range b.serviceWorkers {
		switch {
		case w.context != c:
		case watch.Requests:
			w.enable(watch)
		default:
			b.releaseServiceWorker(id, w)
		}
	}
	if !watch.Requests {
		done()
		return
	}
	// Those that run already and that we have let go.
	b.root.Send("Target.getTargets", nil, func(raw json.RawMessage, _ error) {
		missing := 1
		attached := func(json.RawMessage, error) { // after the event, where Network.enable is sent
			if missing--; missing == 0 {
				done()
			}
		}
		for _, t := range decode[struct {
			Targets []targetInfo `json:"targetInfos"`
		}](raw).Targets {
			if t.Type == "service_worker" && t.BrowserContextID == string(c.id) && b.serviceWorkers[t.TargetID] == nil {
				missing++
				b.root.Send("Target.attachToTarget", params{"targetId": t.TargetID, "flatten": true}, attached)
			}
		}
		attached(nil, nil)
	})
}

// releaseServiceWorker lets a worker go that nobody watches any more, unless one of its
// requests still runs: somebody can have it.
func (b *Browser) releaseServiceWorker(id string, w *serviceWorker) {
	if !w.context.watched().Requests && !w.busy() {
		delete(b.serviceWorkers, id)
		letGo(b.root, w.source.cdp)
	}
}

func (c *Context) watched() driver.Watch {
	c.browser.mu.Lock()
	defer c.browser.mu.Unlock()
	return c.watch
}

// onServiceWorker runs on the dispatcher. It lets the worker go unless its context is
// watched.
func (b *Browser) onServiceWorker(c *Context, connection *cdp.Session, targetID string) {
	watch := c.watched()
	if !watch.Requests || b.serviceWorkers[targetID] != nil {
		letGo(b.root, connection)
		return
	}
	w := &serviceWorker{context: c, source: source{cdp: connection}}
	w.net = newNetwork(&w.mu, func(e driver.Event) { w.events = append(w.events, e) })
	w.net.prefix, w.net.context = targetID+"/", c.id
	w.net.frameOf = func(*source, *requestEvent) (*frame, bool) { return nil, true }
	b.serviceWorkers[targetID] = w
	connection.Handle(func(method string, raw json.RawMessage) {
		if strings.HasPrefix(method, "Network.") && b.serviceWorkers[targetID] == w {
			w.change(func() { w.net.onEvent(&w.source, c.watched().Requests, method, raw) })
			b.releaseServiceWorker(targetID, w)
		}
	})
	w.enable(watch)
	connection.Send("Runtime.runIfWaitingForDebugger", nil, nil)
}

func (w *serviceWorker) enable(watch driver.Watch) {
	w.source.cdp.Send("Network.enable", networkParams(watch), nil)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.source.keeps = watch.Bodies > 0
}

func (w *serviceWorker) busy() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.net.busy()
}

// end tells that nobody will hear more of the requests that run.
func (w *serviceWorker) end() {
	w.change(func() { w.net.abandon(func(*hop) bool { return true }) })
}

func (w *serviceWorker) change(fn func()) {
	w.mu.Lock()
	fn()
	events := w.events
	w.events = nil
	w.mu.Unlock()
	if len(events) > 0 {
		w.context.browser.options.Sink("", events...)
	}
}

// endServiceWorker forgets a worker that has stopped. It reports false for another target.
func (b *Browser) endServiceWorker(e detachedEvent) bool {
	w := b.serviceWorkers[e.TargetID]
	if w == nil || w.source.cdp.ID() != e.SessionID {
		return false
	}
	delete(b.serviceWorkers, e.TargetID)
	w.end()
	w.source.cdp.Close(cdp.ErrSessionClosed)
	return true
}
