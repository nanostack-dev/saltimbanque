package egress

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

var errBlocked = errors.New("not on the list")

// network plays the internet: every name leads to a test server, except blocked ones.
type network struct {
	mu     sync.Mutex
	routes map[string]string // host:port to the address of a listener
	dialed []string
}

func (n *network) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	n.mu.Lock()
	n.dialed = append(n.dialed, addr)
	to, ok := n.routes[addr]
	n.mu.Unlock()
	if strings.HasPrefix(addr, "blocked.") {
		return nil, fmt.Errorf("%w: %s", errBlocked, addr)
	}
	if !ok {
		return nil, fmt.Errorf("no route to %s", addr)
	}
	return (&net.Dialer{}).DialContext(ctx, network, to)
}

func (n *network) requests() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.dialed)
}

// start runs a proxy and checks that nothing of it is left at the end.
func start(t *testing.T, routes map[string]string) (*Proxy, *network) {
	t.Helper()
	n := &network{routes: routes}
	p, err := Start(n.dial, errBlocked)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := p.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
		checkNothingRuns(t)
	})
	return p, n
}

func checkNothingRuns(t *testing.T) {
	t.Helper()
	var stacks string
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		buf := make([]byte, 1<<20)
		stacks = string(buf[:runtime.Stack(buf, true)])
		if !strings.Contains(stacks, "egress.(*Proxy)") && !strings.Contains(stacks, "egress.relay") {
			return
		}
	}
	t.Errorf("goroutines of the proxy still run:\n%s", stacks)
}

func client(t *testing.T, p *Proxy) *http.Client {
	t.Helper()
	proxyURL := &url.URL{Scheme: "http", Host: p.Addr()}
	tr := &http.Transport{Proxy: http.ProxyURL(proxyURL), DisableCompression: true}
	t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func site(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s.Listener.Addr().String()
}

// raw sends bytes to the proxy and returns the connection.
func raw(t *testing.T, p *Proxy, request string) (*net.TCPConn, *bufio.Reader) {
	t.Helper()
	c, err := net.Dial("tcp", p.Addr())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(c, request); err != nil {
		t.Fatal(err)
	}
	return c.(*net.TCPConn), bufio.NewReader(c)
}

// rawServer accepts connections and hands each to serve.
func rawServer(t *testing.T, serve func(*net.TCPConn)) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); serve(c.(*net.TCPConn)) }()
		}
	}()
	return l.Addr().String()
}

func TestForwardKeepsTheRequest(t *testing.T) {
	got := make(chan string, 1)
	origin := rawServer(t, func(c *net.TCPConn) {
		in := bufio.NewReader(c)
		var head strings.Builder
		for {
			line, err := in.ReadString('\n')
			head.WriteString(line)
			if err != nil || line == "\r\n" {
				break
			}
		}
		got <- head.String()
		io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok")
	})
	p, n := start(t, map[string]string{"shop.test:80": origin})
	_, in := raw(t, p, "GET http://shop.test/a|b/%2F[1]?q=1;2&x=%zz HTTP/1.1\r\n"+
		"Host: other.test\r\nProxy-Connection: keep-alive\r\nProxy-Authorization: Basic c2VjcmV0\r\nProxy-Odd: 1\r\n"+
		"Connection: X-Hop\r\nX-Hop: 1\r\nX-Forwarded-For: 192.0.2.1\r\nCookie: a=b\r\n\r\n")
	res, err := http.ReadResponse(in, nil)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	if string(body) != "ok" {
		t.Errorf("body = %q", body)
	}
	for _, name := range []string{"Content-Type", "Date", "Via"} {
		if v, ok := res.Header[name]; ok {
			t.Errorf("the proxy added %s: %s", name, v)
		}
	}
	head := <-got
	want := "GET /a|b/%2F[1]?q=1;2&x=%zz HTTP/1.1\r\nHost: shop.test\r\nCookie: a=b\r\nX-Forwarded-For: 192.0.2.1\r\n\r\n"
	if head != want {
		t.Errorf("the origin got\n%s\nwant\n%s", head, want)
	}
	if d := n.requests(); !slices.Equal(d, []string{"shop.test:80"}) {
		t.Errorf("dialed %v", d)
	}
}

func TestPathsStayExact(t *testing.T) {
	origin := site(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, r.RequestURI) })
	p, _ := start(t, map[string]string{"a.test:80": origin})
	for path, want := range map[string]string{
		"": "/", "/": "/", "?x=1": "/?x=1", "/?": "/?", "/a//b": "/a//b", "//b/c": "//b/c", "/a%20b": "/a%20b", "/caf%C3%A9": "/caf%C3%A9",
	} {
		_, in := raw(t, p, "GET http://a.test"+path+" HTTP/1.1\r\nHost: a.test\r\nConnection: close\r\n\r\n")
		res, err := http.ReadResponse(in, nil)
		if err != nil {
			t.Fatalf("%q: %v", path, err)
		}
		if body, _ := io.ReadAll(res.Body); string(body) != want {
			t.Errorf("%q reached the origin as %q, want %q", path, body, want)
		}
	}
}

func TestBlockedAddress(t *testing.T) {
	p, _ := start(t, nil)
	res, err := client(t, p).Get("http://blocked.test/secret?token=1")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "blocked.test:80") || strings.Contains(string(body), "token") {
		t.Errorf("got %d %q", res.StatusCode, body)
	}
	if err := p.Failure("Blocked.test:80"); !errors.Is(err, errBlocked) {
		t.Errorf("Failure = %v", err)
	}
	if err := p.Failure("other.test:80"); err != nil {
		t.Errorf("Failure of an address nobody dialed = %v", err)
	}

	_, in := raw(t, p, "CONNECT blocked.test:443 HTTP/1.1\r\nHost: blocked.test:443\r\n\r\n")
	res, err = http.ReadResponse(in, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("CONNECT got %d", res.StatusCode)
	}
	if err := p.Failure("blocked.test:443"); !errors.Is(err, errBlocked) {
		t.Errorf("Failure = %v", err)
	}
}

func TestFailedDialLooksLikeABrokenConnection(t *testing.T) {
	p, n := start(t, map[string]string{})
	if res, err := client(t, p).Get("http://down.test/"); err == nil {
		res.Body.Close()
		t.Errorf("got a response with status %d", res.StatusCode)
	}
	if err := p.Failure("down.test:80"); err == nil || !strings.Contains(err.Error(), "no route") {
		t.Errorf("Failure = %v", err)
	}
	_, in := raw(t, p, "CONNECT down.test:443 HTTP/1.1\r\nHost: down.test:443\r\n\r\n")
	res, err := http.ReadResponse(in, &http.Request{Method: http.MethodConnect})
	if err != nil || res.StatusCode != http.StatusBadGateway {
		t.Errorf("CONNECT got %v, %v", res, err)
	}

	n.mu.Lock()
	n.routes["down.test:80"] = site(t, func(http.ResponseWriter, *http.Request) {})
	n.mu.Unlock()
	res, err = client(t, p).Get("http://down.test/")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if err := p.Failure("down.test:80"); err != nil {
		t.Errorf("Failure after a success = %v", err)
	}
}

func TestNotAProxyRequest(t *testing.T) {
	p, n := start(t, nil)
	for _, request := range []string{
		"GET / HTTP/1.1\r\nHost: a.test\r\n\r\n",
		"OPTIONS * HTTP/1.1\r\nHost: a.test\r\n\r\n",
		"GET https://a.test/ HTTP/1.1\r\nHost: a.test\r\n\r\n",
		"GET file:///etc/passwd HTTP/1.1\r\nHost: a.test\r\n\r\n",
		"GET http://a.test/%zz HTTP/1.1\r\nHost: a.test\r\n\r\n",
		"CONNECT a.test HTTP/1.1\r\nHost: a.test\r\n\r\n",
		"CONNECT a.test:0 HTTP/1.1\r\nHost: a.test:0\r\n\r\n",
		"CONNECT a.test:443 HTTP/1.1\r\nHost: a.test:443\r\nContent-Length: 3\r\n\r\nabc",
		"POST http://a.test/ HTTP/1.1\r\nHost: a.test\r\nContent-Length: 3\r\nContent-Length: 4\r\n\r\nabcd",
		"POST http://a.test/ HTTP/1.1\r\nHost: a.test\r\nContent-Length : 3\r\n\r\nabc",
		"GET http://a.test/ HTTP/1.1\r\nHost: a.test\r\nX: 1\r\n folded: 2\nBad\x00: 1\r\n\r\n",
	} {
		_, in := raw(t, p, request)
		res, err := http.ReadResponse(in, nil)
		if err != nil {
			t.Errorf("%q: %v", request, err)
			continue
		}
		if res.StatusCode != http.StatusBadRequest {
			t.Errorf("%q got %d", request, res.StatusCode)
		}
	}
	if d := n.requests(); len(d) > 0 {
		t.Errorf("dialed %v", d)
	}
}

// A request with both lengths must reach the origin as exactly one request.
func TestNoSmuggling(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	origin := site(t, func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		mu.Lock()
		defer mu.Unlock()
		paths = append(paths, r.URL.Path)
	})
	p, _ := start(t, map[string]string{"a.test:80": origin})
	c, in := raw(t, p, "POST http://a.test/one HTTP/1.1\r\nHost: a.test\r\nContent-Length: 40\r\nTransfer-Encoding: chunked\r\n\r\n"+
		"0\r\n\r\nGET http://a.test/smuggled HTTP/1.1\r\n")
	_, _ = http.ReadResponse(in, nil)
	c.Close()
	mu.Lock()
	defer mu.Unlock()
	if len(paths) > 1 || len(paths) == 1 && paths[0] != "/one" {
		t.Errorf("the origin saw %v", paths)
	}
}

func TestHeaderLimit(t *testing.T) {
	p, n := start(t, nil)
	c, in := raw(t, p, "GET http://a.test/ HTTP/1.1\r\nHost: a.test\r\n")
	go func() {
		line := "X-Big: " + strings.Repeat("x", 64<<10) + "\r\n"
		for range 40 {
			if _, err := io.WriteString(c, line); err != nil {
				return
			}
		}
	}()
	if res, err := http.ReadResponse(in, nil); err == nil && res.StatusCode != http.StatusRequestHeaderFieldsTooLarge {
		t.Errorf("got %d", res.StatusCode)
	}
	if d := n.requests(); len(d) > 0 {
		t.Errorf("dialed %v", d)
	}
}

func TestBigBodies(t *testing.T) {
	const size = 64 << 20
	origin := site(t, func(w http.ResponseWriter, r *http.Request) {
		h := sha256.New()
		n, _ := io.Copy(h, r.Body)
		w.Header().Set("X-Sum", fmt.Sprintf("%d %x", n, h.Sum(nil)))
		_, _ = io.CopyN(w, zeros{}, size)
	})
	p, _ := start(t, map[string]string{"a.test:80": origin})
	h := sha256.New()
	res, err := client(t, p).Post("http://a.test/", "application/octet-stream", io.TeeReader(io.LimitReader(zeros{}, size), h))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	n, err := io.Copy(io.Discard, res.Body)
	if n != size || err != nil {
		t.Errorf("got %d bytes, %v", n, err)
	}
	if want := fmt.Sprintf("%d %x", size, h.Sum(nil)); res.Header.Get("X-Sum") != want {
		t.Errorf("the origin got %s, want %s", res.Header.Get("X-Sum"), want)
	}
}

type zeros struct{}

func (zeros) Read(b []byte) (int, error) { clear(b); return len(b), nil }

func TestStreamArrivesAtOnce(t *testing.T) {
	next := make(chan struct{})
	origin := site(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for i := range 3 {
			fmt.Fprintf(w, "data: %d\n\n", i)
			w.(http.Flusher).Flush()
			<-next
		}
	})
	p, _ := start(t, map[string]string{"a.test:80": origin})
	res, err := client(t, p).Get("http://a.test/")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	in := bufio.NewReader(res.Body)
	for i := range 3 {
		if line, err := in.ReadString('\n'); line != fmt.Sprintf("data: %d\n", i) {
			t.Fatalf("got %q, %v", line, err)
		}
		_, _ = in.ReadString('\n')
		next <- struct{}{} // the origin waits, so nothing may be held back
	}
}

func TestBrokenResponseStaysBroken(t *testing.T) {
	origin := rawServer(t, func(c *net.TCPConn) {
		_, _ = http.ReadRequest(bufio.NewReader(c))
		io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\nhalf")
	})
	p, _ := start(t, map[string]string{"a.test:80": origin})
	res, err := client(t, p).Get("http://a.test/")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if _, err := io.ReadAll(res.Body); err == nil {
		t.Error("a response that was cut short looks complete")
	}
}

func TestClientThatLeavesEndsTheRequest(t *testing.T) {
	arrived, left := make(chan struct{}), make(chan struct{})
	origin := site(t, func(_ http.ResponseWriter, r *http.Request) {
		close(arrived)
		<-r.Context().Done()
		close(left)
	})
	p, _ := start(t, map[string]string{"a.test:80": origin})
	c, _ := raw(t, p, "GET http://a.test/ HTTP/1.1\r\nHost: a.test\r\n\r\n")
	<-arrived
	c.Close()
	select {
	case <-left:
	case <-time.After(5 * time.Second):
		t.Error("the origin still waits")
	}
}

func TestConnectionsAreNotShared(t *testing.T) {
	origin := site(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, r.RemoteAddr) })
	p, n := start(t, map[string]string{"a.test:80": origin})
	seen := map[string]bool{}
	for range 2 {
		c := client(t, p)
		var last string
		for i := range 3 {
			res, err := c.Get("http://a.test/")
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(res.Body)
			res.Body.Close()
			if i > 0 && string(body) != last {
				t.Error("one client connection used two connections to the origin")
			}
			last = string(body)
		}
		if seen[last] {
			t.Error("two clients share a connection to the origin")
		}
		seen[last] = true
	}
	if d := n.requests(); len(d) != 2 {
		t.Errorf("dialed %v", d)
	}
}

func openTunnel(t *testing.T, p *Proxy, addr, early string) (*net.TCPConn, *bufio.Reader) {
	t.Helper()
	c, in := raw(t, p, "CONNECT "+addr+" HTTP/1.1\r\nHost: "+addr+"\r\nProxy-Connection: keep-alive\r\n\r\n"+early)
	res, err := http.ReadResponse(in, &http.Request{Method: http.MethodConnect})
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT: %v, %v", res, err)
	}
	return c, in
}

func TestTunnelEchoWithEarlyBytes(t *testing.T) {
	origin := rawServer(t, func(c *net.TCPConn) { _, _ = io.Copy(c, c) })
	p, n := start(t, map[string]string{"[2001:db8::1]:443": origin})
	c, in := openTunnel(t, p, "[2001:db8::1]:443", "early ")
	io.WriteString(c, "late")
	_ = c.CloseWrite()
	got, err := io.ReadAll(in)
	if string(got) != "early late" || err != nil {
		t.Errorf("got %q, %v", got, err)
	}
	if d := n.requests(); !slices.Equal(d, []string{"[2001:db8::1]:443"}) {
		t.Errorf("dialed %v", d)
	}
}

// The origin answers only after it has seen the end of the request.
func TestTunnelHalfClose(t *testing.T) {
	origin := rawServer(t, func(c *net.TCPConn) {
		sent, _ := io.ReadAll(c)
		time.Sleep(50 * time.Millisecond)
		_, _ = c.Write(bytes.ToUpper(sent))
	})
	p, _ := start(t, map[string]string{"a.test:443": origin})
	c, in := openTunnel(t, p, "a.test:443", "")
	io.WriteString(c, "hello")
	_ = c.CloseWrite()
	if got, err := io.ReadAll(in); string(got) != "HELLO" || err != nil {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestTunnelEndsWhenTheOtherSideStaysSilent(t *testing.T) {
	ended := make(chan struct{})
	defer close(ended)
	origin := rawServer(t, func(c *net.TCPConn) {
		_, _ = io.Copy(io.Discard, c)
		<-ended // never closes by itself
	})
	p, _ := start(t, map[string]string{"a.test:443": origin})
	p.halfLimit = 100 * time.Millisecond
	c, in := openTunnel(t, p, "a.test:443", "")
	_ = c.CloseWrite()
	if _, err := io.ReadAll(in); err != nil {
		t.Errorf("the tunnel did not end: %v", err)
	}
}

func TestCloseEndsEverything(t *testing.T) {
	origin := rawServer(t, func(c *net.TCPConn) { _, _ = io.Copy(io.Discard, c) })
	routes := map[string]string{"a.test:443": origin, "a.test:80": origin}
	n := &network{routes: routes}
	waiting := make(chan struct{})
	p, err := Start(func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == "slow.test:443" || addr == "slow.test:80" {
			waiting <- struct{}{}
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return n.dial(ctx, network, addr)
	})
	if err != nil {
		t.Fatal(err)
	}
	_, inTunnel := openTunnel(t, p, "a.test:443", "")
	_, inRequest := raw(t, p, "GET http://a.test/ HTTP/1.1\r\nHost: a.test\r\n\r\n")
	raw(t, p, "") // a connection that says nothing
	raw(t, p, "CONNECT slow.test:443 HTTP/1.1\r\nHost: slow.test:443\r\n\r\n")
	raw(t, p, "GET http://slow.test/ HTTP/1.1\r\nHost: slow.test\r\n\r\n")
	<-waiting
	<-waiting
	begin := time.Now()
	if err := p.Close(); err != nil {
		t.Error(err)
	}
	if err := p.Close(); err != nil {
		t.Error("second Close:", err)
	}
	if d := time.Since(begin); d > time.Second {
		t.Errorf("Close took %v", d)
	}
	for _, in := range []*bufio.Reader{inTunnel, inRequest} {
		if _, err := in.ReadByte(); err == nil {
			t.Error("a connection survived")
		}
	}
	if _, err := net.Dial("tcp", p.Addr()); err == nil {
		t.Error("the port is still open")
	}
	checkNothingRuns(t)
	if err := p.Failure("slow.test:443"); err != nil {
		t.Errorf("a cancelled dial counts as a failure: %v", err)
	}
}

// echo answers while it still reads.
func echo(w http.ResponseWriter, r *http.Request) {
	_ = http.NewResponseController(w).EnableFullDuplex()
	_, _ = io.Copy(w, r.Body)
}

func TestAnswerBeforeTheEndOfTheRequest(t *testing.T) {
	const size = 8 << 20
	p, _ := start(t, map[string]string{"a.test:80": site(t, echo)})
	res, err := client(t, p).Post("http://a.test/", "", io.LimitReader(zeros{}, size))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if n, err := io.Copy(io.Discard, res.Body); n != size || err != nil {
		t.Errorf("got %d bytes, %v", n, err)
	}
}

func TestManyClientsAtOnce(t *testing.T) {
	origin := site(t, echo)
	p, _ := start(t, map[string]string{"a.test:80": origin})
	var all sync.WaitGroup
	for i := range 40 {
		c := client(t, p)
		all.Go(func() {
			for j := range 20 {
				want := strings.Repeat(fmt.Sprint(i, j, " "), 1000)
				res, err := c.Post("http://a.test/", "text/plain", strings.NewReader(want))
				if err != nil {
					t.Error(err)
					return
				}
				got, _ := io.ReadAll(res.Body)
				res.Body.Close()
				if string(got) != want {
					t.Error("mixed up")
				}
			}
		})
	}
	all.Wait()
}

func TestUpgradeOverPlainHTTP(t *testing.T) {
	origin := rawServer(t, func(c *net.TCPConn) {
		in := bufio.NewReader(c)
		_, _ = http.ReadRequest(in)
		io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: echo\r\n\r\n")
		_, _ = io.Copy(c, in)
	})
	p, _ := start(t, map[string]string{"a.test:80": origin})
	c, in := raw(t, p, "GET http://a.test/ HTTP/1.1\r\nHost: a.test\r\nConnection: Upgrade\r\nUpgrade: echo\r\n\r\n")
	res, err := http.ReadResponse(in, nil)
	if err != nil || res.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("got %v, %v", res, err)
	}
	io.WriteString(c, "ping")
	got := make([]byte, 4)
	if _, err := io.ReadFull(in, got); string(got) != "ping" {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestWithoutRefusalsEveryErrorIsOne(t *testing.T) {
	p, err := Start((&network{}).dial)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	res, err := client(t, p).Get("http://down.test/")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("got %d", res.StatusCode)
	}
}
