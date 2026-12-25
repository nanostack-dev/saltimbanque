package egress

import (
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"strings"
)

func (p *Proxy) newTransport() *http.Transport {
	return &http.Transport{
		DialContext:            p.dial,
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
		Rewrite:       rewrite,
		Transport:     client.transport,
		FlushInterval: -1, // streams reach the page at once
		ErrorLog:      log.New(io.Discard, "", 0),
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if p.refused(err) {
				plainError(w, http.StatusForbidden, blockedText(hostPort(r)))
				return
			}
			// Without a proxy the page would see a broken connection, not a
			// response, so break this one.
			panic(http.ErrAbortHandler)
		},
	}
	proxy.ServeHTTP(w, r)
}

// rewrite undoes the changes that httputil makes for servers behind a proxy, and
// removes what is meant for this proxy.
func rewrite(r *httputil.ProxyRequest) {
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
	keepPath(r)
}

// keepPath sends the path as the browser wrote it. Package url would escape
// characters such as | again.
func keepPath(r *httputil.ProxyRequest) {
	_, rest, _ := strings.Cut(r.In.RequestURI, "://")
	slash := strings.IndexAny(rest, "/?")
	if slash < 0 || rest[slash] == '?' {
		return
	}
	path, _, _ := strings.Cut(rest[slash:], "?")
	if !strings.HasPrefix(path, "//") { // an opaque // would name a host
		r.Out.URL.Opaque = path
	}
}

func hostPort(r *http.Request) string {
	if r.URL.Port() != "" {
		return r.URL.Host
	}
	return net.JoinHostPort(r.URL.Hostname(), "80")
}
