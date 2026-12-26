package egress

import (
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"
)

// tunnel answers CONNECT: HTTPS and every WebSocket.
func (p *Proxy) tunnel(w http.ResponseWriter, r *http.Request) {
	if !isHostPort(r.Host) || r.ContentLength != 0 {
		plainError(w, http.StatusBadRequest, "CONNECT needs a host and a port, and no body")
		return
	}
	server, err := p.dial(r.Context(), "tcp", r.Host)
	switch {
	case p.refused(err):
		plainError(w, http.StatusForbidden, blockedText(r.Host))
		return
	case err != nil:
		plainError(w, http.StatusBadGateway, "Cannot connect to "+r.Host)
		return
	}
	defer server.Close()
	client, buffered, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer client.Close()
	_ = client.SetDeadline(time.Time{})
	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	if p.intercepts != nil {
		p.intercept(r.Context(), client, buffered.Reader, server, r.Host)
		return
	}
	// The client may have sent its first bytes together with the request.
	relay(endpoint{client, buffered.Reader}, endpoint{server, server}, p.halfLimit)
}

func isHostPort(addr string) bool {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host == "" {
		return false
	}
	n, err := strconv.ParseUint(port, 10, 16)
	return err == nil && n > 0
}

type endpoint struct {
	net.Conn
	in io.Reader
}

// relay copies both ways until both directions ended, or one failed, or one ended
// and the other stays silent for limit. The caller closes both ends.
func relay(a, b endpoint, limit time.Duration) {
	var half atomic.Bool
	ended := make(chan error, 2)
	go func() { ended <- transfer(a, b, &half, limit) }()
	go func() { ended <- transfer(b, a, &half, limit) }()
	if err := <-ended; err != nil {
		a.Close()
		b.Close()
		<-ended
		return
	}
	half.Store(true)
	// Also bounds the read that is waiting now.
	_ = a.SetReadDeadline(time.Now().Add(limit))
	_ = b.SetReadDeadline(time.Now().Add(limit))
	<-ended
}

func transfer(dst, src endpoint, half *atomic.Bool, limit time.Duration) error {
	buf := make([]byte, 32<<10)
	for {
		if half.Load() {
			_ = src.SetReadDeadline(time.Now().Add(limit))
		}
		n, readErr := src.in.Read(buf)
		if n > 0 {
			if _, err := dst.Write(buf[:n]); err != nil {
				return err
			}
		}
		if errors.Is(readErr, io.EOF) {
			if w, ok := dst.Conn.(interface{ CloseWrite() error }); ok {
				_ = w.CloseWrite()
			}
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}
