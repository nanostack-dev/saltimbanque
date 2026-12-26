package saltimbanque

import (
	"cmp"
	"net/http"
	"slices"
	"strconv"

	"github.com/nanostack-dev/saltimbanque/internal/har"
)

// harEntry describes one hop of a request without a page. answer is nil when its content is
// not known: of a redirect, and of an answer that broke off.
func (x *exchange) harEntry(answer *APIResponse, failure error) *har.Entry {
	const version = "HTTP/1.1"
	t := x.watch.timing()
	e := &har.Entry{
		Started: har.Time(t.Start), APIRequest: true,
		Request: har.Request{
			Method: x.method, URL: withoutLogin(x.url.String()), HTTPVersion: version, Cookies: har.Sent(canonical(x.sent)), Headers: har.Headers(x.allSent()),
			QueryString: har.Query(x.url.RawQuery), HeadersSize: -1, BodySize: int64(len(x.body)),
		},
		Response: har.Response{
			Status: -1, HTTPVersion: version, Cookies: []har.Cookie{}, Headers: []har.Pair{},
			Content: har.Content{Size: -1, MimeType: "x-unknown"}, HeadersSize: -1, BodySize: -1, TransferSize: -1,
		},
	}
	if failure != nil {
		e.Response.Failure = failure.Error()
	}
	if len(x.body) > 0 {
		kind := ""
		if v := headerValues(x.sent, "Content-Type"); len(v) > 0 {
			kind = v[0]
		}
		e.Request.PostData = harPostData(kind, x.body)
	}
	var tls *TLSInfo
	if got := x.answer; got != nil {
		e.Response.Status, e.Response.StatusText = got.StatusCode, statusText(got)
		e.Response.Headers, e.Response.Cookies = har.Headers(got.Header), har.Set(got.Header, t.Start.Add(max(t.ResponseStart, 0)))
		e.Response.RedirectURL = got.Header.Get("Location")
		if kind := got.Header.Get("Content-Type"); kind != "" {
			e.Response.Content.MimeType = kind
		}
		tls = tlsInfo(got)
	}
	if answer != nil {
		e.Response.Content.Size, e.Response.BodySize = int64(len(answer.body)), x.size
	}
	describeConnection(e, t, x.watch.addr(), tls)
	e.Time = e.Timings.Total()
	return e
}

// allSent adds the headers that the transport writes itself.
func (x *exchange) allSent() http.Header {
	all := x.sent.Clone()
	all["Host"] = []string{cmp.Or(x.host, x.url.Host)}
	if len(x.body) > 0 && !hasHeader(all, "Content-Length") {
		all["Content-Length"] = []string{strconv.Itoa(len(x.body))}
	}
	return all
}

func canonical(h http.Header) http.Header {
	out := http.Header{}
	for name, values := range h {
		out[http.CanonicalHeaderKey(name)] = values
	}
	return out
}

// recordCalls gives each hop of the API client to fn, which must not wait.
func (c *BrowserContext) recordCalls(fn func(*har.Entry, *exchange, *APIResponse)) (stop func()) {
	mu := &c.browser.mu
	mu.Lock()
	defer mu.Unlock()
	entry := &fn
	c.calls = append(slices.Clone(c.calls), entry) // tell reads the list without the lock
	return func() {
		mu.Lock()
		defer mu.Unlock()
		c.calls = without(slices.Clone(c.calls), entry)
	}
}

// tell reports a hop to those who record.
func (a *APIContext) tell(x *exchange, answer *APIResponse, failure error) {
	c := a.context
	c.browser.mu.Lock()
	hearers := c.calls
	c.browser.mu.Unlock()
	for _, fn := range hearers {
		(*fn)(x.harEntry(answer, failure), x, answer) // each changes its entry
	}
}
