package egress

import (
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
)

func (p *Proxy) newTransport() *http.Transport {
	return &http.Transport{
		DialContext:            p.dial,
		Proxy:                  p.chain.Forward,
		TLSClientConfig:        p.chain.TLS(),
		DisableCompression:     true, // the browser decides
		MaxIdleConns:           4,
		MaxIdleConnsPerHost:    1,
		IdleConnTimeout:        idleLimit,
		MaxResponseHeaderBytes: headerBytes,
	}
}

// forward answers a request for an http:// address.
func (p *Proxy) forward(client *conn, w http.ResponseWriter, r *http.Request) {
	// Present but empty: the server must not add what the origin did not send.
	w.Header()["Content-Type"] = nil
	w.Header()["Date"] = nil
	// An origin may answer before it has read the whole request.
	_ = http.NewResponseController(w).EnableFullDuplex()
	proxy := httputil.ReverseProxy{
		Rewrite:       p.rewrite,
		Transport:     client.transport,
		FlushInterval: -1, // streams reach the page at once
		ErrorLog:      log.New(io.Discard, "", 0),
		ModifyResponse: func(answer *http.Response) error {
			// The browser would ask its user for the password of the second proxy.
			err := p.chain.Refused(answer.StatusCode)
			if err == nil && p.forwards(r) {
				p.note(hostPort(r.URL), nil)
			}
			return err
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if p.forwards(r) && r.Context().Err() == nil {
				p.note(hostPort(r.URL), p.chain.fail(err)) // dial has noted it for the second proxy only
			}
			if p.refused(err) {
				plainError(w, http.StatusForbidden, blockedText(hostPort(r.URL)))
				return
			}
			// Without a proxy the page would see a broken connection, not a
			// response, so break this one.
			panic(http.ErrAbortHandler)
		},
	}
	proxy.ServeHTTP(w, r)
}

// forwards reports whether a request goes to the second proxy as it is.
func (p *Proxy) forwards(r *http.Request) bool {
	to, _ := p.chain.Forward(r)
	return to != nil
}

// rewrite undoes the changes that httputil makes for servers behind a proxy, and
// removes what is meant for this proxy.
func (p *Proxy) rewrite(r *httputil.ProxyRequest) {
	for name := range r.Out.Header {
		if strings.HasPrefix(name, "Proxy-") {
			delete(r.Out.Header, name)
		}
	}
	for _, name := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto"} {
		if v, ok := r.In.Header[name]; ok {
			r.Out.Header[name] = v
		}
	}
	r.Out.URL.RawQuery = r.In.URL.RawQuery
	keepPath(r, p.forwards(r.In))
}

// keepPath sends the path as the browser wrote it. Package url would escape
// characters such as | again. A second proxy needs the host too.
func keepPath(r *httputil.ProxyRequest, whole bool) {
	_, rest, _ := strings.Cut(r.In.RequestURI, "://")
	slash := strings.IndexAny(rest, "/?")
	if slash < 0 || rest[slash] == '?' {
		return
	}
	path, _, _ := strings.Cut(rest[slash:], "?")
	switch {
	case whole:
		r.Out.URL.Opaque = "//" + r.In.URL.Host + path
	case !strings.HasPrefix(path, "//"): // an opaque // would name a host
		r.Out.URL.Opaque = path
	}
}

// hostPort is for an http:// address.
func hostPort(u *url.URL) string {
	if u.Port() != "" {
		return u.Host
	}
	return net.JoinHostPort(u.Hostname(), "80")
}
