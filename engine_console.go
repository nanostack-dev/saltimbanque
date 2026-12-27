package saltimbanque

import (
	"slices"
	"strings"
	"sync"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

func (p *Page) owner() *Browser { return p.browser }

// watch tells the driver what somebody wants to know, and askAbout who listens now.
// browserState.mu is held.
func (p *Page) watch() {
	p.tellWatch()
	p.context.watchWorkers() // the page hears those in front of it
}

func (p *Page) tellWatch() {
	p.notify()
	if !p.hidden {
		p.driver.SetWatch(p.wanted(), nil)
	}
}

func (p *Page) wanted() driver.Watch {
	own, all := &p.on, &p.context.on
	always := p.held || p.config().history
	intercept := p.routes.wanted() || p.context.routes.wanted()
	sockets, messages := p.sockets.wanted(p.held, len(p.context.hars) > 0)
	return driver.Watch{
		Sockets: sockets, SocketMessages: messages,
		Intercept: intercept, Logins: p.context.wantedLogins(),
		Console: always || p.context.traced.Load() != nil || len(p.contentTags) > 0 || workerHeard(p.workers) ||
			own.console.heard() || all.console.heard() || own.pageError.heard() || all.pageError.heard() || all.uncaught.heard(),
		Requests: always || intercept || own.trafficHeard() || p.context.requestsWanted() || len(p.requestLookouts)+len(p.responseLookouts) > 0,
		Choosers: p.choosing > 0 || own.chooser.heard(),
		Bodies:   p.context.bodies(p.held || p.leases > 0 || len(p.responseLookouts) > 0, &own.traffic, &all.traffic),
	}
}

func (c *BrowserContext) owner() *Browser { return c.browser }

func (c *BrowserContext) watch() {
	for _, p := range c.pages {
		p.tellWatch()
	}
	c.watchWorkers()
}

// watchWorkers tells what somebody wants to know of the service workers. One that the
// program can have stays, or it would end when nobody listens any more.
func (c *BrowserContext) watchWorkers() {
	wanted := driver.Watch{
		Console: workerHeard(c.workers) || c.on.console.heard() ||
			slices.ContainsFunc(c.pages, func(p *Page) bool { return p.on.console.heard() }),
		Workers: c.follows || c.onWorker.heard() || slices.ContainsFunc(c.workers, func(w *Worker) bool { return w.kept }),
	}
	if intercept := c.routes.wanted(); intercept || c.logins != nil || c.requestsWanted() {
		wanted.Requests, wanted.Bodies = true, c.bodies(false, &c.on.traffic)
		wanted.Intercept, wanted.Logins = intercept, c.wantedLogins()
	}
	if wanted != c.watched {
		c.watched = wanted
		told := make(chan struct{})
		c.telling.Store(&told)
		c.driver.SetWatch(wanted, func() {
			close(told)
			c.telling.CompareAndSwap(&told, nil)
		})
	}
}

// historyLimit is how many messages, and how many errors, a page keeps. As in Playwright.
const historyLimit = 200

func (p *Page) onConsoleMessage(e driver.Console) {
	if e.Lost {
		publish(p, &p.on.console, &p.context.on.console, messageCalls, tooManyBytes, ConsoleMessage{})
		return
	}
	if fn := p.contentTags[e.Text]; fn != nil && e.Type == "debug" { // it has no arguments to release
		fn()
		return
	}
	w := findWorker(p.workers, e.Worker)
	m := newMessage(e, p, w)
	p.traceMessage(m)
	if p.config().history {
		p.memory.console.add(m.withoutArgs(), historyLimit)
	}
	topics := []*topic[func(ConsoleMessage)]{&p.on.console, &p.context.on.console}
	if w != nil {
		topics = append([]*topic[func(ConsoleMessage)]{&w.console}, topics...)
	}
	fresh := w != nil && w.fresh
	if !p.hidden && (p.held || fresh || slices.ContainsFunc(topics, (*topic[func(ConsoleMessage)]).heard)) {
		m.tell(&p.callbacks, func() func() {
			find := func() func() { return callAll(m, topics...) }
			if fresh {
				return w.later(find)
			}
			return find()
		})
	}
	m.args.done()
}

func newMessage(e driver.Console, p *Page, w *Worker) ConsoleMessage {
	m := ConsoleMessage{Type: e.Type, Text: cutText(e.Text), URL: cutText(e.URL), Line: e.Line, Column: e.Column, Time: e.Time, Page: p, Worker: w}
	m.args = &messageArgs{release: e.Release, users: 1}
	var at home = w
	if w == nil {
		at = p.main
		if f := p.frameIDs[e.Frame]; f != nil {
			at = f
		}
	}
	for _, v := range e.Args {
		m.args.handles = append(m.args.handles, &JSHandle{home: at, world: e.World, value: v})
	}
	return m
}

// tell queues a call of functions, and lets the arguments go after it.
func (m ConsoleMessage) tell(q *callbackQueue, find func() func()) {
	m.args.use()
	if !q.add(messageCalls, len(m.Text)+len(m.URL), func() func() {
		call := find()
		return func() {
			defer m.args.done()
			call()
		}
	}) {
		m.args.done()
	}
}

func (m ConsoleMessage) withoutArgs() ConsoleMessage {
	m.args = nil
	return m
}

// messageArgs are the arguments of a message. The browser keeps their objects until all
// functions have returned, and longer for a program that has asked for them.
type messageArgs struct {
	handles []*JSHandle
	release func() // nil without an object

	mu    sync.Mutex
	users int
	kept  bool
}

func (a *messageArgs) use() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.users++
}

func (a *messageArgs) done() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.users--; a.users > 0 || a.kept || a.release == nil {
		return
	}
	for _, h := range a.handles {
		h.released.Store(h.value.Object != nil)
	}
	a.release()
}

func (a *messageArgs) keep() []*JSHandle {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.kept = a.kept || a.users > 0
	return slices.Clone(a.handles)
}

func (p *Page) onException(e driver.Exception) {
	if e.Lost {
		p.tellUncaught(PageError{Message: "an error whose text is too long to keep", Page: p})
		publish(p, &p.on.pageError, &p.context.on.pageError, errorCalls, tooManyBytes, PageError{})
		return
	}
	m := PageError{Name: cutText(e.Name), Message: cutText(e.Message), Stack: cutText(e.Stack), URL: cutText(e.URL), Line: e.Line, Column: e.Column, Page: p}
	p.traceError(m)
	whole := m
	whole.Name, whole.Message = e.Name, e.Message
	p.tellUncaught(whole)
	if p.config().history {
		p.memory.errors.add(m, historyLimit)
	}
	publish(p, &p.on.pageError, &p.context.on.pageError, errorCalls, len(m.Name)+len(m.Message)+len(m.Stack)+len(m.URL), m)
}

// tellUncaught gives the whole text, because nobody recognises half a secret at its end.
func (p *Page) tellUncaught(e PageError) {
	if p.hidden {
		return
	}
	for _, h := range p.context.on.uncaught.hooks {
		h.call(e)
	}
}

// cutText shortens a text of the page. It copies, so that the whole text can go.
func cutText(s string) string {
	if len(s) <= maxCallbackText {
		return s
	}
	return strings.ToValidUTF8(strings.Clone(s[:maxCallbackText]), "")
}
