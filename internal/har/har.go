// Package har holds the entries of a HAR 1.2 file, with the fields that Playwright adds.
// Traces have the same entries. Times are in milliseconds; -1 stands for what nobody knows.
package har

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Entry is one request with its answer.
type Entry struct {
	PageRef         string   `json:"pageref,omitempty"`
	Started         string   `json:"startedDateTime"` // see Time
	Time            float64  `json:"time"`
	Request         Request  `json:"request"`
	Response        Response `json:"response"`
	Cache           struct{} `json:"cache"`
	Timings         Timings  `json:"timings"`
	ServerIPAddress string   `json:"serverIPAddress,omitempty"`
	ServerPort      int      `json:"_serverPort,omitempty"`
	Security        *TLS     `json:"_securityDetails,omitempty"`
	ResourceType    string   `json:"_resourceType,omitempty"`
	MonotonicTime   float64  `json:"_monotonicTime,omitempty"` // of a trace
}

// Request is what the page has sent.
type Request struct {
	Method      string    `json:"method"`
	URL         string    `json:"url"`
	HTTPVersion string    `json:"httpVersion"`
	Cookies     []Cookie  `json:"cookies"`
	Headers     []Pair    `json:"headers"`
	QueryString []Pair    `json:"queryString"`
	PostData    *PostData `json:"postData,omitempty"`
	HeadersSize int64     `json:"headersSize"`
	BodySize    int64     `json:"bodySize"`
}

// Response is the answer. Its Status is -1 when none came.
type Response struct {
	Status       int      `json:"status"`
	StatusText   string   `json:"statusText"`
	HTTPVersion  string   `json:"httpVersion"`
	Cookies      []Cookie `json:"cookies"`
	Headers      []Pair   `json:"headers"`
	Content      Content  `json:"content"`
	RedirectURL  string   `json:"redirectURL"`
	HeadersSize  int64    `json:"headersSize"`
	BodySize     int64    `json:"bodySize"`
	TransferSize int64    `json:"_transferSize"`
	Failure      string   `json:"_failureText,omitempty"`
}

// Pair is a header, a part of the address or a field of a form.
type Pair struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Cookie is one that was sent or set.
type Cookie struct {
	Name     string `json:"name"`
	Value    string `json:"value"`
	Path     string `json:"path,omitempty"`
	Domain   string `json:"domain,omitempty"`
	Expires  string `json:"expires,omitempty"`
	HTTPOnly bool   `json:"httpOnly,omitempty"`
	Secure   bool   `json:"secure,omitempty"`
	SameSite string `json:"sameSite,omitempty"`
}

// PostData is the body of a request.
type PostData struct {
	MimeType string `json:"mimeType"`
	Params   []Pair `json:"params"`
	Text     string `json:"text"`
}

// Content is the body of an answer.
type Content struct {
	Size     int64  `json:"size"`
	MimeType string `json:"mimeType"`
}

// Timings are the parts of the time.
type Timings struct {
	DNS     float64 `json:"dns"`
	Connect float64 `json:"connect"`
	SSL     float64 `json:"ssl"`
	Send    float64 `json:"send"`
	Wait    float64 `json:"wait"`
	Receive float64 `json:"receive"`
}

// TLS is the certificate of the server. Its times are in seconds.
type TLS struct {
	Protocol  string `json:"protocol,omitempty"`
	Subject   string `json:"subjectName,omitempty"`
	Issuer    string `json:"issuer,omitempty"`
	ValidFrom int64  `json:"validFrom,omitempty"`
	ValidTo   int64  `json:"validTo,omitempty"`
}

// Total adds the parts that are known.
func (t Timings) Total() (sum float64) {
	for _, part := range []float64{t.DNS, t.Connect, t.SSL, t.Wait, t.Receive} {
		sum += max(part, 0)
	}
	return sum
}

// Between returns the milliseconds from one moment to another, or -1 when one of them has
// not happened.
func Between(from, to time.Duration) float64 {
	if from < 0 || to < 0 {
		return -1
	}
	return Millis(to - from)
}

// Millis returns a duration in milliseconds, exact to a microsecond.
func Millis(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// Time writes a moment as the files have it.
func Time(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// Headers returns all values, sorted by name.
func Headers(h http.Header) []Pair {
	list := []Pair{}
	for name, values := range h {
		for _, v := range values {
			list = append(list, Pair{name, v})
		}
	}
	slices.SortStableFunc(list, func(a, b Pair) int { return strings.Compare(a.Name, b.Name) })
	return list
}

// Query returns the parts after the question mark, in their order. A form is written in the
// same way.
func Query(text string) []Pair {
	list := []Pair{}
	for part := range strings.SplitSeq(text, "&") {
		if part == "" {
			continue
		}
		name, value, _ := strings.Cut(part, "=")
		list = append(list, Pair{plain(name), plain(value)})
	}
	return list
}

func plain(text string) string {
	if out, err := url.QueryUnescape(text); err == nil {
		return out
	}
	return text
}

// Sent returns the cookies of a request.
func Sent(h http.Header) []Cookie {
	list := []Cookie{}
	for _, c := range (&http.Request{Header: h}).Cookies() {
		list = append(list, Cookie{Name: c.Name, Value: c.Value})
	}
	return list
}

// Set returns the cookies that an answer sets. now is the time of the answer.
func Set(h http.Header, now time.Time) []Cookie {
	list := []Cookie{}
	for _, c := range (&http.Response{Header: h}).Cookies() {
		out := Cookie{Name: c.Name, Value: c.Value, Path: c.Path, Domain: c.Domain, HTTPOnly: c.HttpOnly, Secure: c.Secure}
		switch {
		case c.MaxAge != 0:
			out.Expires = Time(now.Add(time.Duration(c.MaxAge) * time.Second))
		case !c.Expires.IsZero():
			out.Expires = Time(c.Expires)
		}
		switch c.SameSite {
		case http.SameSiteLaxMode:
			out.SameSite = "Lax"
		case http.SameSiteStrictMode:
			out.SameSite = "Strict"
		case http.SameSiteNoneMode:
			out.SameSite = "None"
		}
		list = append(list, out)
	}
	return list
}
