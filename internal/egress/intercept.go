package egress

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"math/big"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// ErrTLS says that a server and the proxy did not come to a secure connection.
var ErrTLS = errors.New("no secure connection to the server")

// Interception makes the proxy the end of the TLS connections of the browser. For each one
// it opens another to the server, and shows the certificate that the server asks for. The
// browser cannot do that by itself, and it gets a certificate of ours, so it has to accept
// any: the proxy is the one that checks the server.
type Interception struct {
	Certificates *Certificates
	Lax          bool // do not check the servers

	key   *ecdsa.PrivateKey // of our certificates
	roots *x509.CertPool    // nil for those of the computer

	mu    sync.Mutex
	twins map[string]*tls.Certificate // by the certificate of the server
}

func (i *Interception) prepare() (err error) {
	i.key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	return err
}

const (
	recordHandshake = 0x16             // the first byte of a TLS connection
	handshakeLimit  = 30 * time.Second // as in the browser
)

// intercept joins the browser and the server at addr. A connection that is no TLS, that of a
// WebSocket without it, passes as it is.
func (p *Proxy) intercept(ctx context.Context, client net.Conn, in *bufio.Reader, server net.Conn, addr string) {
	if first, err := in.Peek(1); err != nil || first[0] != recordHandshake {
		relay(endpoint{client, in}, endpoint{server, server}, p.halfLimit)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, handshakeLimit)
	defer cancel()
	early, _ := in.Peek(in.Buffered()) // they are there
	var there *asking
	here := tls.Server(&earlyConn{client, bytes.NewReader(early)}, &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (c *tls.Config, err error) {
			if there, err = p.secure(ctx, server, addr, hello.SupportedProtos); err == nil {
				c, err = p.intercepts.speakLike(there.ConnectionState())
			}
			if err != nil {
				p.note(addr, fmt.Errorf("%w: %w", ErrTLS, err))
			}
			return c, err
		},
	})
	if here.HandshakeContext(ctx) != nil {
		return
	}
	relay(endpoint{here, here}, endpoint{there, there}, p.halfLimit)
}

// secure makes the connection to the server, with the protocols that the browser offers.
func (p *Proxy) secure(ctx context.Context, server net.Conn, addr string, protocols []string) (*asking, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	there, pick := &asking{refused: func(err error) { p.note(addr, err) }}, p.intercepts.Certificates.For(addr)
	there.Conn = tls.Client(server, &tls.Config{
		ServerName: host, NextProtos: protocols, MinVersion: tls.VersionTLS12, RootCAs: p.intercepts.roots,
		InsecureSkipVerify: p.intercepts.Lax, //nolint:gosec // the option IgnoreHTTPSErrors asks for it
		GetClientCertificate: func(asked *tls.CertificateRequestInfo) (*tls.Certificate, error) {
			there.asked.Store(true)
			if pick == nil {
				return &tls.Certificate{}, nil // none
			}
			return pick(asked)
		},
		Renegotiation: tls.RenegotiateFreelyAsClient, // some servers ask only when they know the path
	})
	return there, there.HandshakeContext(ctx)
}

// speakLike returns the settings that show the browser what the server has shown to us.
func (i *Interception) speakLike(s tls.ConnectionState) (*tls.Config, error) {
	twin, err := i.twin(s.PeerCertificates[0])
	if err != nil {
		return nil, err
	}
	c := &tls.Config{MinVersion: s.Version, MaxVersion: s.Version, Certificates: []tls.Certificate{*twin}}
	if s.NegotiatedProtocol != "" {
		c.NextProtos = []string{s.NegotiatedProtocol}
	}
	return c, nil
}

// maxTwins is how many certificates are kept.
const maxTwins = 1000

// twin returns a certificate of ours that looks like that of a server. It is the same one each
// time: a browser accepts a wrong certificate by itself, and asks again when it sees another.
func (i *Interception) twin(of *x509.Certificate) (*tls.Certificate, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if known := i.twins[string(of.Raw)]; known != nil {
		return known, nil
	}
	number, err := rand.Int(rand.Reader, big.NewInt(1<<62))
	if err != nil {
		return nil, err
	}
	der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: number, RawSubject: of.RawSubject, NotBefore: of.NotBefore, NotAfter: of.NotAfter, DNSNames: of.DNSNames, IPAddresses: of.IPAddresses,
	}, &x509.Certificate{RawSubject: of.RawIssuer}, i.key.Public(), i.key)
	if err != nil {
		return nil, fmt.Errorf("copy the certificate of the server: %w", err)
	}
	if i.twins == nil || len(i.twins) >= maxTwins {
		i.twins = map[string]*tls.Certificate{}
	}
	made := &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: i.key}
	i.twins[string(of.Raw)] = made
	return made, nil
}

// asking is the connection to a server that may not take our certificate. Since TLS 1.3 it says
// so only after the handshake, or just goes away.
type asking struct {
	*tls.Conn
	refused func(error)
	asked   atomic.Bool // for a certificate

	mu                    sync.Mutex
	sent, answered, noted bool
}

func (a *asking) Read(b []byte) (int, error) {
	n, err := a.Conn.Read(b)
	if err != nil || n > 0 {
		a.look(n > 0, err)
	}
	return n, err
}

func (a *asking) Write(b []byte) (int, error) {
	a.mu.Lock()
	a.sent = true
	a.mu.Unlock()
	n, err := a.Conn.Write(b)
	if err != nil {
		a.look(false, err)
	}
	return n, err
}

// look notes why the server has ended the connection. Its own words can get lost, when we were
// writing at that moment.
func (a *asking) look(answered bool, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.answered = a.answered || answered
	failed, ok := errors.AsType[*net.OpError](err)
	switch {
	case ok && failed.Op == "remote error":
		a.refused(fmt.Errorf("%w: the server has ended it: %w", ErrTLS, failed.Err))
		a.noted = true
	case err != nil && !errors.Is(err, net.ErrClosed) && a.asked.Load() && a.sent && !a.answered && !a.noted:
		a.refused(fmt.Errorf("%w: the server has asked for a client certificate, and then ended it: %w", ErrTLS, err))
		a.noted = true
	}
}
