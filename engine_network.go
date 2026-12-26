package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

const (
	// bodyLimit is how much content each renderer keeps while somebody can ask for it.
	bodyLimit = 20 << 20
	// requestLimit is how many requests a page keeps with the option History. As in
	// Playwright.
	requestLimit = 100
)

// traffic are the functions that listen to requests.
type traffic struct {
	request  topic[func(*Request)]
	response topic[func(*Response)]
	finished topic[func(*Request)]
	failed   topic[func(*Request)]
}

func (t *traffic) trafficHeard() bool {
	return t.request.heard() || t.response.heard() || t.finished.heard() || t.failed.heard()
}

// bodies returns how much content must be kept for the functions, which can ask for the
// body of what they get.
func (c *BrowserContext) bodies(needed bool, list ...*traffic) int64 {
	if c.cfg.keepBodies > 0 {
		return c.cfg.keepBodies
	}
	needed = needed || c.contentsWanted()
	for _, t := range list {
		needed = needed || t.response.heard() || t.finished.heard()
	}
	if needed {
		return bodyLimit
	}
	return 0
}

// watching returns a channel that closes when the page tells everything that is wanted
// now. browserState.mu is held.
func (p *Page) watching() <-chan struct{} {
	ready := make(chan struct{})
	p.driver.SetWatch(p.wanted(), func() { close(ready) })
	return ready
}

// onTraffic applies what happens to a request. p is nil for a service worker.
// browserState.mu is held.
func (b *Browser) onTraffic(p *Page, e driver.Event) {
	switch e := e.(type) {
	case driver.RequestStarted:
		b.onRequestStarted(p, e)
	case driver.ResponseStarted:
		if r := b.traffic[e.ID]; r != nil {
			r.response = newResponse(r, e)
			r.tellResponse()
		}
	case driver.HeadersKnown:
		if r := b.traffic[e.ID]; r != nil {
			r.sent, r.known = newHeader(e.Request), true
			if r.response != nil {
				r.response.received, r.response.headerBytes = newHeader(e.Response), e.ResponseSize
			}
			r.turn()
		}
	case driver.RequestEnded:
		if r := b.traffic[e.ID]; r != nil {
			r.ended, r.pending, r.failure, r.took, r.size = true, e.Redirected, e.Failure, e.At, e.Size
			if r.response != nil && r.response.copying {
				r.response.copy()
			}
			r.tellEnd()
		}
		if p != nil && e.Navigation != "" {
			p.onDocumentEnded(e)
		}
	}
}

func (b *Browser) onRequestStarted(p *Page, e driver.RequestStarted) {
	c := b.contexts[e.Context]
	if p != nil {
		c = p.context
	}
	if c == nil {
		return // it is being closed
	}
	r := &Request{
		context: c, page: p, id: e.ID, kind: e.Type, navigation: e.Navigation != "", worker: findWorker(c.workers, e.Worker), start: e.Start, took: -1, size: -1,
		silent: strings.HasSuffix(e.URL, "/favicon.ico") || strings.HasPrefix(e.URL, "data:"), held: e.Route != nil,
	}
	r.asked.Store(&question{url: e.URL, method: e.Method, headers: newHeader(e.Headers), body: e.Body, hasBody: e.HasBody})
	if from := b.traffic[e.RedirectedFrom]; from != nil {
		r.from, from.to, from.pending = from, r, false
		r.silent = r.silent || from.silent
		from.turn()
	}
	b.traffic[e.ID] = r
	if p != nil {
		r.frame = p.frameIDs[e.Frame]
	}
	if p != nil && r.navigation {
		p.requests[e.Navigation] = r
		if r.frame != nil {
			r.frame.requested(e.Navigation, r)
		}
	}
	if e.Route != nil {
		defer r.answer(e.Route)
	}
	if r.silent {
		return
	}
	size := len(e.URL) + len(e.Body)
	if p == nil {
		publishShared(c, &c.on.request, size, r)
		return
	}
	if c.cfg.history {
		p.memory.requests.add(r, requestLimit)
	}
	look(p.requestLookouts, r)
	publish(p, &p.on.request, &c.on.request, requestCalls, size, r)
}

func newResponse(r *Request, e driver.ResponseStarted) *Response {
	return &Response{
		request: r, status: e.Status, statusText: e.StatusText, headers: newHeader(e.Headers), protocol: e.Protocol,
		remoteAddr: e.RemoteAddr, tls: (*TLSInfo)(e.TLS), fromServiceWorker: e.FromServiceWorker, timing: e.Timing, content: e.Content,
	}
}

func (r *Request) tellResponse() {
	r.turn()
	p, c := r.page, r.context
	switch {
	case r.silent:
	case p == nil:
		publishShared(c, &c.on.response, len(r.URL()), r.response)
	default:
		look(p.responseLookouts, r.response)
		publish(p, &p.on.response, &c.on.response, requestCalls, len(r.URL()), r.response)
	}
}

func (r *Request) tellEnd() {
	r.turn()
	topicOf := func(t *traffic) *topic[func(*Request)] {
		if r.failure != "" {
			return &t.failed
		}
		return &t.finished
	}
	p, c := r.page, r.context
	switch {
	case r.silent:
	case p == nil:
		publishShared(c, topicOf(&c.on.traffic), len(r.URL()), r)
	default:
		publish(p, topicOf(&p.on.traffic), topicOf(&c.on.traffic), requestCalls, len(r.URL()), r)
	}
}

// turn wakes those who wait for the request, and forgets it when nothing more can come.
func (r *Request) turn() {
	if r.changed != nil {
		close(r.changed)
		r.changed = nil
	}
	if r.ended && r.known && !r.pending {
		r.context.browser.forget(r)
	}
}

// forget is for a request about which nothing more comes. browserState.mu is held.
func (b *Browser) forget(r *Request) {
	delete(b.traffic, r.id)
	for _, tell := range r.context.recorders {
		if !r.silent {
			(*tell)(r)
		}
	}
}

// record gives each request to fn as soon as nothing can change about it any more, unlike
// the functions of the program, which hear of its end. fn runs with browserState.mu held
// and must not wait. stop returns the requests that still run.
func (c *BrowserContext) record(fn func(*Request)) (stop func() []*Request) {
	mu := &c.browser.mu
	mu.Lock()
	defer mu.Unlock()
	entry := &fn
	c.recorders = append(c.recorders, entry)
	c.watch()
	return func() (open []*Request) {
		mu.Lock()
		defer mu.Unlock()
		c.recorders = without(c.recorders, entry)
		c.watch()
		return c.running()
	}
}

// running returns the requests that have not ended. browserState.mu is held.
func (c *BrowserContext) running() (open []*Request) {
	for _, r := range c.browser.traffic {
		if r.context == c && !r.silent {
			open = append(open, r)
		}
	}
	slices.SortFunc(open, func(a, b *Request) int { return a.start.Compare(b.start) })
	return open
}

func (c *BrowserContext) requestsWanted() bool { return c.on.trafficHeard() || len(c.recorders) > 0 }

// forgetRequests is for a page or a context that is gone. browserState.mu is held.
func (b *Browser) forgetRequests(gone func(*Request) bool) {
	for _, r := range b.traffic {
		if gone(r) {
			b.forget(r)
		}
	}
}

// onDocumentEnded notes the end of the request for a document.
func (p *Page) onDocumentEnded(e driver.RequestEnded) {
	if e.Failure == "" {
		return // its document commits, or has done so
	}
	delete(p.requests, e.Navigation)
	for _, f := range p.frameIDs {
		if f.pending != nil && f.pending.id == e.Navigation {
			if !e.Canceled {
				f.failed[e.Navigation] = true
			}
			f.abort(e.Navigation, e.Failure, e.Canceled)
			break
		}
	}
}

// newHeader reads headers as the browser reports them: several of one name are one
// value, with a line for each.
func newHeader(h map[string]string) http.Header {
	if h == nil {
		return nil
	}
	out := make(http.Header, len(h))
	for name, lines := range h {
		for value := range strings.SplitSeq(lines, "\n") {
			out.Add(name, strings.TrimSpace(value))
		}
	}
	return out
}

// lookout sees all requests, or all responses, while somebody waits for one of them.
type lookout[T any] struct {
	seen []T           // that nobody has looked at; browserState.mu guards it
	more chan struct{} // holds one token after something was seen
}

func look[T any](list []*lookout[T], value T) {
	for _, l := range list {
		l.seen = append(l.seen, value)
		select {
		case l.more <- struct{}{}:
		default:
		}
	}
}

// wanted says what waitFor looks for.
type wanted[T any] struct {
	name    string
	pattern any // of the address, or a func(T) bool
	address func(T) string
	keep    func(T) // runs for the one that is found, with browserState.mu held
}

func (w *wanted[T]) matcher(p *Page) (func(context.Context, T) (bool, error), error) {
	switch v := w.pattern.(type) {
	case func(T) bool:
		if v != nil {
			return func(_ context.Context, value T) (bool, error) { return v(value), nil }, nil
		}
	case string, Regex, func(string) bool:
		match, err := p.urlMatcher(v)
		return func(ctx context.Context, value T) (bool, error) { return match(ctx, w.address(value)) }, err
	}
	return nil, fmt.Errorf("%w: a %s is found by an address pattern or a %T, not by %T", ErrInvalid, w.name, (func(T) bool)(nil), w.pattern)
}

// waitFor runs action and returns the first thing that matches from its start on.
func waitFor[T any](ctx context.Context, p *Page, list *[]*lookout[T], w wanted[T], action func(context.Context) error) (value T, err error) {
	err = p.around(ctx, w.op(), patternText(w.pattern), func(ctx context.Context) error {
		value, err = lookOut(ctx, p, list, w, action)
		return err
	})
	return value, err
}

func (w wanted[T]) op() string { return "wait for a " + w.name }

func lookOut[T any](ctx context.Context, p *Page, list *[]*lookout[T], w wanted[T], action func(context.Context) error) (T, error) {
	var none T
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	fail := func(err error) (T, error) {
		reason := ""
		if errors.Is(err, context.DeadlineExceeded) {
			reason = "no such " + w.name + " came"
		}
		return none, p.fail(w.op(), patternText(w.pattern), ErrExpectation, reason, err)
	}
	match, err := w.matcher(p)
	if err != nil {
		return fail(err)
	}
	l := &lookout[T]{more: make(chan struct{}, 1)}
	mu := &p.browser.mu
	mu.Lock()
	*list = append(*list, l)
	ready := p.watching()
	mu.Unlock()
	defer func() {
		mu.Lock()
		defer mu.Unlock()
		*list = without(*list, l)
		p.watch()
	}()
	select {
	case <-ready:
	case <-ctx.Done():
		return fail(ctx.Err())
	}
	var value T
	found := make(chan struct{})
	go func() {
		defer close(found)
		err = errNoReturn
		value, err = l.find(ctx, p, match, w.keep)
	}()
	if action != nil {
		if failed := action(ctx); failed != nil {
			cancel()
			<-found // the functions of the program do not run any more
			return none, failed
		}
	}
	if <-found; err != nil {
		return fail(err)
	}
	p.awaitCopies(ctx)
	return value, nil
}

// find returns the first thing that matches. It runs beside the action that causes it, so
// that keep comes in time: the page can leave at once.
func (l *lookout[T]) find(ctx context.Context, p *Page, match func(context.Context, T) (bool, error), keep func(T)) (T, error) {
	var none T
	mu := &p.browser.mu
	for {
		mu.Lock()
		seen, gone := l.seen, p.gone
		l.seen = nil
		mu.Unlock()
		for _, value := range seen {
			if ok, err := match(ctx, value); err != nil {
				return none, err
			} else if ok {
				mu.Lock()
				defer mu.Unlock()
				keep(value)
				return value, nil
			}
		}
		switch {
		case gone != nil:
			return none, gone
		case ctx.Err() != nil:
			return none, ctx.Err()
		}
		select {
		case <-l.more:
		case <-p.goneCh:
		case <-ctx.Done():
		}
	}
}

// keep copies the content into this process, where it stays. The browser would drop it when
// the page leaves, or when nobody else needs any. browserState.mu is held.
func (r *Response) keep() {
	if r.content == nil || r.loaded || r.copying {
		return
	}
	r.copying = true
	r.request.page.leases++
	if r.request.ended {
		r.copy()
	}
}

// copy asks for the content. browserState.mu is held.
func (r *Response) copy() {
	p := r.request.page
	p.copies++
	copied := func(body []byte, err error) {
		mu := &p.browser.mu
		mu.Lock()
		defer mu.Unlock()
		if err == nil { // or whoever reads the body tries again and gets the error
			r.body, r.loaded = body, true
		}
		r.copying = false
		p.leases--
		p.copies--
		p.watch()
		r.request.turn()
		p.notify()
	}
	if r.request.failure != "" {
		go copied(nil, errors.New(r.request.failure))
		return
	}
	r.content.Read(copied)
}

// awaitCopies waits for content that is on its way. A navigation would overtake it, and the
// next command of the program can be one. None comes while a dialog is open.
func (p *Page) awaitCopies(ctx context.Context) {
	_ = p.await(ctx, func() bool { return p.copies == 0 || p.dialog != nil })
}

// keepBodies makes the page keep all content until release.
func (p *Page) keepBodies(ctx context.Context) (release func(), err error) {
	mu := &p.browser.mu
	mu.Lock()
	p.leases++
	ready := p.watching()
	mu.Unlock()
	release = func() {
		mu.Lock()
		defer mu.Unlock()
		p.leases--
		p.watch()
	}
	select {
	case <-ready:
		return release, nil
	case <-ctx.Done():
		release()
		return nil, ctx.Err()
	}
}
