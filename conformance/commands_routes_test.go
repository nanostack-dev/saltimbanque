package conformance

import (
	"context"
	"net/http"
	"strings"

	"github.com/nanostack-dev/saltimbanque"
)

func init() {
	register(area{commands: map[string]func(*runner, *args){
		"mock": (*runner).mock,
		// let NAME ends each "wait NAME" of the routes, now and later.
		"let": func(r *runner, a *args) { close(r.gate(a.next())) },
		"unroute-all": func(r *runner, a *args) {
			remove := r.page.UnrouteAll
			if r.onContext(a) {
				remove = r.context.UnrouteAll
			}
			check(remove(r.ctx))
		},
	}})
}

// mock page|context PATTERN [times=N] ACTION, or a block with one action on each line:
//
//	note TEXT              put it into the list of events
//	is {"field": value}    look at the request, as the command "request" does
//	wait NAME              until the command "let NAME"
//	remove N               as the command
//	continue|fallback {"url", "method", "headers", "add", "body"}
//	fulfill {"status", "headers", "type", "body", "json", "file", "from"}
//	fetch [OPTIONS]        as the command "fetch" does
//	answer {"field": value}
//	run CMD                any command
//	abort [REASON]
//	fails A|B ACTION       it must fail, and say A or B
//
// "headers" are all headers, "add" are those that change; null takes one away. The pattern is
// that of wait-request.
func (r *runner) mock(a *args) {
	add := r.page.Route
	if r.onContext(a) {
		add = r.context.Route
	}
	pattern := r.wanted(unquote(a.next()))
	var opts []saltimbanque.RouteOption
	if n, ok := a.option("times").(float64); ok {
		opts = append(opts, saltimbanque.Times(int(n)))
	}
	lines, err := parseLines(strings.Split(a.rest(), "\n"), 1)
	check(err)
	own := *r
	l, err := add(r.ctx, pattern, func(ctx context.Context, route *saltimbanque.Route) error {
		inner := own
		inner.ctx = ctx
		for _, line := range lines {
			action := &args{text: line.text}
			if err := attempt(func() { inner.decide(route, action) }); err != nil {
				r.record(&r.events, "wrong: "+err.Error())
				return err
			}
		}
		return nil
	}, opts...)
	check(err)
	r.keep(l)
}

func (r *runner) decide(route *saltimbanque.Route, a *args) {
	switch word := a.next(); word {
	case "note":
		r.record(&r.events, unquote(a.rest()))
	case "is":
		q := route.Request()
		r.saw(q)
		r.do(&args{text: "request " + r.path(q.URL()) + " " + a.next()})
	case "wait":
		select {
		case <-r.gate(a.next()):
		case <-r.ctx.Done():
			check(r.ctx.Err())
		}
	case "remove":
		r.do(&args{text: "remove " + a.next()})
	case "continue":
		check(route.Continue(r.ctx, r.overrides(route.Request(), a)...))
	case "fallback":
		check(route.Fallback(r.ctx, r.overrides(route.Request(), a)...))
	case "fetch":
		given := map[string]any{}
		if !a.empty() {
			given = parseJSON(a.next()).(map[string]any)
		}
		answer, err := route.Fetch(r.ctx, r.requestOptions(given)...)
		check(err)
		r.answered(answer)
	case "run":
		r.do(a)
	case "answer":
		r.do(&args{text: "answer " + a.rest()})
	case "fulfill":
		check(route.Fulfill(r.ctx, r.reply(a)))
	case "abort":
		var reason []string
		if !a.empty() {
			reason = []string{a.next()}
		}
		check(route.Abort(r.ctx, reason...))
	case "fails":
		text := unquote(a.next())
		err := attempt(func() { r.decide(route, a) })
		if err == nil || !containsAny(err.Error(), text) {
			failf("want a failure with %q: %v", text, err)
		}
	default:
		failf("a route does not know %q", word)
	}
}

// gate returns the channel that "let" closes.
func (s *session) gate(name string) chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gates == nil {
		s.gates = map[string]chan struct{}{}
	}
	if s.gates[name] == nil {
		s.gates[name] = make(chan struct{})
	}
	return s.gates[name]
}

func (r *runner) overrides(q *saltimbanque.Request, a *args) []saltimbanque.Overrides {
	if a.empty() {
		return nil
	}
	o := saltimbanque.Overrides{}
	for field, value := range parseJSON(a.next()).(map[string]any) {
		switch field {
		case "url":
			o.URL = value.(string)
			if strings.HasPrefix(o.URL, "/") {
				o.URL = r.server.Prefix + o.URL
			}
		case "method":
			o.Method = value.(string)
		case "headers":
			o.Headers = changed(http.Header{}, value)
		case "add":
			o.Headers = changed(q.Headers(), value)
		case "body":
			o.Body = []byte(value.(string))
		default:
			failf("unknown override %q", field)
		}
	}
	return []saltimbanque.Overrides{o}
}

func changed(h http.Header, by any) http.Header {
	for name, value := range by.(map[string]any) {
		if h.Del(name); value != nil {
			h.Set(name, value.(string))
		}
	}
	return h
}

func (r *runner) reply(a *args) saltimbanque.Reply {
	reply := saltimbanque.Reply{}
	if a.empty() {
		return reply
	}
	for field, value := range parseJSON(a.next()).(map[string]any) {
		switch field {
		case "status":
			reply.Status = int(value.(float64))
		case "headers":
			reply.Headers = http.Header{}
			for name, value := range value.(map[string]any) {
				for line := range strings.SplitSeq(value.(string), "\n") {
					reply.Headers.Add(name, line)
				}
			}
		case "type":
			reply.ContentType = value.(string)
		case "body":
			reply.Body = []byte(value.(string))
		case "json":
			reply.JSON = value
		case "file":
			reply.Path = r.assetFile(value.(string))
		case "from": // the answer of the last fetch
			reply.From = r.lastAnswer()
		default:
			failf("a reply has no %q", field)
		}
	}
	return reply
}
