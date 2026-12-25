package egress

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
)

// conn is an open connection, to the browser or to a server. Close of the proxy
// ends it, whoever uses it.
type conn struct {
	net.Conn
	proxy *Proxy

	// Only for connections of the browser. Requests of one connection share
	// connections to servers with nobody else, as without a proxy: a server may
	// have bound a login to its connection.
	transport *http.Transport
	own       func() bool
}

func (p *Proxy) track(c net.Conn) (net.Conn, error) {
	tracked := &conn{Conn: c, proxy: p}
	if err := p.add(tracked); err != nil {
		return nil, err
	}
	return tracked, nil
}

func (p *Proxy) add(c *conn) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return errors.Join(net.ErrClosed, c.Conn.Close())
	}
	p.conns[c] = struct{}{}
	return nil
}

func (c *conn) Close() error {
	c.proxy.mu.Lock()
	delete(c.proxy.conns, c)
	c.proxy.mu.Unlock()
	err := c.Conn.Close()
	if c.transport != nil {
		c.transport.CloseIdleConnections()
	}
	return err
}

// CloseWrite says that nothing more will be sent.
func (c *conn) CloseWrite() error {
	if w, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return w.CloseWrite()
	}
	return errors.ErrUnsupported
}

// ownUser reports whether the connection comes from the user of this process.
func (c *conn) ownUser() bool { return c.own() }

type clientListener struct {
	net.Listener
	proxy *Proxy
}

func (l clientListener) Accept() (net.Conn, error) {
	raw, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	c := &conn{Conn: raw, proxy: l.proxy, transport: l.proxy.newTransport()}
	c.own = sync.OnceValue(func() bool { return sameUser(raw.RemoteAddr(), raw.LocalAddr()) })
	if err := l.proxy.add(c); err != nil {
		return nil, err
	}
	return c, nil
}

type clientKey struct{}

func withClient(ctx context.Context, c net.Conn) context.Context {
	return context.WithValue(ctx, clientKey{}, c)
}

func clientOf(ctx context.Context) *conn {
	return ctx.Value(clientKey{}).(*conn)
}
