package egress

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

func chain(t *testing.T, address, user, password string, bypass ...string) *Chain {
	t.Helper()
	c, err := NewChain(address, user, password, bypass, false)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// behind starts a proxy with a second one behind it, and a client that uses it as a browser.
func behind(t *testing.T, c *Chain, dial DialFunc) (*Proxy, *http.Client) {
	t.Helper()
	p, err := StartChained(dial, c, nil, errBlocked)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: p.Addr()}), TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	t.Cleanup(func() {
		transport.CloseIdleConnections()
		if err := p.Close(); err != nil {
			t.Error(err)
		}
		checkNothingRuns(t)
	})
	return p, &http.Client{Transport: transport}
}

// inTLS puts TLS in front of a server.
func inTLS(t *testing.T, addr string) string {
	t.Helper()
	cert := httptest.NewUnstartedServer(nil)
	cert.StartTLS()
	defer cert.Close()
	l, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: cert.TLS.Certificates, NextProtos: []string{"http/1.1"}})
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
			go func() {
				defer c.Close()
				to, err := net.Dial("tcp", addr)
				if err != nil {
					return
				}
				defer to.Close()
				go func() { io.Copy(to, c); to.Close() }()
				io.Copy(c, to)
			}()
		}
	}()
	return "https://" + l.Addr().String()
}

func TestChain(t *testing.T) {
	s := testserver.Start(t)
	s.ProxyLogin("ada:sec:ret")
	host := strings.TrimPrefix(s.Cross, "http://")
	for name, address := range map[string]string{"http": s.Cross, "bare": host, "https": inTLS(t, host), "socks5": s.Socks} {
		t.Run(name, func(t *testing.T) {
			var dialed []string
			c := chain(t, address, "ada", "sec:ret")
			p, client := behind(t, c, func(ctx context.Context, network, addr string) (net.Conn, error) {
				dialed = append(dialed, addr) // one request after the other
				return (&net.Dialer{}).DialContext(ctx, network, addr)
			})
			s.Proxied()
			for _, address := range []string{"http://one.test:81/title.html", "https://two.test/simple.json", "http://10.1.2.3/title.html", "http://[2001:db8::1]:82/title.html"} {
				answer, err := client.Get(address)
				if err != nil {
					t.Fatalf("%s: %v", address, err)
				}
				answer.Body.Close()
				if answer.StatusCode != http.StatusOK {
					t.Errorf("%s: %s", address, answer.Status)
				}
			}
			for _, path := range []string{"/echo/a|b/%41%7c?x=%7c|", "/echo?", "/echo//x"} {
				_, from := raw(t, p, "GET http://one.test"+path+" HTTP/1.1\r\nHost: one.test\r\nProxy-Connection: keep-alive\r\nX-Mine: 1\r\n\r\n")
				answer, err := http.ReadResponse(from, nil)
				if err != nil {
					t.Fatal(err)
				}
				var sent struct {
					URL     string
					Headers map[string]string
				}
				err = json.NewDecoder(answer.Body).Decode(&sent)
				if err != nil || sent.URL != path || sent.Headers["host"] != "one.test" || sent.Headers["x-mine"] != "1" || sent.Headers["proxy-connection"] != "" {
					t.Errorf("%s: the server got %+v, %v", path, sent, err)
				}
				answer.Body.Close()
			}
			if got, want := s.Proxied(), []string{"10.1.2.3:80", "[2001:db8::1]:82", "one.test:80", "one.test:81", "two.test:443"}; !slices.Equal(got, want) {
				t.Errorf("the second proxy was asked for %q", got)
			}
			for _, addr := range dialed {
				if addr != c.proxy.Host {
					t.Errorf("dialed %q, not the proxy", addr)
				}
			}
		})
	}
}

func TestChainThatFails(t *testing.T) {
	s := testserver.Start(t)
	s.ProxyLogin("ada:secret")
	host := strings.TrimPrefix(s.Cross, "http://")
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }))
	defer plain.Close()
	trusting, err := NewChain(inTLS(t, host), "", "", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name  string
		chain *Chain
		url   string
		want  string
	}{
		{"http, wrong login", chain(t, s.Cross, "ada", "wrong"), "http://one.test/", "refuses the login"},
		{"tunnel, wrong login", chain(t, s.Cross, "ada", "wrong"), "https://one.test/", "refuses the login"},
		{"socks, wrong login", chain(t, s.Socks, "ada", "wrong"), "http://one.test/", "refuses the login"},
		{"socks, no login", chain(t, s.Socks, "", ""), "https://one.test/", "wants a login"},
		{"another answer", chain(t, plain.URL, "", ""), "https://one.test/", "418 I'm a teapot"},
		{"no socks", chain(t, "socks5://"+rawServer(t, func(c *net.TCPConn) { io.WriteString(c, "HTTP/1.1 400 Bad Request\r\n\r\n") }), "", ""), "https://one.test/", "does not speak socks5"},
		{"certificate", trusting, "https://one.test/", "certificate"},
		{"certificate, no tunnel", trusting, "http://one.test/", "certificate"},
		{"blocked", chain(t, "http://blocked.test", "", ""), "https://one.test/", "not on the list"},
		{"nobody there", chain(t, "http://gone.test", "", ""), "http://one.test/", "no route"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, client := behind(t, c.chain, func(ctx context.Context, network, addr string) (net.Conn, error) {
				switch addr {
				case "blocked.test:80":
					return nil, errBlocked
				case "gone.test:80":
					return nil, errors.New("no route")
				}
				return (&net.Dialer{}).DialContext(ctx, network, addr)
			})
			answer, err := client.Get(c.url)
			if err == nil {
				answer.Body.Close()
				if answer.StatusCode != http.StatusForbidden || c.name != "blocked" {
					t.Errorf("the browser gets %s", answer.Status)
				}
			}
			addr := "one.test:80"
			if strings.HasPrefix(c.url, "https") {
				addr = "one.test:443"
			}
			if err := p.Failure(addr); !errors.Is(err, ErrChain) || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "wrong") {
				t.Errorf("the reason is %v, want %q", err, c.want)
			}
		})
	}
}

// A proxy that says nothing holds nobody longer than the context.
func TestChainThatIsSilent(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	for _, kind := range []string{"http://", "https://", "socks5://"} {
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		_, err := chain(t, kind+l.Addr().String(), "", "").Dialer((&net.Dialer{}).DialContext)(ctx, "tcp", "one.test:443")
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s: %v", kind, err)
		}
		cancel()
	}
}

// The first bytes of a server can come together with the answer of the proxy.
func TestChainWithEarlyBytes(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		http.ReadRequest(bufio.NewReader(c))
		io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\nhello")
	}()
	c, err := chain(t, l.Addr().String(), "", "").Dialer((&net.Dialer{}).DialContext)(t.Context(), "tcp", "one.test:25")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if text, err := io.ReadAll(c); string(text) != "hello" {
		t.Errorf("got %q, %v", text, err)
	}
}

func TestChainAddresses(t *testing.T) {
	for _, address := range []string{"", "ftp://proxy", "socks4://proxy:1080", "http://", "http://proxy/path", "http://proxy?x", "http://a:hidden@proxy:99999999 ", "http://a:hidden@proxy", "http://a:hidden/b@proxy", "socks5://proxy"} {
		user := "ada"
		if strings.HasPrefix(address, "socks5") {
			user = strings.Repeat("a", 256)
		}
		if _, err := NewChain(address, user, "secret", nil, true); err == nil || strings.Contains(err.Error(), "hidden") {
			t.Errorf("%q: %v", address, err)
		}
	}
	for _, entry := range []string{"", "a.test, b.test", "a.test b.test", "http://a.test", "<loopback>"} {
		if _, err := NewChain("proxy", "", "", []string{entry}, true); err == nil {
			t.Errorf("bypass %q: no error", entry)
		}
	}
	for address, want := range map[string]string{"http://ada:pw@proxy": "proxy:80", "https://proxy/": "proxy:443", "socks5://[::1]": "[::1]:1080", "10.0.0.1:3128": "10.0.0.1:3128"} {
		if c := chain(t, address, "", ""); c.proxy.Host != want {
			t.Errorf("%s is %s, want %s", address, c.proxy.Host, want)
		}
	}
}

// Most rows are those of library/proxy-pattern.spec.ts of Playwright, PR-040.
func TestBypass(t *testing.T) {
	for entry, hosts := range map[string]string{
		"*":              "example.com:80 localhost:3000 127.0.0.1:9222 [::1]:5000",
		".com:80":        "example.com:80 some.long.example.com:80 -com:80 -example.com:81 -localhost:3000",
		"example.com":    "example.com:80 example.com:81 EXAMPLE.com.:80 -some.example.com:80 -myexample.com:80 -example.com.evil:80",
		"*.com":          "example.com:80 some.long.example.com:80 -example.org:80 -127.0.0.1:80",
		"shop-*.test":    "shop-1.test:80 -shop.test:80",
		"10.0.0.0/8":     "10.1.2.3:80 [::ffff:10.1.2.3]:80 -11.1.2.3:80 -10.example.com:80",
		"[::1]:5000":     "[::1]:5000 -[::1]:5001",
		"::1":            "[::1]:5000",
		"LocalHost:3000": "localhost:3000 -localhost:3001",
	} {
		c := chain(t, "proxy:3128", "", "", entry)
		for _, addr := range strings.Fields(hosts) {
			addr, not := strings.CutPrefix(addr, "-")
			if c.skips(addr) == not {
				t.Errorf("%q and %s: goes to the proxy: %v", entry, addr, !not)
			}
		}
	}
}
