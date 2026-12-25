package conformance

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/nanostack-dev/saltimbanque"
)

func init() {
	register(area{commands: networkCommands, prefixes: map[string]func(*runner, *args){
		"wait-request":  (*runner).waitRequest,
		"wait-response": (*runner).waitResponse,
	}})
}

var networkCommands = map[string]func(*runner, *args){
	// request PATH {"field": value, ...}
	//
	// It looks at the last request for this path that a listener, a navigation or a wait has
	// told of. Only the fields that are named count.
	"request": func(r *runner, a *args) {
		q := r.requested(a.next())
		var want map[string]any
		check(json.Unmarshal([]byte(a.next()), &want))
		got := map[string]any{}
		for field, value := range want {
			got[field] = r.fieldOf(q, field, value)
		}
		equal(got, want)
	},
	// parse PATH reads the body of a request as JSON.
	"parse": func(r *runner, a *args) {
		var out any
		check(r.requested(a.next()).JSON(&out))
	},
}

func (r *runner) path(url string) string { return strings.TrimPrefix(url, r.server.Prefix) }

func (s *session) saw(q *saltimbanque.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, q)
}

// requested waits for the function that hears of the request: it runs beside the script.
func (r *runner) requested(path string) (found *saltimbanque.Request) {
	r.soon(func() error {
		r.mu.Lock()
		defer r.mu.Unlock()
		for _, q := range slices.Backward(r.requests) {
			if r.path(q.URL()) == path {
				found = q
				return nil
			}
		}
		return fmt.Errorf("no request for %s was told of", path)
	})
	return found
}

// fieldOf reads one field. want tells which headers and which limits are asked for.
func (r *runner) fieldOf(q *saltimbanque.Request, field string, want any) any {
	pathOf := func(q *saltimbanque.Request) any {
		if q == nil {
			return nil
		}
		return r.path(q.URL())
	}
	headers := func(h http.Header, err error) any {
		check(err)
		got := map[string]any{}
		for name := range want.(map[string]any) {
			got[name] = nil
			if values := h.Values(name); len(values) > 0 {
				got[name] = strings.Join(values, ", ")
			}
		}
		return got
	}
	size := func(of func(saltimbanque.Sizes) int64) any {
		sizes, err := q.Sizes(r.ctx)
		check(err)
		return float64(of(sizes))
	}
	switch field {
	case "method":
		return q.Method()
	case "type":
		return q.ResourceType()
	case "navigation":
		return q.IsNavigation()
	case "worker": // of a service worker
		return q.Page() == nil
	case "answered": // by now
		return q.ResponseNow() != nil
	case "from":
		return pathOf(q.RedirectedFrom())
	case "to":
		return pathOf(q.RedirectedTo())
	case "headers":
		return headers(q.Headers(), nil)
	case "allHeaders":
		return headers(q.AllHeaders(r.ctx))
	case "body":
		if q.Body() == nil {
			return nil
		}
		return string(q.Body())
	case "bytes": // of the body
		var all []any
		for _, b := range q.Body() {
			all = append(all, float64(b))
		}
		return all
	case "bodySize":
		return size(func(s saltimbanque.Sizes) int64 { return s.RequestBody })
	case "responseSize":
		return size(func(s saltimbanque.Sizes) int64 { return s.ResponseBody })
	case "headersLargerThan":
		if n := size(func(s saltimbanque.Sizes) int64 { return s.RequestHeaders }); n.(float64) <= want.(float64) {
			return n
		}
		return want
	case "responseHeadersLargerThan":
		if n := size(func(s saltimbanque.Sizes) int64 { return s.ResponseHeaders }); n.(float64) <= want.(float64) {
			return n
		}
		return want
	}
	res, err := q.Response(r.ctx)
	check(err)
	switch {
	case field == "failure":
		return q.Failure()
	case field == "response":
		return res != nil
	case res == nil:
		return nil
	}
	text := func(s string, err error) any {
		check(err)
		return s
	}
	switch field {
	case "status":
		return float64(res.Status())
	case "statusText":
		return res.StatusText()
	case "ok":
		return res.OK()
	case "serviceWorker":
		return res.FromServiceWorker()
	case "responseHeaders":
		return headers(res.Headers(), nil)
	case "allResponseHeaders":
		return headers(res.AllHeaders(r.ctx))
	case "text":
		return text(res.Text(r.ctx))
	case "json":
		var v any
		check(res.JSON(r.ctx, &v))
		return v
	case "http":
		return text(res.HTTPVersion(r.ctx))
	case "finished":
		check(res.Finished(r.ctx))
		return true
	case "timing":
		check(res.Finished(r.ctx))
		return timingOf(q.Timing())
	}
	failf("unknown field %q", field)
	return nil
}

// timingOf says whether a connection was made for the request, and complains when the
// moments are in a wrong order.
func timingOf(t saltimbanque.Timing) string {
	switch {
	case t.Start.IsZero() || t.ResponseEnd < 0 || t.ResponseEnd < t.ResponseStart || t.ResponseStart < t.RequestStart || t.RequestStart < t.ConnectEnd:
		failf("wrong order: %+v", t)
	case t.ConnectStart < 0 && (t.DNSStart >= 0 || t.ConnectEnd >= 0), t.ConnectStart >= 0 && (t.ConnectStart < t.DNSEnd || t.ConnectEnd < t.ConnectStart):
		failf("wrong connection: %+v", t)
	case t.RequestStart < 0:
		return "cache"
	case t.ConnectStart < 0:
		return "reused"
	}
	return "connected"
}

// waitRequest takes the pattern of an address, or text=PART of the body of the response, and
// then a command.
func (r *runner) waitRequest(a *args) {
	q, err := r.page.WaitForRequest(r.ctx, r.wanted(unquote(a.next())), func(ctx context.Context) error { return r.nested(ctx, a) })
	check(err)
	r.saw(q)
}

func (r *runner) waitResponse(a *args) {
	word := unquote(a.next())
	match := r.wanted(word)
	if part, ok := strings.CutPrefix(word, "text="); ok {
		match = func(res *saltimbanque.Response) bool {
			text, err := res.Text(r.ctx)
			return err == nil && strings.Contains(text, part)
		}
	}
	res, err := r.page.WaitForResponse(r.ctx, match, func(ctx context.Context) error { return r.nested(ctx, a) })
	check(err)
	r.saw(res.Request())
}

// wanted returns an address pattern. An address starts with "/", so a regular expression is
// written as regex:/.../
func (r *runner) wanted(word string) any {
	if source, ok := strings.CutPrefix(word, "regex:"); ok {
		return parseRegex(source)
	}
	if strings.HasPrefix(word, "/") {
		return r.server.Prefix + word
	}
	return word
}
