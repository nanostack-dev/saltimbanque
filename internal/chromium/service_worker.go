package chromium

import (
	"encoding/json"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/chromium/cdp"
	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// serviceWorker is a worker that answers for the pages of a context, or that they share. We
// are its debugger only while somebody asks for its requests, or while the context has
// settings that hold for it.
type serviceWorker struct {
	context *Context
	source  source
	shared  bool // nobody hears of it

	// What it has. Only the dispatcher uses these.
	applied driver.Settings
	network params
	routed  driver.Watch // as Fetch knows it
	heard   bool         // the script is followed

	mu     sync.Mutex
	events []driver.Event  // that this change has caused
	ended  []chan struct{} // of worlds, to close after it
	net    network
}

// SetWatch starts or stops to listen to the service workers of the context.
func (c *Context) SetWatch(w driver.Watch, done func()) {
	b := c.browser
	b.mu.Lock()
	c.watch = w
	b.mu.Unlock()
	b.conn.Post(func() { c.followWorkers(done) })
}

// Apply reaches the workers that run too, those that nobody has followed included.
func (c *Context) Apply(s driver.Settings, done func()) {
	b := c.browser
	b.mu.Lock()
	switched := c.settings.Offline != s.Offline
	c.settings, c.reaching = s, reachesWorkers(&s)
	b.mu.Unlock()
	if done == nil {
		done = func() {}
	}
	if switched {
		// As for a page, an answer of the network process says that it knows. A worker itself can
		// be too busy to give one.
		told := done
		done = func() {
			b.root.Send("Storage.getCookies", c.named(params{}), func(json.RawMessage, error) { told() })
		}
	}
	b.conn.Post(func() { c.followWorkers(done) })
}

// wants returns what the workers of the context have to do, and whether each kind of them has
// to be followed for it.
func (c *Context) wants() (w driver.Watch, s driver.Settings, service, shared bool) {
	c.browser.mu.Lock()
	defer c.browser.mu.Unlock()
	return c.watch, c.settings, hears(c.watch) || c.watch.Requests || c.reaching, c.reaching
}

// hears reports whether somebody wants the workers themselves, or what they write.
func hears(w driver.Watch) bool { return w.Workers || w.Console }

// reachesWorkers reports whether a worker without a page has to know the settings.
func reachesWorkers(s *driver.Settings) bool { return len(emulation(serviceWorkerTarget, nil, s)) > 0 }

// followWorkers runs on the dispatcher, and so does done, when there is an answer to all that
// was asked, also by the calls before.
func (c *Context) followWorkers(done func()) {
	b := c.browser
	c.applied = append(c.applied, done)
	defer c.answered()
	_, _, service, shared := c.wants()
	for id, w := range b.serviceWorkers {
		if w.context != c {
			continue
		}
		if w.update() && service {
			w.settle()
		}
		b.releaseServiceWorker(id, w)
	}
	if !service {
		return
	}
	// Those that run already and that we have let go.
	c.ask(b.root, "Target.getTargets", nil, func(raw json.RawMessage) {
		for _, t := range decode[struct {
			Targets []targetInfo `json:"targetInfos"`
		}](raw).Targets {
			wanted := t.Type == "service_worker" || shared && t.Type == "shared_worker"
			if wanted && t.BrowserContextID == string(c.id) && b.serviceWorkers[t.TargetID] == nil {
				c.ask(b.root, "Target.attachToTarget", params{"targetId": t.TargetID, "flatten": true}, func(json.RawMessage) {
					if w := b.serviceWorkers[t.TargetID]; w != nil { // since the event
						w.settle()
					}
				})
			}
		}
	})
}

// ask sends a command for which those who have called SetWatch or Apply wait. It runs on the
// dispatcher, and so does then.
func (c *Context) ask(to *cdp.Session, method string, args any, then func(json.RawMessage)) {
	c.unanswered++
	to.Send(method, args, func(raw json.RawMessage, _ error) {
		if then != nil {
			then(raw)
		}
		c.unanswered--
		c.answered()
	})
}

func (c *Context) answered() {
	if c.unanswered > 0 {
		return
	}
	done := c.applied
	c.applied = nil
	for _, fn := range done {
		fn()
	}
}

// busyWorker is how long an action waits for a worker that computes. It is no loss: the
// worker takes our commands before the tasks that the action causes.
const busyWorker = 500 * time.Millisecond

// settle makes those who have called SetWatch or Apply wait until the worker has done all that
// was sent to it.
func (w *serviceWorker) settle() {
	c := w.context
	c.unanswered++
	then := sync.OnceFunc(func() {
		c.unanswered--
		c.answered()
	})
	timer := time.AfterFunc(busyWorker, func() { c.browser.conn.Post(then) })
	w.source.cdp.Send("Runtime.runIfWaitingForDebugger", nil, func(json.RawMessage, error) {
		timer.Stop()
		then()
	})
}

// releaseServiceWorker lets a worker go that nobody needs any more, unless one of its
// requests still runs: somebody can have it.
func (b *Browser) releaseServiceWorker(id string, w *serviceWorker) {
	_, _, service, shared := w.context.wants()
	if w.shared {
		service = shared
	}
	if !service && !w.busy() {
		delete(b.serviceWorkers, id)
		w.end()
		letGo(b.root, w.source.cdp)
	}
}

// onServiceWorker runs on the dispatcher. It lets the worker go unless its context needs it.
//
// Earlier means that it ran already when we asked for it.
func (b *Browser) onServiceWorker(c *Context, connection *cdp.Session, info targetInfo, earlier bool) {
	_, _, service, shared := c.wants()
	id, isShared := info.TargetID, info.Type == "shared_worker"
	if !service || isShared && !shared || b.serviceWorkers[id] != nil {
		letGo(b.root, connection)
		return
	}
	w := &serviceWorker{context: c, shared: isShared, source: source{cdp: connection}}
	tell := func(e driver.Event) {
		if !w.shared {
			w.events = append(w.events, e)
		}
	}
	w.source.script = &workerScript{
		id: driver.WorkerID(id), session: connection, large: &b.large, handles: &consoleHandles{session: connection}, tell: tell,
		end: func(world *World) { w.ended = append(w.ended, world.ended) },
	}
	w.net = newNetwork(&w.mu, tell)
	w.net.prefix, w.net.context, w.net.worker = id+"/", c.id, w.source.script.id
	w.net.frameOf = func(*source, *requestEvent) (*frame, bool) { return nil, true }
	b.serviceWorkers[id] = w
	connection.Handle(func(method string, raw json.RawMessage) {
		switch {
		case b.serviceWorkers[id] != w:
			return
		case method == "Inspector.targetReloadedAfterCrash": // it has started again, and waits for every debugger
			connection.Send("Runtime.runIfWaitingForDebugger", nil, nil)
		case method == "Fetch.requestPaused":
			w.change(func() { w.net.onPaused(connection, raw) })
		case method == "Fetch.authRequired":
			watch, _, _, _ := c.wants()
			w.change(func() { w.net.onAuthRequired(connection, watch.Logins, raw) })
		case strings.HasPrefix(method, "Network."):
			watch, _, _, _ := c.wants()
			w.change(func() { w.net.onEvent(&w.source, watch.Requests && !w.shared, method, raw) })
		default:
			w.change(func() { w.onScriptEvent(method, raw) })
		}
		b.releaseServiceWorker(id, w)
	})
	watch, _, _, _ := c.wants()
	// Another session can let a new worker go before it listens. What the browser then repeats
	// is not old.
	w.source.script.hears = !earlier && hears(watch)
	w.change(func() {
		tell(driver.WorkerStarted{Worker: w.source.script.id, Context: c.id, URL: info.URL, Earlier: earlier})
	})
	w.update()
	connection.Send("Runtime.runIfWaitingForDebugger", nil, nil)
}

// update sends the worker what is new for it, and reports whether there was something.
func (w *serviceWorker) update() (sent bool) {
	watch, settings, _, _ := w.context.wants()
	routed := watch
	if w.shared { // it loads its script with the login of the page; Playwright gives it no more
		routed.Intercept, routed.Logins = false, nil
	}
	if routed.Intercept != w.routed.Intercept {
		w.change(func() { w.net.setIntercepting(routed.Intercept) })
	}
	for _, o := range intercepting(&w.source, w.routed, routed) {
		sent = true
		if strings.HasPrefix(o.method, "Fetch.") { // the business of the browser, not of the worker
			w.context.ask(w.source.cdp, o.method, o.args, nil)
			continue
		}
		w.source.cdp.Send(o.method, o.args, nil)
	}
	w.routed = routed
	if args := networkParams(watch); !maps.Equal(args, w.network) { // or it forgets what it keeps
		w.network, sent = args, true
		w.source.cdp.Send("Network.enable", args, nil)
	}
	if hears(watch) && !w.heard && !w.shared {
		w.heard, sent = true, true
		w.source.script.listen(w.change)
	}
	w.mu.Lock()
	w.source.keeps = watch.Bodies > 0
	w.mu.Unlock()
	for _, o := range emulation(serviceWorkerTarget, &w.applied, &settings) {
		w.source.cdp.Send(o.method, o.args, nil)
		sent = true
	}
	w.applied = settings
	return sent
}

// onScriptEvent runs with the lock held.
func (w *serviceWorker) onScriptEvent(method string, raw json.RawMessage) {
	script := w.source.script
	if method != "Runtime.consoleAPICalled" {
		script.onEvent(method, raw)
		return
	}
	watch, _, _, _ := w.context.wants()
	e := decode[consoleEvent](raw)
	if !watch.Console || !script.hears {
		script.handles.forget(e.objects()...)
		return
	}
	m := driver.Console{Lost: true}
	if raw != nil {
		m = e.message(script.handles, script.world)
	}
	m.Worker = script.id
	script.tell(m)
}

func (w *serviceWorker) busy() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.net.busy()
}

// end tells that nobody will hear more of the requests that run.
func (w *serviceWorker) end() {
	w.change(func() {
		w.net.abandon(func(*hop) bool { return true })
		w.source.script.gone()
	})
}

func (w *serviceWorker) change(fn func()) {
	w.mu.Lock()
	fn()
	events, ended := w.events, w.ended
	w.events, w.ended = nil, nil
	w.mu.Unlock()
	if len(events) > 0 {
		w.context.browser.options.Sink("", events...)
	}
	for _, c := range ended {
		close(c)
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
