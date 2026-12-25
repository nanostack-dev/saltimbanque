package saltimbanque

import (
	"net"
	"net/url"
	"strconv"
	"unicode/utf8"

	"github.com/nanostack-dev/saltimbanque/internal/har"
)

// harEntry describes the request for a HAR file or a trace, without the content of the
// answer. It has what is known now, so a request that still runs has Status -1.
func (r *Request) harEntry() *har.Entry {
	r.context.browser.mu.Lock()
	defer r.context.browser.mu.Unlock()
	const unknown = "HTTP/1.1" // as Playwright writes it
	sent := r.allHeaders()
	e := &har.Entry{
		Started: har.Time(r.start), ResourceType: r.kind,
		Request: har.Request{
			Method: r.method, URL: r.url, HTTPVersion: unknown, Cookies: har.Sent(sent), Headers: har.Headers(sent),
			QueryString: []har.Pair{}, HeadersSize: -1, BodySize: int64(len(r.body)),
		},
		Response: har.Response{
			Status: -1, HTTPVersion: unknown, Cookies: []har.Cookie{}, Headers: []har.Pair{},
			Content: har.Content{Size: -1, MimeType: "x-unknown"}, HeadersSize: -1, BodySize: -1, TransferSize: -1, Failure: r.failure,
		},
		Timings: har.Timings{DNS: -1, Connect: -1, SSL: -1, Send: -1, Wait: -1, Receive: -1},
	}
	if u, err := url.Parse(r.url); err == nil {
		e.Request.QueryString = har.Query(u.RawQuery)
	}
	if len(r.body) > 0 {
		e.Request.PostData = harPostData(sent.Get("Content-Type"), r.body)
	}
	if r.to != nil {
		e.Response.RedirectURL = r.to.url
	}
	if r.response != nil {
		r.response.describe(e)
	}
	if e.Time = e.Timings.Total(); e.Time == 0 && r.took >= 0 {
		e.Time = har.Millis(r.took)
	}
	return e
}

// describe adds the answer. browserState.mu is held.
func (r *Response) describe(e *har.Entry) {
	came, t := r.allHeaders(), r.timing
	e.Request.HTTPVersion = r.httpVersion()
	e.Response.HTTPVersion = r.httpVersion()
	e.Response.Status, e.Response.StatusText = r.status, r.statusText
	e.Response.Headers, e.Response.Cookies = har.Headers(came), har.Set(came, t.Start.Add(t.ResponseStart))
	if kind := came.Get("Content-Type"); kind != "" {
		e.Response.Content.MimeType = kind
	}
	e.Timings = har.Timings{
		DNS: har.Between(t.DNSStart, t.DNSEnd), Connect: har.Between(t.ConnectStart, t.ConnectEnd), SSL: har.Between(t.TLSStart, t.ConnectEnd),
		Wait: har.Between(t.RequestStart, t.ResponseStart), Receive: -1,
	}
	if r.request.took >= 0 {
		e.Timings.Receive = har.Between(t.ResponseStart, max(r.request.took, t.ResponseStart))
	}
	if r.request.ended {
		s := r.request.sizes()
		e.Request.HeadersSize = s.RequestHeaders
		e.Response.HeadersSize, e.Response.BodySize = s.ResponseHeaders, s.ResponseBody
		e.Response.TransferSize = s.ResponseHeaders + s.ResponseBody
	}
	if host, port, err := net.SplitHostPort(r.remoteAddr); err == nil {
		e.ServerIPAddress = host
		e.ServerPort, _ = strconv.Atoi(port)
	}
	if c := r.tls; c != nil {
		e.Security = &har.TLS{Protocol: c.Protocol, Subject: c.Subject, Issuer: c.Issuer, ValidFrom: c.ValidFrom.Unix(), ValidTo: c.ValidTo.Unix()}
	}
}

func harPostData(kind string, body []byte) *har.PostData {
	if kind == "" {
		kind = "application/octet-stream"
	}
	data := &har.PostData{MimeType: kind, Params: []har.Pair{}}
	if utf8.Valid(body) {
		data.Text = string(body)
	}
	if kind == "application/x-www-form-urlencoded" {
		data.Params = har.Query(data.Text)
	}
	return data
}
