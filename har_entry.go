package saltimbanque

import (
	"net"
	"net/url"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/nanostack-dev/saltimbanque/internal/har"
)

// harEntry describes the request for a HAR file or a trace, without the content of the
// answer. It has what is known now, so a request that still runs has Status -1.
func (r *Request) harEntry() *har.Entry {
	r.context.browser.mu.Lock()
	defer r.context.browser.mu.Unlock()
	sent, asked := r.allHeaders(), r.asks()
	e := newEntry(asked.method, asked.url, r.kind, r.start)
	e.Request.Cookies, e.Request.Headers, e.Request.BodySize = har.Sent(sent), har.Headers(sent), int64(len(asked.body))
	e.Response.Failure = r.failure
	if asked.hasBody {
		e.Request.PostData = harPostData(sent.Get("Content-Type"), asked.body)
	}
	if asked.hasBody && asked.body == nil && sent.Get("Content-Length") != "0" {
		e.Request.BodySize, e.Request.PostData.Comment = -1, "it is a file, or too long"
	}
	if r.to != nil {
		e.Response.RedirectURL = r.to.URL()
	}
	if r.response != nil {
		r.response.describe(e)
	}
	if e.Time = e.Timings.Total(); e.Time == 0 && r.took >= 0 {
		e.Time = har.Millis(r.took)
	}
	return e
}

// newEntry returns one without headers and without an answer.
func newEntry(method, address, kind string, start time.Time) *har.Entry {
	const unknown = "HTTP/1.1" // as Playwright writes it
	e := &har.Entry{
		Started: har.Time(start), ResourceType: kind, Time: -1,
		Request: har.Request{
			Method: method, URL: address, HTTPVersion: unknown, Cookies: []har.Cookie{}, Headers: []har.Pair{},
			QueryString: []har.Pair{}, HeadersSize: -1,
		},
		Response: har.Response{
			Status: -1, HTTPVersion: unknown, Cookies: []har.Cookie{}, Headers: []har.Pair{},
			Content: har.Content{Size: -1, MimeType: "x-unknown"}, HeadersSize: -1, BodySize: -1, TransferSize: -1,
		},
		Timings: har.Timings{DNS: -1, Connect: -1, SSL: -1, Send: -1, Wait: -1, Receive: -1},
	}
	if u, err := url.Parse(address); err == nil {
		e.Request.QueryString = har.Query(u.RawQuery)
	}
	return e
}

// describe adds the answer. browserState.mu is held.
func (r *Response) describe(e *har.Entry) {
	came, t := r.allHeaders(), r.request.times()
	e.Request.HTTPVersion = r.httpVersion()
	e.Response.HTTPVersion = r.httpVersion()
	e.Response.Status, e.Response.StatusText = r.status, r.statusText
	e.Response.Headers, e.Response.Cookies = har.Headers(came), har.Set(came, t.Start.Add(t.ResponseStart))
	if kind := came.Get("Content-Type"); kind != "" {
		e.Response.Content.MimeType = kind
	}
	describeConnection(e, t, r.remoteAddr, r.tls)
	if r.request.ended {
		s := r.request.sizes()
		e.Request.HeadersSize = s.RequestHeaders
		e.Response.HeadersSize, e.Response.BodySize = s.ResponseHeaders, s.ResponseBody
		e.Response.TransferSize = s.ResponseHeaders + s.ResponseBody
	}
}

func describeConnection(e *har.Entry, t Timing, remoteAddr string, c *TLSInfo) {
	e.Timings = har.Timings{
		DNS: har.Between(t.DNSStart, t.DNSEnd), Connect: har.Between(t.ConnectStart, t.ConnectEnd), SSL: har.Between(t.TLSStart, t.ConnectEnd),
		Wait: har.Between(t.RequestStart, t.ResponseStart), Receive: har.Between(t.ResponseStart, t.ResponseEnd),
	}
	if host, port, err := net.SplitHostPort(remoteAddr); err == nil {
		e.ServerIPAddress = host
		e.ServerPort, _ = strconv.Atoi(port)
	}
	if c != nil {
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
