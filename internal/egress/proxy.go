// Package egress is a loopback HTTP proxy that opens every connection of a
// browser through a function of the caller, so that the caller decides which
// addresses the browser reaches and how.
package egress

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// DialFunc opens a connection, like net.Dialer.DialContext. addr is the host and
// port that the browser asked for, before name resolution. It must return when
// ctx ends.
type DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error)

const (
	// Longer than Chromium keeps an idle connection (300 s), so that the browser
	// closes first and never sends a request into a closing connection.
	idleLimit = 6 * time.Minute
	// Chromium opens connections before it needs them, so this is not short.
	headerLimit = 2 * time.Minute
	// How long one direction of a tunnel may stay silent after the other ended.
	halfClosedLimit = 2 * time.Minute
	// How long Close waits for a dial function that ignores its context.
	closeLimit  = 5 * time.Second
	headerBytes = 1 << 20
	maxFailures = 1024
)

// Proxy is a running proxy.
type Proxy struct {
	dialer     DialFunc // through the chain, if there is one
	chain      *Chain
	intercepts *Interception // nil: TLS connections pass as they are
	refusals   []error
	listener   net.Listener
	server     *http.Server
	ctx        context.Context
	cancel     context.CancelFunc
	halfLimit  time.Duration

	running   sync.WaitGroup // connections and tunnels
	served    chan struct{}
	closeOnce sync.Once
	closeErr  error

	mu       sync.Mutex
	closed   bool
	conns    map[*conn]struct{}
	failures map[string]error // the last failed dial, by host:port
}

// Start listens on a random port of the loopback interface. An error of dial that
// matches one of refusals is answered with status 403. After any other error the
// browser sees a failed connection, as it would without a proxy. Without
// refusals, every error counts as one.
func Start(dial DialFunc, refusals ...error) (*Proxy, error) {
	return StartChained(dial, nil, nil, refusals...)
}

// StartChained is Start for connections that go to a second proxy. dial opens those too, so
// nothing goes around it. intercepts can be nil too.
func StartChained(dial DialFunc, chain *Chain, intercepts *Interception, refusals ...error) (*Proxy, error) {
	if intercepts != nil {
		if err := intercepts.prepare(); err != nil {
			return nil, fmt.Errorf("start the network proxy: %w", err)
		}
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("start the network proxy: %w", err)
	}
	p := &Proxy{
		dialer: chain.Dialer(dial), chain: chain, intercepts: intercepts, refusals: refusals, listener: l, halfLimit: halfClosedLimit,
		served: make(chan struct{}), conns: map[*conn]struct{}{}, failures: map[string]error{},
	}
	p.ctx, p.cancel = context.WithCancel(context.Background())
	p.server = &http.Server{
		Handler:                      http.HandlerFunc(p.serve),
		ReadHeaderTimeout:            headerLimit,
		IdleTimeout:                  idleLimit,
		MaxHeaderBytes:               headerBytes,
		DisableGeneralOptionsHandler: true,
		ErrorLog:                     log.New(io.Discard, "", 0),
		BaseContext:                  func(net.Listener) context.Context { return p.ctx },
		ConnContext:                  withClient,
		ConnState:                    p.count,
	}
	go func() {
		defer close(p.served)
		_ = p.server.Serve(clientListener{l, p})
	}()
	return p, nil
}

// Addr returns the host and port to give to the browser.
func (p *Proxy) Addr() string { return p.listener.Addr().String() }

// Failure returns why the last connection to addr, a host and port, could not be
// opened, or nil. The browser itself only reports a proxy error.
func (p *Proxy) Failure(addr string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.failures[strings.ToLower(addr)]
}

// Close ends all connections and waits until nothing runs any more.
func (p *Proxy) Close() error {
	p.closeOnce.Do(func() { p.closeErr = p.shutdown() })
	return p.closeErr
}

func (p *Proxy) shutdown() error {
	p.cancel()
	err := p.server.Close()
	p.mu.Lock()
	p.closed = true
	open := make([]*conn, 0, len(p.conns))
	for c := range p.conns {
		open = append(open, c)
	}
	p.mu.Unlock()
	for _, c := range open {
		c.Close()
	}
	done := make(chan struct{})
	go func() {
		<-p.served
		p.running.Wait()
		close(done)
	}()
	select {
	case <-done:
		return err
	case <-time.After(closeLimit):
		return errors.Join(err, errors.New("close the network proxy: the dial function ignores the end of its context"))
	}
}

// count follows the goroutine that the server runs for each connection.
func (p *Proxy) count(_ net.Conn, s http.ConnState) {
	switch s {
	case http.StateNew:
		p.running.Add(1)
	case http.StateClosed, http.StateHijacked:
		p.running.Done()
	}
}

func (p *Proxy) serve(w http.ResponseWriter, r *http.Request) {
	p.running.Add(1) // a tunnel outlives its connection in the eyes of the server
	defer p.running.Done()
	client := clientOf(r.Context())
	switch {
	case !client.ownUser():
		plainError(w, http.StatusForbidden, "this proxy serves one browser only")
	case r.Method == http.MethodConnect:
		p.tunnel(w, r)
	case r.URL.Scheme == "http" && r.URL.Host != "":
		p.forward(client, w, r)
	default:
		plainError(w, http.StatusBadRequest, "this is a proxy: send CONNECT or a request for an http:// address")
	}
}

// dial opens a connection through the caller's function and remembers failures.
func (p *Proxy) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// http.Transport detaches the context of a dial from its request.
	defer context.AfterFunc(p.ctx, cancel)()
	c, err := p.dialer(ctx, network, addr)
	if err == nil && c == nil {
		err = errors.New("the dial function returned no connection")
	}
	if err != nil {
		if ctx.Err() == nil {
			p.note(addr, err)
		}
		return nil, &dialError{err}
	}
	p.note(addr, nil)
	return p.track(c)
}

func (p *Proxy) note(addr string, err error) {
	addr = strings.ToLower(addr)
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.failures, addr)
	if err == nil {
		return
	}
	if len(p.failures) >= maxFailures {
		for old := range p.failures {
			delete(p.failures, old)
			break
		}
	}
	p.failures[addr] = err
}

func (p *Proxy) refused(err error) bool {
	var failed *dialError
	if !errors.As(err, &failed) {
		return false
	}
	if len(p.refusals) == 0 {
		return true
	}
	for _, r := range p.refusals {
		if errors.Is(err, r) {
			return true
		}
	}
	return false
}

// dialError tells an error of the dial function from one of the transport.
type dialError struct{ error }

func (e *dialError) Unwrap() error { return e.error }

// blockedText names the host only. The page can read it, so the reason stays with
// the caller.
func blockedText(addr string) string {
	return "Blocked: the network policy of this browser does not allow " + addr
}

func plainError(w http.ResponseWriter, status int, text string) {
	w.Header().Set("Cache-Control", "no-store")
	http.Error(w, text, status)
}
