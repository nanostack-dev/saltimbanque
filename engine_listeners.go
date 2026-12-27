package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
)

// hook is one function that listens.
type hook[F any] struct {
	call    F
	stopped atomic.Bool
}

// topic holds the functions that listen to one kind of event, oldest first.
// browserState.mu guards it.
type topic[F any] struct{ hooks []*hook[F] }

func (t *topic[F]) heard() bool { return len(t.hooks) > 0 }

// topics are the events of one page, or those of all pages of a context.
type topics struct {
	page     topic[func(*Page)] // a popup of the page, or a new page of the context
	closed   topic[func(*Page)]
	crashed  topic[func(*Page)]
	domReady topic[func(*Page)]
	loaded   topic[func(*Page)]
	console  topic[func(ConsoleMessage)]
	worker   topic[func(*Worker)] // of a page only

	frameAttached, frameNavigated, frameDetached topic[func(*Frame)]

	pageError    topic[func(PageError)]
	uncaught     topic[func(PageError)] // of a context only: called at once, so it neither blocks nor calls the page
	dialog       topic[func(*Dialog) error]
	dialogClosed topic[func(*Dialog)]
	download     topic[func(*Download)]
	chooser      topic[func(*FileChooser)] // of a page only
	traffic
}

// listen adds a function. changed runs with browserState.mu held after each change of
// the topic, over is closed when the last event was heard.
func listen[F any](t *topic[F], fn F, of listened, over <-chan struct{}) *Listener {
	h, mu := &hook[F]{call: fn}, &of.owner().mu
	mu.Lock()
	defer mu.Unlock()
	t.hooks = append(slices.Clip(t.hooks), h) // others may read the old list
	of.watch()
	return &Listener{of: of, over: over, stop: func() {
		h.stopped.Store(true)
		mu.Lock()
		defer mu.Unlock()
		t.hooks = without(slices.Clone(t.hooks), h)
		of.watch()
	}}
}

// listened is a page or a context that functions listen to.
type listened interface {
	owner() *Browser
	watch() // tells the driver what is wanted; browserState.mu is held
	around(ctx context.Context, op, target string, run func(context.Context) error) error
	failNext(err error) error
}

// kinds of calls, as the note about dropped ones names them.
const (
	messageCalls  = "messages"
	errorCalls    = "errors"
	downloadCalls = "downloads"
	chooserCalls  = "file choosers"
	loadCalls     = "load events"
	dialogCalls   = "dialogs"
	frameCalls    = "events of frames"
	requestCalls  = "events of requests"
	socketCalls   = "events of WebSockets"
	protocolCalls = "events of the protocol"
)

// publish calls the functions of a page soon, and then those of its context. size is that
// of the texts in value. browserState.mu is held.
func publish[E any](p *Page, own, shared *topic[func(E)], kind string, size int, value E) {
	if p.hidden || !p.held && !own.heard() && !shared.heard() {
		return
	}
	p.callbacks.add(kind, size, func() func() { return callAll(value, own, shared) })
}

// must is publish for an event that a page sends once. It is never dropped.
func must[E any](p *Page, own, shared *topic[func(E)], value E) {
	if !p.hidden {
		p.callbacks.must(func() func() { return callAll(value, own, shared) })
	}
}

// publishShared is publish for something that belongs to no page.
func publishShared[E any](c *BrowserContext, t *topic[func(E)], size int, value E) {
	if t.heard() {
		c.callbacks.add(requestCalls, size, func() func() { return callAll(value, t) })
	}
}

// callAll returns a call of all functions that listen now. browserState.mu is held.
func callAll[E any](value E, list ...*topic[func(E)]) func() {
	var hooks []*hook[func(E)]
	for _, t := range list {
		hooks = append(hooks, t.hooks...)
	}
	return func() {
		for _, h := range hooks {
			if !h.stopped.Load() {
				h.call(value)
			}
		}
	}
}

// What a page may leave waiting for the functions of the user. A page can write
// faster than any function reads.
const (
	maxCallbacks     = 1000
	maxCallbackBytes = 4 << 20
	maxCallbackText  = 64 << 10
	tooManyBytes     = -1 // the size of a call that is always dropped
)

// callbackQueue runs the functions of the user one after the other, away from the
// dispatcher, so that they may call the page. It keeps no goroutine when idle.
// Once it is full it takes nothing until it is empty, and then tells how many calls
// were missed.
type callbackQueue struct {
	tell func(kind string, count int) // about calls that were dropped

	mu      sync.Mutex
	pending []callback
	bytes   int
	missed  map[string]int // by kind; nil unless calls were dropped
	running bool
	held    bool // until release
}

type callback struct {
	// find returns the call. It runs with browserState.mu held: when the event comes, or,
	// while the queue is held, at its release.
	find  func() func()
	run   func()
	bytes int
}

// add queues a call that holds texts of this many bytes. It reports false for one that is
// dropped.
func (q *callbackQueue) add(kind string, bytes int, find func() func()) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.missed != nil || len(q.pending) >= maxCallbacks || bytes == tooManyBytes || len(q.pending) > 0 && q.bytes+bytes > maxCallbackBytes {
		if q.missed == nil {
			q.missed = map[string]int{}
		}
		q.missed[kind]++
		q.start()
		return false
	}
	q.put(callback{find: find, bytes: bytes})
	return true
}

// must queues a call that is not dropped, whatever waits.
func (q *callbackQueue) must(find func() func()) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.put(callback{find: find})
}

// mustRun is must for a call that has no functions to look up.
func (q *callbackQueue) mustRun(run func()) { q.must(func() func() { return run }) }

// flush waits for the calls that are in the queue now. None of them may call it.
func (q *callbackQueue) flush() {
	over := make(chan struct{})
	q.mustRun(func() { close(over) })
	<-over
}

func (q *callbackQueue) put(c callback) {
	if !q.held {
		c.run = c.find()
	}
	q.pending = append(q.pending, c)
	q.bytes += c.bytes
	q.start()
}

func (q *callbackQueue) start() {
	if !q.running && !q.held {
		q.running = true
		go q.run()
	}
}

// release ends the time in which calls wait for functions that are still to come.
func (q *callbackQueue) release() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.held = false
	for i := range q.pending {
		q.pending[i].run = q.pending[i].find()
	}
	if len(q.pending) > 0 || q.missed != nil {
		q.start()
	}
}

func (q *callbackQueue) run() {
	idle := false
	defer func() {
		if !idle { // a function has ended the goroutine, as t.Fatal does
			go q.run()
		}
	}()
	for {
		q.mu.Lock()
		if len(q.pending) == 0 && q.missed == nil {
			q.running, idle = false, true
			q.mu.Unlock()
			return
		}
		if len(q.pending) == 0 {
			lost := q.missed
			q.missed = nil
			q.mu.Unlock()
			for kind, count := range lost {
				q.tell(kind, count)
			}
			continue
		}
		next := q.pending[0]
		q.pending = q.pending[1:]
		q.bytes -= next.bytes
		q.mu.Unlock()
		next.run()
	}
}

// tellMissed says that the functions were too slow: to the functions themselves if they
// get texts, or else to the log and the next step that fails.
func (p *Page) tellMissed(kind string, count int) {
	note := missedNote(kind, count)
	mu := &p.browser.mu
	mu.Lock()
	var tell func()
	switch kind {
	case messageCalls:
		tell = callAll(ConsoleMessage{Type: "warning", Text: note, Page: p}, &p.on.console, &p.context.on.console)
	case errorCalls:
		tell = callAll(PageError{Message: note, Page: p}, &p.on.pageError, &p.context.on.pageError)
	}
	mu.Unlock()
	if tell != nil {
		tell()
		return
	}
	p.remark(note)
}

func (c *BrowserContext) tellMissed(kind string, count int) {
	c.browser.log.Warn(missedNote(kind, count))
}

func missedNote(kind string, count int) string {
	return fmt.Sprintf("%d %s were dropped: the page made more than can wait for a function", count, kind)
}

// errNoReturn is why a function of the program gave no answer.
var errNoReturn = errors.New("the function has ended its goroutine, as t.Fatal does")

// remark keeps something that no error tells: for the log, and as the note of the next
// step that fails.
func (p *Page) remark(note string) {
	p.browser.log.Warn(p.context.hide(note))
	p.browser.mu.Lock()
	defer p.browser.mu.Unlock()
	if p.remarks == "" { // the first one is the cause of the others
		p.remarks = note
	}
}

// met lets the functions hear what the page has done so far. browserState.mu is held.
func (p *Page) met() {
	p.held = false
	p.callbacks.release()
	close(p.introduced)
	p.watch()
}

// use notes that somebody uses a page before all functions have met it, see askAbout.
func (p *Page) use() {
	select {
	case <-p.introduced:
		return
	default:
	}
	p.browser.mu.Lock()
	defer p.browser.mu.Unlock()
	p.used = true
	p.notify()
}

// introduce lets the program meet a page that can be used now, before it hears anything
// else of it. First comes the opener, on the queue of its other functions, then the
// context. A function that ends its goroutine counts as one that has returned.
// browserState.mu is held.
func (p *Page) introduce() {
	c := p.context
	meet := func() {
		mu := &p.browser.mu
		defer func() {
			mu.Lock()
			defer mu.Unlock()
			p.met()
		}()
		mu.Lock()
		call := callAll(p, &c.on.page)
		mu.Unlock()
		call()
	}
	if o := p.opener; o != nil && o.on.page.heard() {
		o.callbacks.must(func() func() {
			call := callAll(p, &o.on.page)
			return func() {
				defer func() { go meet() }()
				call()
			}
		})
		return
	}
	go meet()
}
