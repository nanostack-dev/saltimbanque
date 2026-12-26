package testserver

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// The server is a proxy too, for http at Prefix and for socks5 at Socks. All hosts of the
// world lead back to the server itself: port 443 to its HTTPS side, and the others to the
// pages.

var errRefusedLogin = errors.New("the login is wrong")

// proxied is what the proxies know.
type proxied struct {
	mu    sync.Mutex
	login string // "user:password", empty without one
	hosts map[string]bool
}

// ProxyLogin makes both proxies ask for "user:password".
func (s *Server) ProxyLogin(login string) {
	s.proxy.mu.Lock()
	defer s.proxy.mu.Unlock()
	s.proxy.login = login
}

// Proxied returns the hosts with their ports that were asked of a proxy since the last call,
// sorted.
func (s *Server) Proxied() []string {
	s.proxy.mu.Lock()
	defer s.proxy.mu.Unlock()
	list := slices.Sorted(maps.Keys(s.proxy.hosts))
	s.proxy.hosts = nil
	return list
}

func (p *proxied) note(host string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.hosts == nil {
		p.hosts = map[string]bool{}
	}
	p.hosts[strings.ToLower(host)] = true
}

func (p *proxied) admits(login string, given bool) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.login == "" || given && login == p.login
}

// throughProxy handles what only a proxy gets. It reports false when the request goes on to
// the pages.
func (s *Server) throughProxy(w http.ResponseWriter, req *http.Request) bool {
	tunnel := req.Method == http.MethodConnect
	if !tunnel && req.URL.Host == "" {
		return false
	}
	given := http.Request{Header: http.Header{"Authorization": req.Header.Values("Proxy-Authorization")}}
	user, password, ok := given.BasicAuth()
	if !s.proxy.admits(user+":"+password, ok) {
		w.Header().Set("Proxy-Authenticate", `Basic realm="proxy"`)
		http.Error(w, "the proxy wants a login", http.StatusProxyAuthRequired)
		return true
	}
	if !tunnel {
		host := req.URL.Host
		if req.URL.Port() == "" {
			host += ":80"
		}
		if req.URL.Path != "/favicon.ico" {
			s.proxy.note(host)
		}
		_, whole, _ := strings.Cut(req.RequestURI, "://")
		req.RequestURI = "/"
		if slash := strings.IndexByte(whole, '/'); slash >= 0 {
			req.RequestURI = whole[slash:]
		}
		req.URL.Scheme, req.URL.Host = "", ""
		return false
	}
	s.proxy.note(req.Host)
	client, _, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return true
	}
	_, _ = io.WriteString(client, "HTTP/1.1 200 OK\r\n\r\n")
	s.joinTo(client, req.Host)
	return true
}

// joinTo connects a client with the side of the server that a host and port stand for.
func (s *Server) joinTo(client net.Conn, addr string) {
	defer func() { _ = client.Close() }()
	to := s.Prefix
	_, port, _ := net.SplitHostPort(addr)
	s.mu.Lock()
	if port == "443" {
		to = s.HTTPS
	} else if s.certified[port] {
		to = addr
	}
	s.mu.Unlock()
	server, err := net.Dial("tcp", "127.0.0.1"+to[strings.LastIndexByte(to, ':'):])
	if err != nil {
		return
	}
	defer func() { _ = server.Close() }()
	done := make(chan struct{}, 2)
	for _, pair := range [][2]net.Conn{{client, server}, {server, client}} {
		go func() {
			_, _ = io.Copy(pair[0], pair[1])
			done <- struct{}{}
		}()
	}
	select {
	case <-done:
	case <-s.closed:
	}
}

func (s *Server) serveSocks(l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go func() {
			addr, err := s.greetSocks(c)
			if err != nil {
				_ = c.Close()
				return
			}
			s.proxy.note(addr)
			s.joinTo(c, addr)
		}()
	}
}

// greetSocks speaks RFC 1928 and RFC 1929 until the client may send its data.
func (s *Server) greetSocks(c net.Conn) (addr string, err error) {
	read := func(n int) []byte {
		b := make([]byte, n)
		if err == nil {
			_, err = io.ReadFull(c, b)
		}
		return b
	}
	write := func(b ...byte) {
		if err == nil {
			_, err = c.Write(b)
		}
	}
	methods := read(int(read(2)[1]))
	login := slices.Contains(methods, 2)
	switch {
	case !login && !s.proxy.admits("", false):
		write(5, 0xff)
		return "", errRefusedLogin
	case login:
		write(5, 2)
		user := read(int(read(2)[1]))
		password := read(int(read(1)[0]))
		if !s.proxy.admits(string(user)+":"+string(password), true) {
			write(1, 1)
			return "", errRefusedLogin
		}
		write(1, 0)
	default:
		write(5, 0)
	}
	var host string
	switch kind := read(4)[3]; kind {
	case 1:
		host = net.IP(read(4)).String()
	case 3:
		host = string(read(int(read(1)[0])))
	case 4:
		host = net.IP(read(16)).String()
	default:
		return "", fmt.Errorf("address of type %d", kind)
	}
	port := binary.BigEndian.Uint16(read(2))
	write(5, 0, 0, 1, 127, 0, 0, 1, 0, 0)
	return net.JoinHostPort(host, strconv.Itoa(int(port))), err
}
