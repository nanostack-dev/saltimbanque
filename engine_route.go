package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// routes are those of a page or of a context. browserState.mu guards them.
type routes struct {
	list    []*rule // oldest first
	waiting int     // requests that have no decision yet: the browser must not let them go
	running int     // handlers
	idle    chan struct{}
}

// wanted reports whether requests have to wait for a decision.
func (r *routes) wanted() bool { return len(r.list) > 0 || r.waiting > 0 }

// rule is one call of Route.
type rule struct {
	of      routed
	name    string
	matches urlMatcher
	handler RouteHandler
	times   int // that are left
}

// routed is a page or a context.
type routed interface {
	scripted
	ownRoutes() *routes
	routeMatcher(pattern any) (urlMatcher, error)
	applied() []<-chan struct{} // closed when the driver has what watch would tell it
}

func (p *Page) ownRoutes() *routes { return &p.routes }

func (p *Page) routeMatcher(pattern any) (urlMatcher, error) { return p.context.urlMatcher(pattern) }

func (p *Page) applied() []<-chan struct{} { return []<-chan struct{}{p.watching()} }

func (c *BrowserContext) ownRoutes() *routes { return &c.routes }

func (c *BrowserContext) routeMatcher(pattern any) (urlMatcher, error) { return c.urlMatcher(pattern) }

func (c *BrowserContext) applied() []<-chan struct{} {
	c.watch()
	var list []<-chan struct{}
	if told := c.telling.Load(); told != nil {
		list = append(list, *told)
	}
	for _, p := range c.pages {
		if !p.hidden && p.gone == nil {
			list = append(list, p.watching())
		}
	}
	return list
}

func addRoute(ctx context.Context, to routed, pattern any, handler RouteHandler, opts []RouteOption) (*Listener, error) {
	r := &rule{of: to, name: patternText(pattern), handler: handler}
	return r.start(ctx, "route", func() (err error) {
		if handler == nil {
			return fmt.Errorf("%w: a route needs a handler", ErrInvalid)
		}
		cfg := routeConfig{times: math.MaxInt}
		for _, o := range opts {
			o.applyRoute(&cfg)
		}
		if cfg.err != nil {
			return fmt.Errorf("%w: %w", ErrInvalid, cfg.err)
		}
		r.times = cfg.times
		r.matches, err = to.routeMatcher(pattern)
		return err
	})
}

// start puts the rule in force. prepare completes it and says what is wrong with it.
func (r *rule) start(ctx context.Context, op string, prepare func() error) (*Listener, error) {
	to := r.of
	err := to.do(ctx, op, r.name, func(ctx context.Context) error {
		if err := prepare(); err != nil {
			return err
		}
		own, mu := to.ownRoutes(), &to.owner().mu
		mu.Lock()
		own.list = append(own.list, r)
		told := to.applied()
		mu.Unlock()
		gone, end := to.over()
		for _, c := range told {
			select {
			case <-c:
			case <-gone:
			case <-ctx.Done():
				r.remove()
				return ctx.Err()
			}
		}
		select {
		case <-gone: // the driver answers for a page that is gone too
			r.remove()
			return end
		default:
			return nil
		}
	})
	if err != nil {
		return nil, err
	}
	gone, _ := to.over()
	return &Listener{of: to, over: gone, stop: r.remove}, nil
}

func (r *rule) remove() {
	mu := &r.of.owner().mu
	mu.Lock()
	defer mu.Unlock()
	r.drop()
}

// drop takes the rule out of the list. browserState.mu is held.
func (r *rule) drop() {
	own := r.of.ownRoutes()
	own.list = without(own.list, r)
	r.of.watch()
}

func removeRoutes(ctx context.Context, of routed) error {
	return of.do(ctx, "remove routes", "", func(ctx context.Context) error {
		own, mu := of.ownRoutes(), &of.owner().mu
		mu.Lock()
		own.list = nil
		of.watch()
		if own.running > 0 && own.idle == nil {
			own.idle = make(chan struct{})
		}
		idle := own.idle
		mu.Unlock()
		if idle == nil {
			return nil
		}
		select {
		case <-idle:
			return nil
		case <-ctx.Done():
			return phase("a handler has not returned", ctx.Err())
		}
	})
}

// takes reports whether the rule is about the request, and counts it then.
func (r *rule) takes(q *Request) bool {
	if ok, err := r.matches(context.Background(), q.URL()); err != nil || !ok {
		return false
	}
	own, mu := r.of.ownRoutes(), &r.of.owner().mu
	mu.Lock()
	defer mu.Unlock()
	if !slices.Contains(own.list, r) {
		return false // it was taken away since the request came
	}
	if r.times--; r.times == 0 {
		r.drop()
	}
	own.running++
	return true
}

func (r *rule) done() {
	own, mu := r.of.ownRoutes(), &r.of.owner().mu
	mu.Lock()
	defer mu.Unlock()
	if own.running--; own.running == 0 && own.idle != nil {
		close(own.idle)
		own.idle = nil
	}
}

// answer finds out what becomes of a request that waits. browserState.mu is held.
func (r *Request) answer(held driver.Route) {
	if r.silent {
		_ = held.Abort("aborted", nil) // a known reason
		return
	}
	var rules []*rule
	of := routed(r.context)
	if r.page != nil {
		of = r.page
		rules = newestFirst(rules, r.page.routes.list)
	}
	rules = newestFirst(rules, r.context.routes.list)
	of.ownRoutes().waiting++
	go func() {
		defer func() { // also when a handler ends the goroutine
			mu := &r.context.browser.mu
			mu.Lock()
			defer mu.Unlock()
			own := of.ownRoutes()
			if own.waiting--; !own.wanted() {
				of.watch()
			}
		}()
		route := &Route{request: r, held: held}
		if route.run(rules); route.open {
			_ = r.wait(context.Background(), "", func() bool { return r.ended })
		}
	}()
}

func newestFirst(to, list []*rule) []*rule {
	for _, r := range slices.Backward(list) {
		to = append(to, r)
	}
	return to
}

// run asks one rule after the other until one has decided.
func (r *Route) run(rules []*rule) {
	for _, rule := range rules {
		if rule.takes(r.request) && !r.ask(rule) {
			return
		}
	}
	if err := r.Continue(context.Background()); err != nil && r.request.goneNow() == nil {
		r.giveUp("the changes of the routes: " + err.Error())
	}
}

// leave gives the request no answer. It ends when the page gives it up.
func (r *Route) leave() {
	mu := &r.request.context.browser.mu
	mu.Lock()
	defer mu.Unlock()
	if r.verdict == nil {
		r.verdict, r.open = errHandled, true
	}
}

type routeKey struct{}

// ask runs the handler of a rule. It reports whether the next rule has to decide.
func (r *Route) ask(rule *rule) (next bool) {
	ctx, cancel := context.WithTimeout(context.WithValue(context.Background(), routeKey{}, r), r.request.context.cfg.actionTimeout)
	defer cancel()
	go func() {
		select {
		case <-r.request.gone():
			cancel()
		case <-ctx.Done(): // the handler can go on all the same
			r.expire(ctx, rule)
		}
	}()
	err := errNoReturn
	defer func() {
		r.expire(ctx, rule)
		next = r.judge(rule, err)
		rule.done()
	}()
	err = rule.handler(ctx, r)
	return
}

var (
	errTooLate   = fmt.Errorf("%w: the request was aborted, because the route took too long", ErrInvalid)
	errUndecided = errors.New("the handler has returned without a decision: call Fulfill, Continue, Fallback or Abort")
)

// expire aborts the request when the time of the handler is over.
func (r *Route) expire(ctx context.Context, rule *rule) {
	q := r.request
	mu := &q.context.browser.mu
	mu.Lock()
	late := r.verdict == nil && errors.Is(ctx.Err(), context.DeadlineExceeded)
	if late {
		r.end(errTooLate)
	}
	mu.Unlock()
	if late {
		q.remark(fmt.Sprintf("the route %q has not decided within %s", rule.name, q.context.cfg.actionTimeout))
	}
}

// judge looks at what a handler has done. It reports whether the next rule has to decide.
func (r *Route) judge(rule *rule, err error) (next bool) {
	mu := &r.request.context.browser.mu
	mu.Lock()
	verdict, passed := r.verdict, r.passed
	r.passed = false
	mu.Unlock()
	switch {
	case errors.Is(verdict, errTooLate) || r.request.goneNow() != nil:
		return false
	case err == nil && verdict == nil && !passed:
		err = errUndecided
	}
	if err != nil {
		r.giveUp(fmt.Sprintf("the route %q failed: %v", rule.name, err))
		return false
	}
	return verdict == nil
}

// giveUp aborts the request, unless there is a decision, and keeps the reason.
func (r *Route) giveUp(reason string) {
	mu := &r.request.context.browser.mu
	mu.Lock()
	r.end(errHandled)
	mu.Unlock()
	r.request.remark(reason)
}

func (r *Request) remark(reason string) {
	note := fmt.Sprintf("%s (for %s)", reason, r.URL())
	if r.page != nil {
		r.page.remark(note)
		return
	}
	r.context.browser.log.Warn(r.context.hide(note))
}

// end aborts the request, unless there is a decision. browserState.mu is held.
func (r *Route) end(verdict error) {
	if r.verdict == nil {
		r.verdict = verdict
		_ = r.held.Abort("failed", nil) // a known reason
	}
}
