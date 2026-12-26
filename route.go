package saltimbanque

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// RouteHandler decides about one request. It must call Fulfill, Continue, Fallback or Abort
// before it returns, or return an error. The error aborts the request, goes to the log, and is
// the Note of the next step that fails. ctx ends after the limit for actions; the request is
// then aborted in the same way.
//
// Each request has a goroutine of its own, so two handlers can run at the same time.
type RouteHandler func(ctx context.Context, r *Route) error

// Route calls handler for each request of the page whose address matches: a string with * and
// ** as in a glob, a Regex, or a func(url string) bool. The page waits for the answer that the
// handler gives. The route that was added last is asked first, and the routes of the page come
// before those of its context.
//
//	_, err := page.Route(ctx, "**/api/cart", func(ctx context.Context, r *saltimbanque.Route) error {
//		return r.Fulfill(ctx, saltimbanque.Reply{JSON: map[string]int{"items": 3}})
//	})
//
// A redirect goes on without a handler, with the headers of the first request. Requests that a
// service worker answers do not come here; those that it sends itself reach the routes of the
// context. While there is a route, the browser does not use its cache.
//
// Stop takes the route away. A handler that runs then still decides about its request.
func (p *Page) Route(ctx context.Context, pattern any, handler RouteHandler, opts ...RouteOption) (*Listener, error) {
	return addRoute(ctx, p, pattern, handler, opts)
}

// Route is that of Page for all pages of the context, also for the first request of a popup,
// and for the requests of service workers.
func (c *BrowserContext) Route(ctx context.Context, pattern any, handler RouteHandler, opts ...RouteOption) (*Listener, error) {
	return addRoute(ctx, c, pattern, handler, opts)
}

// UnrouteAll takes all routes of the page away. It waits for the handlers that run, until ctx
// ends.
func (p *Page) UnrouteAll(ctx context.Context) error { return removeRoutes(ctx, p) }

// UnrouteAll takes all routes away that were added to the context itself. It waits for the
// handlers that run, until ctx ends.
func (c *BrowserContext) UnrouteAll(ctx context.Context) error { return removeRoutes(ctx, c) }

// RouteOption configures a route.
type RouteOption interface{ applyRoute(*routeConfig) }

type routeConfig struct {
	times int
	err   error
}

// TimesOption limits how often a function is called.
type TimesOption interface {
	RouteOption
	HandlerOption
}

type times int

func (n times) applyRoute(c *routeConfig) { c.times, c.err = int(n), n.check() }

func (n times) applyHandler(c *handlerConfig) { c.times, c.err = int(n), n.check() }

func (n times) check() error {
	if n < 1 {
		return fmt.Errorf("Times needs a number above 0, not %d", int(n))
	}
	return nil
}

// Times takes a route or a locator handler away after n calls.
func Times(n int) TimesOption { return times(n) }

// Route is a request that waits for a decision.
//
//saltimbanquetest:wrap
type Route struct {
	request *Request
	held    driver.Route

	// Guarded by browserState.mu.
	verdict error          // why there can be no decision any more; nil while there is none
	open    bool           // it gets no answer, see leave
	passed  bool           // to the next route
	changes driver.Changes // of all handlers so far
}

// Request returns the request. Its address, method, headers and body are those that the routes
// before have passed on.
func (r *Route) Request() *Request { return r.request }

// Reply is an answer in place of the one of the server. The zero value is an empty 200. Of
// Body, JSON and Path only one can be set.
type Reply struct {
	Status      int
	Headers     http.Header
	ContentType string
	Body        []byte
	JSON        any    // is encoded, with its content type
	Path        string // a file of this machine, with the content type of its name

	// From is an answer that Route.Fetch got. The other fields change it: Headers replaces all
	// of its headers.
	From *APIResponse
}

// Fetch sends the request to the server and gives its answer to the handler, which can change
// it. It goes out as the routes before have left it, with the cookies of the context, and does
// not come to a route again. Overrides and the options of a request change what is sent.
//
//	_, err := page.Route(ctx, "**/api/cart", func(ctx context.Context, r *saltimbanque.Route) error {
//		answer, err := r.Fetch(ctx)
//		if err != nil {
//			return err
//		}
//		return r.Fulfill(ctx, saltimbanque.Reply{From: answer, Status: 503})
//	})
func (r *Route) Fetch(ctx context.Context, opts ...RequestOption) (*APIResponse, error) {
	start := *r.request.asks()
	start.headers = start.headers.Clone()
	start.headers.Del("Accept-Encoding") // the browser can read more than we
	return r.request.context.api.fetch(ctx, start, opts)
}

// Fulfill answers the request, which reaches no server. A page of another site may read the
// answer, unless Headers has an Access-Control-Allow-Origin that says otherwise.
func (r *Route) Fulfill(ctx context.Context, reply Reply) error {
	const op = "answer"
	answer, err := reply.build()
	if err != nil {
		return r.request.fail(op, err)
	}
	return r.fulfill(ctx, answer)
}

func (r *Route) fulfill(ctx context.Context, answer driver.Reply) error {
	r.openToOrigin(&answer)
	return r.decide(ctx, "answer", func(done func(error)) error {
		r.held.Fulfill(answer, done)
		return nil
	})
}

func (r *Reply) build() (driver.Reply, error) {
	built := driver.Reply{Status: http.StatusOK, Body: r.Body}
	headers := r.Headers
	if from := r.From; from != nil {
		if built.Status = from.status; headers == nil {
			headers = plainHeaders(from.headers, "")
			if r.JSON != nil || r.Path != "" {
				headers.Del("Content-Type")
			}
		}
		if r.Body == nil && r.JSON == nil && r.Path == "" {
			built.Body = from.body
		}
	}
	if r.Status != 0 {
		built.Status = r.Status
	}
	if built.Status < 200 || built.Status > 599 {
		return built, fmt.Errorf("%w: an answer has a status from 200 to 599, not %d", ErrInvalid, built.Status)
	}
	kind := ""
	var err error
	switch {
	case r.JSON != nil && r.Path != "", r.Body != nil && (r.JSON != nil || r.Path != ""):
		return built, fmt.Errorf("%w: a Reply has only one of Body, JSON and Path", ErrInvalid)
	case r.JSON != nil:
		kind = "application/json"
		if built.Body, err = json.Marshal(r.JSON); err != nil {
			return built, fmt.Errorf("%w: the JSON of a Reply: %w", ErrInvalid, err)
		}
	case r.Path != "":
		if kind = mime.TypeByExtension(filepath.Ext(r.Path)); kind == "" {
			kind = "application/octet-stream"
		}
		if built.Body, err = os.ReadFile(r.Path); err != nil {
			return built, fmt.Errorf("%w: the file of a Reply: %w", ErrInvalid, err)
		}
	}
	h := http.Header{}
	for name, values := range headers { // the program can have written the names in any way
		for _, value := range values {
			h.Add(name, value)
		}
	}
	switch {
	case r.ContentType != "":
		h.Set("Content-Type", r.ContentType)
	case kind != "" && h.Get("Content-Type") == "":
		h.Set("Content-Type", kind)
	}
	if len(built.Body) > 0 && h.Get("Content-Length") == "" {
		h.Set("Content-Length", strconv.Itoa(len(built.Body)))
	}
	built.Headers = headerLines(h)
	return built, nil
}

// headerLines writes one entry for each value, in the order of the names.
func headerLines(h http.Header) []driver.Header {
	list := []driver.Header{}
	for _, name := range slices.Sorted(maps.Keys(h)) {
		for _, value := range h[name] {
			list = append(list, driver.Header{Name: name, Value: value})
		}
	}
	return list
}

// openToOrigin lets a page of another site read the answer, when the answer itself does not
// say who may.
func (r *Route) openToOrigin(reply *driver.Reply) {
	asked := r.request.asks()
	origin := asked.headers.Get("Origin")
	u, err := url.Parse(asked.url)
	switch {
	case origin == "", err != nil, u.Scheme != "http" && u.Scheme != "https", u.Scheme+"://"+u.Host == origin:
		return
	case slices.ContainsFunc(reply.Headers, func(h driver.Header) bool { return strings.EqualFold(h.Name, "Access-Control-Allow-Origin") }):
		return
	}
	reply.Headers = append(reply.Headers,
		driver.Header{Name: "Access-Control-Allow-Origin", Value: origin},
		driver.Header{Name: "Access-Control-Allow-Credentials", Value: "true"},
		driver.Header{Name: "Vary", Value: "Origin"})
}

// Overrides change a request. A field with its zero value keeps what the page has sent.
type Overrides struct {
	URL    string // with the same scheme. The page does not see it
	Method string

	// Headers are all headers: start from Request.Headers. Those that belong to the browser,
	// such as Cookie, Host, Origin and Referer, keep their value.
	Headers http.Header

	Body []byte // nil keeps the body, []byte{} sends an empty one
}

// Continue sends the request to the server, with changes if there are any.
func (r *Route) Continue(ctx context.Context, changes ...Overrides) error {
	const op = "continue"
	return r.decide(ctx, op, func(done func(error)) error {
		if err := r.change(changes); err != nil {
			return err
		}
		r.held.Continue(r.changes, done)
		return nil
	})
}

// Fallback passes the request, with changes if there are any, to the route that was added
// before, once this handler has returned. Without another route it goes to the server.
func (r *Route) Fallback(_ context.Context, changes ...Overrides) error {
	mu := &r.request.context.browser.mu
	mu.Lock()
	err := r.undecided()
	if err == nil {
		err = r.change(changes)
	}
	r.passed = r.passed || err == nil
	mu.Unlock()
	if err != nil {
		return r.request.fail("pass on", err)
	}
	return nil
}

// change adds to what the handlers before have changed. browserState.mu is held.
func (r *Route) change(list []Overrides) error {
	next, all := *r.request.asks(), r.changes
	for _, o := range list {
		if o.URL != "" {
			address, err := sameScheme(o.URL, next.url)
			if err != nil {
				return err
			}
			next.url, all.URL = address, address
		}
		if o.Method != "" {
			next.method, all.Method = o.Method, o.Method
		}
		if o.Headers != nil {
			next.headers = http.Header{}
			for name, values := range o.Headers {
				if len(values) > 0 {
					next.headers.Set(name, strings.Join(values, ", "))
				}
			}
			all.Headers = headerLines(next.headers)
		}
		if o.Body != nil {
			next.body, next.hasBody, all.Body = o.Body, true, o.Body
		}
	}
	r.request.asked.Store(&next)
	r.changes = all
	return nil
}

func sameScheme(address, before string) (string, error) {
	u, err := url.Parse(address)
	switch {
	case err != nil:
		return "", fmt.Errorf("%w: the new address: %w", ErrInvalid, err)
	case u.Scheme != strings.SplitN(before, ":", 2)[0]:
		return "", fmt.Errorf("%w: the new address %q must be a whole one with the protocol of %q", ErrInvalid, address, before)
	}
	u.Fragment, u.RawFragment = "", ""
	return u.String(), nil
}

// Abort makes the request fail. The reason is what the browser reports: aborted, accessdenied,
// addressunreachable, blockedbyclient, blockedbyresponse, connectionaborted, connectionclosed,
// connectionfailed, connectionrefused, connectionreset, internetdisconnected, namenotresolved,
// timedout, or failed, which is the default.
func (r *Route) Abort(ctx context.Context, reason ...string) error {
	code := "failed"
	switch len(reason) {
	case 0:
	case 1:
		code = reason[0]
	default:
		return r.request.fail("abort", fmt.Errorf("%w: Abort takes one reason", ErrInvalid))
	}
	return r.decide(ctx, "abort", func(done func(error)) error {
		if err := r.held.Abort(code, done); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalid, err)
		}
		return nil
	})
}

var errHandled = fmt.Errorf("%w: the route is handled already", ErrInvalid)

// undecided fails when there is a decision. browserState.mu is held.
func (r *Route) undecided() error {
	if r.passed {
		return errHandled
	}
	return r.verdict
}

// decide sends the decision and waits until the browser has it. One that the browser refuses
// is none.
func (r *Route) decide(ctx context.Context, op string, send func(done func(error)) error) error {
	q := r.request
	mu := &q.context.browser.mu
	answer := make(chan error, 1)
	mu.Lock()
	err := r.undecided()
	if err == nil {
		err = send(func(err error) {
			if err != nil {
				mu.Lock()
				defer mu.Unlock()
				if r.verdict = nil; ctx.Err() != nil { // nobody hears of it
					r.end(errHandled)
				}
			}
			answer <- err
		})
	}
	if err == nil {
		r.verdict, q.held = errHandled, false
	}
	mu.Unlock()
	if err != nil {
		return q.fail(op, err)
	}
	select {
	case err = <-answer:
		if err != nil {
			err = fmt.Errorf("%w: the browser refuses it: %w", ErrInvalid, err)
		}
	case <-ctx.Done():
		err = ctx.Err()
	case <-q.gone():
	}
	if gone := q.goneNow(); gone != nil {
		err = gone
	}
	if err != nil {
		return q.fail(op, err)
	}
	return nil
}
