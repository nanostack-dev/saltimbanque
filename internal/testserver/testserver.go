// Package testserver is the web server of the browser tests. It serves the
// embedded pages and lets a test replace any path with a redirect, a stall, a
// broken connection and so on.
//
// One port answers for two sites, http://localhost and http://127.0.0.1, so a
// page of one is cross-site for the other. A second port speaks HTTPS with a
// certificate that no browser trusts.
package testserver

import (
	"context"
	"crypto/tls"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

//go:embed assets
var assets embed.FS

// Asset returns an embedded file by the path under which it is served, for
// example "input/button.html" or "cypress/issue-565.html".
func Asset(name string) ([]byte, error) {
	name = strings.TrimPrefix(path.Clean("/"+name), "/")
	if data, err := assets.ReadFile("assets/playwright/" + name); err == nil {
		return data, nil
	}
	data, err := assets.ReadFile("assets/" + name)
	if err != nil {
		return nil, fmt.Errorf("no asset %q: %w", name, fs.ErrNotExist)
	}
	return data, nil
}

// Route replaces the answer of one path. The zero value answers 200 with an
// empty body.
type Route struct {
	Status   int               `json:"status,omitempty"`
	Header   map[string]string `json:"header,omitempty"` // several values stand on lines of their own
	Body     string            `json:"body,omitempty"`
	Asset    string            `json:"asset,omitempty"`    // serve this embedded file instead of Body
	Redirect string            `json:"redirect,omitempty"` // Location header; the status defaults to 302
	Auth     string            `json:"auth,omitempty"`     // "user:password" for basic authentication
	Delay    time.Duration     `json:"delay,omitempty"`    // wait before the answer
	Stall    bool              `json:"stall,omitempty"`    // do not answer until Release
	Endless  bool              `json:"endless,omitempty"`  // send the body, then keep the response open
	Destroy  bool              `json:"destroy,omitempty"`  // close the connection without an answer
	Breaks   int               `json:"breaks,omitempty"`   // the first ones end like that, the next ones do not
	Cut      bool              `json:"cut,omitempty"`      // those of Breaks end in the middle of the body
	Encoding string            `json:"encoding,omitempty"` // compress the body: gzip, deflate or raw-deflate
	Damaged  bool              `json:"damaged,omitempty"`  // and spoil it
}

type override struct {
	Route
	asked   atomic.Int64
	release chan struct{}
	once    sync.Once
}

// Server is a running test server. It is safe for concurrent use.
type Server struct {
	Prefix string // http://localhost:PORT
	Cross  string // http://127.0.0.1:PORT, another site
	HTTPS  string // https://localhost:PORT with an untrusted certificate
	WS     string // ws://localhost:PORT
	Socks  string // socks5://127.0.0.1:PORT, a proxy, as Prefix is one

	servers []*http.Server
	socks   net.Listener
	proxy   proxied
	closed  chan struct{}
	stop    sync.Once

	mu     sync.Mutex
	routes map[string]*override
	hits   map[string]int
	sent   map[string]http.Header
	hit    chan struct{} // closed and replaced on every request

	certified map[string]bool // the ports of Certified

	lastClose string // code and reason of a WebSocket that a page has closed
}

// Start runs a server for the length of a test.
func Start(tb testing.TB) *Server {
	tb.Helper()
	s, err := New()
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(s.Close)
	return s
}

// New starts a server. The caller closes it.
func New() (*Server, error) {
	s := &Server{
		closed:    make(chan struct{}),
		routes:    map[string]*override{},
		hits:      map[string]int{},
		sent:      map[string]http.Header{},
		certified: map[string]bool{},
		hit:       make(chan struct{}),
	}
	port, listeners, err := listen()
	if err != nil {
		return nil, err
	}
	cert, err := selfSigned()
	if err != nil {
		closeAll(listeners)
		return nil, err
	}
	securePort, secure, err := listen()
	if err != nil {
		closeAll(listeners)
		return nil, err
	}
	if s.socks, err = net.Listen("tcp4", "127.0.0.1:0"); err != nil {
		closeAll(append(listeners, secure...))
		return nil, err
	}
	s.Socks = "socks5://" + s.socks.Addr().String()
	go s.serveSocks(s.socks)
	s.Prefix = "http://localhost:" + port
	s.Cross = "http://127.0.0.1:" + port
	s.WS = "ws://localhost:" + port
	s.HTTPS = "https://localhost:" + securePort
	for _, l := range listeners {
		s.serve(l)
	}
	for _, l := range secure {
		s.serve(tls.NewListener(l, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}))
	}
	return s, nil
}

// listen opens one port on 127.0.0.1 and, where the machine has it, on ::1,
// because "localhost" can mean either.
func listen() (string, []net.Listener, error) {
	v4, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	port := strconv.Itoa(v4.Addr().(*net.TCPAddr).Port)
	listeners := []net.Listener{v4}
	if v6, err := net.Listen("tcp6", "[::1]:"+port); err == nil {
		listeners = append(listeners, v6)
	}
	return port, listeners, nil
}

func closeAll(listeners []net.Listener) {
	for _, l := range listeners {
		_ = l.Close()
	}
}

func (s *Server) serve(l net.Listener) {
	srv := &http.Server{
		Handler:           http.HandlerFunc(s.handle),
		ReadHeaderTimeout: 10 * time.Second,
		ErrorLog:          discardLog,
	}
	s.servers = append(s.servers, srv)
	go func() { _ = srv.Serve(l) }()
}

// Close ends every request, stalled ones too, and frees the ports.
func (s *Server) Close() {
	s.stop.Do(func() {
		close(s.closed)
		_ = s.socks.Close()
		s.mu.Lock()
		servers := s.servers
		s.mu.Unlock()
		for _, srv := range servers {
			_ = srv.Close()
		}
	})
}

// Handle replaces the answer of a path. A path that ends with ? matches only
// requests with a query, before the plain path does.
func (s *Server) Handle(pattern string, r Route) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.routes[pattern] = &override{Route: r, release: make(chan struct{})}
}

// Release lets a stalled path answer, now and from now on.
func (s *Server) Release(pattern string) {
	s.mu.Lock()
	r := s.routes[pattern]
	s.mu.Unlock()
	if r != nil {
		r.once.Do(func() { close(r.release) })
	}
}

// Requests returns how often a path was asked for.
func (s *Server) Requests(pathname string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hits[pathname]
}

// Sent returns the headers of the last request for a path, nil without one.
func (s *Server) Sent(pathname string) http.Header {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sent[pathname]
}

// WaitRequest waits until a path was asked for at least once.
func (s *Server) WaitRequest(ctx context.Context, pathname string) error {
	for {
		s.mu.Lock()
		n, next := s.hits[pathname], s.hit
		s.mu.Unlock()
		if n > 0 {
			return nil
		}
		select {
		case <-next:
		case <-s.closed:
			return errors.New("server is closed")
		case <-ctx.Done():
			return fmt.Errorf("no request for %s: %w", pathname, ctx.Err())
		}
	}
}

func (s *Server) record(req *http.Request) *override {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hits[req.URL.Path]++
	s.sent[req.URL.Path] = req.Header.Clone()
	close(s.hit)
	s.hit = make(chan struct{})
	if req.URL.RawQuery != "" || req.URL.ForceQuery {
		if r := s.routes[req.URL.Path+"?"]; r != nil {
			return r
		}
	}
	return s.routes[req.URL.Path]
}
