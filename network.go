package saltimbanque

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// Request is one request of a page, a worker or a service worker. A redirect starts a new
// Request.
//
//saltimbanquetest:wrap nil
type Request struct {
	context    *BrowserContext
	page       *Page   // nil for a service worker
	worker     *Worker // a service worker
	frame      *Frame
	id         driver.RequestID
	kind       string
	navigation bool
	asked      atomic.Pointer[question]
	silent     bool // nobody hears of it: the icon, which only a browser with a window wants, or an address that is its own content
	start      time.Time
	from       *Request

	// Guarded by browserState.mu.
	to       *Request
	response *Response
	sent     http.Header // over the network
	known    bool        // sent and Response.received are final
	held     bool        // it waits for the decision of a route
	ended    bool
	pending  bool // the request that the answer causes is still to come
	failure  string
	took     time.Duration // since Timing.Start; -1 when unknown
	size     int64         // of the answer; -1 when unknown
	changed  chan struct{} // closed at the next change, nil when nobody waits
}

// question is what the page asks for, with the changes of the routes. It never changes: a route
// makes a new one.
type question struct {
	url, method string
	headers     http.Header
	body        []byte
	hasBody     bool
}

func (r *Request) asks() *question { return r.asked.Load() }

// URL returns the address without its fragment, the part after "#". This and the method, the
// headers and the body are those of the page until a route changes them.
func (r *Request) URL() string { return r.asks().url }

// Method returns the HTTP method.
func (r *Request) Method() string { return r.asks().method }

// ResourceType says what the page wants: document, stylesheet, image, media, font, script,
// texttrack, xhr, fetch, eventsource, websocket, manifest, ping, cspreport or other.
func (r *Request) ResourceType() string { return r.kind }

// IsNavigation reports whether the request asks for the document of a page or an iframe.
func (r *Request) IsNavigation() bool { return r.navigation }

// Page returns the page that asked, or nil for a service worker.
func (r *Request) Page() *Page { return r.page }

// Frame returns the frame that asked, for its document or for something in it. It is nil
// for a service worker, and when the frame was gone before the browser told of the request.
func (r *Request) Frame() *Frame { return r.frame }

// ServiceWorker returns the service worker that sends the request, or nil. Only the
// functions and routes of the context get such a request.
func (r *Request) ServiceWorker() *Worker {
	if r.worker != nil {
		c := r.context
		c.browser.mu.Lock()
		defer c.browser.mu.Unlock()
		r.worker.kept = true
		c.watchWorkers()
	}
	return r.worker
}

// RedirectedFrom returns the request whose answer has caused this one, or nil.
func (r *Request) RedirectedFrom() *Request { return r.from }

// RedirectedTo returns the request that the answer has caused, or nil.
func (r *Request) RedirectedTo() *Request {
	r.context.browser.mu.Lock()
	defer r.context.browser.mu.Unlock()
	return r.to
}

// Headers returns the headers that the page asked for, without cookies. AllHeaders waits
// for the ones that were sent.
func (r *Request) Headers() http.Header { return r.asks().headers.Clone() }

// AllHeaders returns the headers that were sent, cookies included. It waits for the answer.
// They are those of Headers when nothing was sent, and while a route decides.
func (r *Request) AllHeaders(ctx context.Context) (http.Header, error) {
	if err := r.await(ctx, "read the headers of", "the headers are not known yet", func() bool { return r.known || r.held }); err != nil {
		return nil, err
	}
	r.context.browser.mu.Lock()
	defer r.context.browser.mu.Unlock()
	return r.allHeaders().Clone(), nil
}

// allHeaders is for a request whose headers are known. They do not change any more.
func (r *Request) allHeaders() http.Header {
	if r.sent == nil {
		return r.asks().headers
	}
	return r.sent
}

// Body returns the bytes that the page sends. It is nil without a body, for a file, and for
// a body of more than 8 MiB. The slice must not be changed.
func (r *Request) Body() []byte { return r.asks().body }

// JSON decodes the body into out.
func (r *Request) JSON(out any) error {
	const op = "read the body of"
	a := r.asks()
	switch {
	case a.body == nil && a.hasBody:
		return r.fail(op, errors.New("it is a file, or larger than 8 MiB, or nobody listened to requests when it was sent"))
	case a.body == nil:
		return r.fail(op, errors.New("it has none"))
	}
	if err := json.Unmarshal(a.body, out); err != nil {
		return r.fail(op, fmt.Errorf("it is no JSON: %w", err))
	}
	return nil
}

// Response waits for the answer. It is nil when the request failed.
func (r *Request) Response(ctx context.Context) (*Response, error) {
	if err := r.await(ctx, "wait for the response of", "no answer has come", func() bool { return r.response != nil || r.ended }); err != nil {
		return nil, err // the answer can still come
	}
	return r.ResponseNow(), nil
}

// ResponseNow returns the answer, or nil when none has come yet.
func (r *Request) ResponseNow() *Response {
	r.context.browser.mu.Lock()
	defer r.context.browser.mu.Unlock()
	return r.response
}

// Failure returns the reason of the browser, such as net::ERR_ABORTED, or an empty text
// while the request runs and when it has worked. An answer with an error status is no
// failure. What still runs when its page leaves counts as aborted, although a beacon can
// reach the server later.
func (r *Request) Failure() string {
	r.context.browser.mu.Lock()
	defer r.context.browser.mu.Unlock()
	return r.failure
}

// Timing holds the moments of a request since Start. One is -1 when it did not happen or
// is not known, as for an answer from a cache.
type Timing struct {
	Start                                    time.Time
	DNSStart, DNSEnd                         time.Duration
	ConnectStart, TLSStart, ConnectEnd       time.Duration
	RequestStart, ResponseStart, ResponseEnd time.Duration
}

func newTiming(start time.Time) Timing {
	return Timing{Start: start, DNSStart: -1, DNSEnd: -1, ConnectStart: -1, TLSStart: -1, ConnectEnd: -1, RequestStart: -1, ResponseStart: -1, ResponseEnd: -1}
}

// Timing returns what is known now.
func (r *Request) Timing() Timing {
	r.context.browser.mu.Lock()
	defer r.context.browser.mu.Unlock()
	return r.times()
}

// times is Timing with browserState.mu held.
func (r *Request) times() Timing {
	all := newTiming(r.start)
	if r.response != nil {
		t := r.response.timing
		all = Timing{t.Start, t.DNSStart, t.DNSEnd, t.ConnectStart, t.TLSStart, t.ConnectEnd, t.RequestStart, t.ResponseStart, -1}
	}
	if all.ResponseEnd = r.took; r.took >= 0 {
		all.ResponseEnd = max(r.took, all.ResponseStart)
	}
	return all
}

// Sizes holds bytes on the wire. Headers count as in HTTP/1.1.
type Sizes struct{ RequestHeaders, RequestBody, ResponseHeaders, ResponseBody int64 }

// Sizes waits for the end of the answer. It fails when none came.
func (r *Request) Sizes(ctx context.Context) (Sizes, error) {
	err := r.await(ctx, "measure", "the answer has not ended", func() bool { return r.known && r.ended })
	switch {
	case err != nil:
		return Sizes{}, err
	case r.response == nil:
		return Sizes{}, r.fail("measure", errors.New("the request got no answer: "+r.failure))
	}
	return r.sizes(), nil
}

// sizes needs an answer.
func (r *Request) sizes() Sizes {
	res, a := r.response, r.asks()
	s := Sizes{
		RequestHeaders:  requestHeaderSize(a.method, a.url, r.allHeaders()),
		RequestBody:     int64(len(a.body)),
		ResponseHeaders: res.headerBytes,
	}
	if s.ResponseHeaders == 0 {
		s.ResponseHeaders = responseHeaderSize(res.statusText, res.allHeaders())
	}
	if r.size >= 0 {
		s.ResponseBody = max(0, r.size-s.ResponseHeaders)
	} else {
		s.ResponseBody, _ = strconv.ParseInt(res.allHeaders().Get("Content-Length"), 10, 64)
	}
	return s
}

func requestHeaderSize(method, address string, h http.Header) int64 {
	path := ""
	if u, err := url.Parse(address); err == nil {
		path = u.EscapedPath()
	}
	return int64(len(method)+len(path)+len("  HTTP/1.1\r\n")) + headerSize(h)
}

func responseHeaderSize(statusText string, h http.Header) int64 {
	return int64(len("HTTP/1.1 200 \r\n\r\n")+len(statusText)) + headerSize(h)
}

func headerSize(h http.Header) (n int64) {
	for name, values := range h {
		for _, v := range values {
			n += int64(len(name) + len(v) + len(": \r\n"))
		}
	}
	return n
}

// Response is the answer to a request.
//
//saltimbanquetest:wrap nil
type Response struct {
	request           *Request
	status            int
	statusText        string
	headers           http.Header
	protocol          string
	remoteAddr        string
	tls               *TLSInfo
	fromServiceWorker bool
	timing            driver.Timing
	content           driver.Content // nil when nobody asked for it in time

	// Guarded by browserState.mu.
	received    http.Header // over the network
	headerBytes int64
	body        []byte
	loaded      bool
	copying     bool // see keep
}

// URL returns the address of the request.
func (r *Response) URL() string { return r.request.URL() }

// Status returns the status code, such as 200.
func (r *Response) Status() int { return r.status }

// StatusText returns the text after the code, such as "Not Found". HTTP/2 has none.
func (r *Response) StatusText() string { return r.statusText }

// OK reports whether the status is one from 200 to 299.
func (r *Response) OK() bool { return r.status >= 200 && r.status <= 299 }

// Request returns the request that this answers.
func (r *Response) Request() *Request { return r.request }

// Frame returns the frame that asked, see Request.Frame.
func (r *Response) Frame() *Frame { return r.request.frame }

// FromServiceWorker reports whether a service worker has answered.
func (r *Response) FromServiceWorker() bool { return r.fromServiceWorker }

// Headers returns the headers that scripts can see, without cookies.
func (r *Response) Headers() http.Header { return r.headers.Clone() }

// AllHeaders returns the headers that came, Set-Cookie included.
func (r *Response) AllHeaders(ctx context.Context) (http.Header, error) {
	if err := r.request.await(ctx, "read the headers of", "the headers are not known yet", func() bool { return r.request.known }); err != nil {
		return nil, err
	}
	return r.allHeaders().Clone(), nil
}

func (r *Response) allHeaders() http.Header {
	if r.received == nil {
		return r.headers
	}
	return r.received
}

// Finished waits for the last byte. It fails when the transfer broke. When the page never
// reads an answer with "Cache-Control: no-store", the browser may not fetch all of it.
func (r *Response) Finished(ctx context.Context) error {
	q := r.request
	if err := q.await(ctx, "wait for the end of", "the answer has not ended", func() bool { return q.ended }); err != nil {
		return err
	}
	if q.failure != "" {
		return q.fail("wait for the end of", errors.New(brokeOff+q.failure))
	}
	return nil
}

// Body waits for the end and returns the content, without compression. It is there for a
// response of WaitForResponse, for the document of a Goto with KeepBody, while functions
// listen with OnResponse or OnRequestFinished, and with KeepBodies. The browser keeps 20 MiB
// for each process. See Finished for an answer that does not end. The slice must not be
// changed.
func (r *Response) Body(ctx context.Context) ([]byte, error) {
	ctx, cancel := withDefaultTimeout(ctx, r.request.context.cfg.actionTimeout)
	defer cancel()
	body, err := r.load(ctx)
	if err != nil {
		return nil, r.request.fail("read the body of", err)
	}
	return body, nil
}

const brokeOff = "the transfer broke: "

// store keeps content that has come, and returns what the program gets. Body and a copy can ask at
// the same time. The first answer stays, because the program has it already.
// browserState.mu is held.
func (r *Response) store(body []byte) []byte {
	if !r.loaded {
		r.body, r.loaded = body, true
	}
	return r.body
}

// load returns the content, and asks the browser for it when nobody has done so.
func (r *Response) load(ctx context.Context) ([]byte, error) {
	q := r.request
	if err := q.wait(ctx, "the answer has not ended", func() bool { return r.loaded || q.ended && !r.copying }); err != nil {
		return nil, err
	}
	mu := &q.context.browser.mu
	mu.Lock()
	body, loaded := r.body, r.loaded
	mu.Unlock()
	switch {
	case loaded:
		return body, nil
	case r.status >= 300 && r.status <= 399:
		return nil, errors.New("a redirect has no body")
	case q.failure != "":
		return nil, errors.New(brokeOff + q.failure)
	case r.content == nil:
		return nil, errors.New("nobody asked for the content before the answer came; use WaitForResponse, KeepBody or KeepBodies")
	}
	type answer struct {
		body []byte
		err  error
	}
	answers := make(chan answer, 1)
	r.content.Read(func(body []byte, err error) { answers <- answer{body, err} })
	var a answer
	select {
	case a = <-answers:
	case <-ctx.Done():
		return nil, phase("the browser did not send the content", ctx.Err())
	}
	switch {
	case errors.Is(a.err, driver.ErrTooLarge):
		return nil, fmt.Errorf("%w, or nobody needed it any more; use WaitForResponse, or KeepBodies with more bytes", a.err)
	case errors.Is(a.err, driver.ErrForgotten):
		return nil, fmt.Errorf("%w, because the page has left; read the body before, or use WaitForResponse", a.err)
	case a.err != nil:
		return nil, q.over(a.err)
	}
	mu.Lock()
	defer mu.Unlock()
	return r.store(a.body), nil
}

// Text is Body as a text. It does not look at the encoding that the headers name.
func (r *Response) Text(ctx context.Context) (string, error) {
	body, err := r.Body(ctx)
	return string(body), err
}

// JSON decodes the body into out.
func (r *Response) JSON(ctx context.Context, out any) error {
	body, err := r.Body(ctx)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, out); err != nil {
		return r.request.fail("read the body of", fmt.Errorf("it is no JSON: %w", err))
	}
	return nil
}

// HTTPVersion returns the protocol, such as HTTP/1.1 or HTTP/2.0.
func (r *Response) HTTPVersion(ctx context.Context) (string, error) {
	return r.httpVersion(), ctx.Err()
}

func (r *Response) httpVersion() string {
	switch r.protocol {
	case "", "http/1.1":
		return "HTTP/1.1"
	case "h2":
		return "HTTP/2.0"
	}
	return r.protocol
}

// RemoteAddr returns host and port of the server, or an empty text when none was asked.
func (r *Response) RemoteAddr(ctx context.Context) (string, error) { return r.remoteAddr, ctx.Err() }

// TLS returns the certificate of the server, or nil when the answer came without one.
func (r *Response) TLS(ctx context.Context) (*TLSInfo, error) { return r.tls, ctx.Err() }

// TLSInfo describes the certificate of a server.
type TLSInfo struct {
	Protocol, Subject, Issuer string
	ValidFrom, ValidTo        time.Time
}

// await waits for something that a method of the program needs.
func (r *Request) await(ctx context.Context, op, missing string, cond func() bool) error {
	ctx, cancel := withDefaultTimeout(ctx, r.context.cfg.actionTimeout)
	defer cancel()
	if err := r.wait(ctx, missing, cond); err != nil {
		return r.fail(op, err)
	}
	return nil
}

// wait blocks until cond holds, which runs with browserState.mu held. What it reads does
// not change after that. The end of the page or the context ends the wait.
func (r *Request) wait(ctx context.Context, missing string, cond func() bool) error {
	mu := &r.context.browser.mu
	for over := false; ; {
		mu.Lock()
		if cond() {
			mu.Unlock()
			return nil
		}
		if r.changed == nil {
			r.changed = make(chan struct{})
		}
		changed := r.changed
		mu.Unlock()
		if over {
			return r.over(errPageClosed)
		}
		select {
		case <-changed:
		case <-r.gone():
			over = true // it can have come before
		case <-ctx.Done():
			return phase(missing, ctx.Err())
		}
	}
}

// gone closes with the page, or with the context of a service worker.
func (r *Request) gone() <-chan struct{} {
	if r.page != nil {
		return r.page.goneCh
	}
	return r.context.goneCh
}

// goneNow returns why the page or the context is gone, or nil when it is there.
func (r *Request) goneNow() error {
	select {
	case <-r.gone():
		return r.over(errPageClosed)
	default:
		return nil
	}
}

// over returns why the page or the context is gone, or err when it is there.
func (r *Request) over(err error) error {
	if r.page != nil {
		return r.page.driverError(r.page.goneOr(err))
	}
	return r.context.closedOr(err)
}

func (r *Request) fail(op string, err error) error {
	if r.page != nil {
		return r.page.fail(op, r.URL(), nil, "", err)
	}
	return r.context.redact(&Error{Op: op, Target: r.URL(), Reason: reasonOf(err), Err: err})
}
