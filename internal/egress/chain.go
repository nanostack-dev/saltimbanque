package egress

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// Chain is a second proxy, to which connections go in place of the server itself. It knows
// the login, so that nobody else needs it: not the browser, and no other program that reads
// the arguments of the browser.
type Chain struct {
	proxy  *url.URL // with the login
	direct []func(host, port string) bool
	tls    *tls.Config // of the connection to an https proxy
}

// ErrChain is matched by the errors of the second proxy.
var ErrChain = errors.New("the proxy did not connect")

var defaultPorts = map[string]string{"http": "80", "https": "443", "socks5": "1080"}

// NewChain describes an http, https or socks5 proxy; without a protocol it is an http one. A
// connection to a host of bypass goes straight there: "shop.test", "*.shop.test" or
// ".shop.test" for what is below it, "10.0.0.0/8", each with a port if only that one counts.
// Without trust, any certificate of an https proxy will do.
func NewChain(address, username, password string, bypass []string, trust bool) (*Chain, error) {
	if !strings.Contains(address, "://") {
		address = "http://" + address
	}
	u, err := url.Parse(address)
	if err != nil {
		// The reason can quote a part of a password.
		return nil, errors.New("the address of the proxy cannot be read: write one like http://proxy:3128, and give the login beside it")
	}
	port := defaultPorts[u.Scheme]
	switch {
	case port == "":
		return nil, fmt.Errorf("a proxy has an address with http, https or socks5, not %s", u.Scheme)
	case u.Hostname() == "" || u.Path != "" && u.Path != "/" || u.RawQuery != "":
		return nil, errors.New("the address of the proxy must be like http://proxy:3128")
	case u.User != nil && username+password != "":
		return nil, errors.New("the login of the proxy is there twice: in its address, and beside it")
	case u.Port() != "":
		port = u.Port()
	}
	c := &Chain{proxy: &url.URL{Scheme: u.Scheme, Host: net.JoinHostPort(u.Hostname(), port), User: u.User}, tls: &tls.Config{InsecureSkipVerify: !trust}} //nolint:gosec // the caller decides
	if username+password != "" {
		c.proxy.User = url.UserPassword(username, password)
	}
	if user, pass := c.login(); u.Scheme == "socks5" && c.proxy.User != nil && (len(user) == 0 || len(user) > 255 || len(pass) == 0 || len(pass) > 255) {
		return nil, errors.New("the user and the password of a socks5 proxy have 1 to 255 characters")
	}
	for _, entry := range bypass {
		fits, err := parseBypass(entry)
		if err != nil {
			return nil, err
		}
		c.direct = append(c.direct, fits)
	}
	return c, nil
}

// Secrets returns the password, and the form that a header has of the login.
func (c *Chain) Secrets() []string {
	if c == nil || c.proxy.User == nil {
		return nil
	}
	_, password := c.login()
	return []string{password, c.basic()}
}

func (c *Chain) basic() string {
	user, password := c.login()
	return base64.StdEncoding.EncodeToString([]byte(user + ":" + password))
}

func (c *Chain) login() (user, password string) {
	password, _ = c.proxy.User.Password()
	return c.proxy.User.Username(), password
}

func parseBypass(entry string) (func(host, port string) bool, error) {
	text := strings.ToLower(strings.TrimSpace(entry))
	if text == "" || strings.ContainsAny(text, " ,;<>@") || strings.Contains(text, "://") {
		return nil, fmt.Errorf("%q does not say what goes past the proxy: write one host for each entry, such as shop.test or .shop.test", entry)
	}
	if network, err := netip.ParsePrefix(text); err == nil {
		return func(host, _ string) bool {
			at, err := netip.ParseAddr(host)
			return err == nil && network.Contains(at.Unmap())
		}, nil
	}
	want, only := strings.Trim(text, "[]"), ""
	if host, port, err := net.SplitHostPort(text); err == nil {
		want, only = host, port
	}
	if strings.HasPrefix(want, ".") {
		want = "*" + want
	}
	pattern, err := regexp.Compile("^" + strings.ReplaceAll(regexp.QuoteMeta(want), `\*`, ".*") + "$")
	if err != nil {
		return nil, err
	}
	return func(host, port string) bool { return (only == "" || only == port) && pattern.MatchString(host) }, nil
}

// skips reports whether a connection goes past the proxy.
func (c *Chain) skips(addr string) bool {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, fits := range c.direct {
		if fits(host, port) {
			return true
		}
	}
	return false
}

// Forward is for http.Transport.Proxy: a request for an http:// address goes to an http proxy
// as it is, without a tunnel, which many proxies refuse for such an address. All other
// connections are for the function of Dialer.
func (c *Chain) Forward(r *http.Request) (*url.URL, error) {
	if c == nil || c.proxy.Scheme == "socks5" || r.URL.Scheme != "http" || c.skips(hostPort(r.URL)) {
		return nil, nil //nolint:nilnil // as http.Transport wants it
	}
	return c.proxy, nil
}

// TLS is for http.Transport.TLSClientConfig, for a proxy that speaks TLS.
func (c *Chain) TLS() *tls.Config {
	if c == nil {
		return nil
	}
	return c.tls
}

// Refused returns an error when the proxy did not take the login of a request that Forward
// sent there.
func (c *Chain) Refused(status int) error {
	if c == nil || status != http.StatusProxyAuthRequired {
		return nil
	}
	return c.fail(errors.New("it refuses the login: check Username and Password"))
}

func (c *Chain) fail(err error) error {
	if errors.Is(err, ErrChain) {
		return err
	}
	return fmt.Errorf("%w: %s: %w", ErrChain, c.proxy.Host, err)
}

// Dialer returns a function that opens connections through the proxy. Those to the proxy
// itself, and those that go past it, are opened by dial.
func (c *Chain) Dialer(dial DialFunc) DialFunc {
	if c == nil {
		return dial
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == c.proxy.Host || c.skips(addr) {
			return dial(ctx, network, addr)
		}
		raw, err := dial(ctx, network, c.proxy.Host)
		if err != nil {
			return nil, c.fail(err)
		}
		stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
		tunnel, err := c.open(ctx, raw, addr)
		if !stop() {
			err = ctx.Err()
		}
		if err != nil {
			_ = raw.Close()
			return nil, c.fail(err)
		}
		return tunnel, nil
	}
}

func (c *Chain) open(ctx context.Context, raw net.Conn, addr string) (net.Conn, error) {
	switch c.proxy.Scheme {
	case "socks5":
		return raw, c.socks(raw, addr)
	case "https":
		secure := c.tls.Clone()
		secure.ServerName, secure.NextProtos = c.proxy.Hostname(), []string{"http/1.1"}
		client := tls.Client(raw, secure)
		if err := client.HandshakeContext(ctx); err != nil {
			return nil, err
		}
		raw = client
	}
	return c.connect(raw, addr)
}

// connect asks an http proxy for a tunnel.
func (c *Chain) connect(to net.Conn, addr string) (net.Conn, error) {
	head := "CONNECT " + addr + " HTTP/1.1\r\nHost: " + addr + "\r\n"
	if c.proxy.User != nil {
		head += "Proxy-Authorization: Basic " + c.basic() + "\r\n"
	}
	if _, err := io.WriteString(to, head+"\r\n"); err != nil {
		return nil, err
	}
	from := bufio.NewReader(io.LimitReader(to, headerBytes))
	answer, err := http.ReadResponse(from, &http.Request{Method: http.MethodConnect}) //nolint:bodyclose // what follows is the tunnel
	if err != nil {
		return nil, fmt.Errorf("it is no http proxy, or it is closing: %w", err)
	}
	if err := c.Refused(answer.StatusCode); err != nil {
		return nil, err
	}
	if answer.StatusCode < 200 || answer.StatusCode > 299 {
		return nil, fmt.Errorf("it answers %q for %s", answer.Status, addr)
	}
	early, err := from.Peek(from.Buffered())
	if err != nil || len(early) == 0 {
		return to, err
	}
	return &earlyConn{to, bytes.NewReader(early)}, nil
}

// earlyConn has bytes that came together with the answer of the proxy.
type earlyConn struct {
	net.Conn
	early *bytes.Reader
}

func (c *earlyConn) Read(p []byte) (int, error) {
	if c.early.Len() > 0 {
		return c.early.Read(p)
	}
	return c.Conn.Read(p)
}

func (c *earlyConn) CloseWrite() error {
	if w, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return w.CloseWrite()
	}
	return errors.ErrUnsupported
}

// socksReplies are the texts of RFC 1928, section 6.
var socksReplies = map[byte]string{
	1: "general failure", 2: "not allowed by its rules", 3: "network unreachable", 4: "host unreachable", 5: "connection refused",
	6: "time ran out on the way", 7: "command not supported", 8: "address type not supported",
}

// socks asks a socks5 proxy for a connection, by RFC 1928 and RFC 1929. The proxy resolves the
// name.
func (c *Chain) socks(to net.Conn, addr string) error {
	const version, none, password, refused = 5, 0, 2, 0xff
	host, portText, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		return err
	}
	greeting := []byte{version, 1, none}
	if c.proxy.User != nil {
		greeting = []byte{version, 2, none, password}
	}
	answer := make([]byte, 2)
	if err := exchange(to, greeting, answer); err != nil {
		return err
	}
	switch {
	case answer[0] != version:
		return errors.New("it does not speak socks5")
	case answer[1] == password && c.proxy.User != nil:
		user, pass := c.login()
		login := append([]byte{1, byte(len(user))}, user...)
		login = append(append(login, byte(len(pass))), pass...)
		if err := exchange(to, login, answer); err != nil {
			return err
		}
		if answer[1] != 0 {
			return errors.New("it refuses the login: check Username and Password")
		}
	case answer[1] == refused && c.proxy.User == nil:
		return errors.New("it wants a login: give it a Username and a Password")
	case answer[1] != none:
		return errors.New("it wants a login of a kind that is not supported")
	}
	request := []byte{version, 1, 0}
	switch at, err := netip.ParseAddr(host); {
	case err == nil && at.Is4():
		request = append(append(request, 1), at.AsSlice()...)
	case err == nil:
		request = append(append(request, 4), at.AsSlice()...)
	case len(host) > 255:
		return fmt.Errorf("a name of %d characters is too long for socks5", len(host))
	default:
		request = append(append(request, 3, byte(len(host))), host...)
	}
	reply := make([]byte, 5) // with the first byte of the address, which can be its length
	if err := exchange(to, binary.BigEndian.AppendUint16(request, uint16(port)), reply); err != nil {
		return err
	}
	if reply[1] != 0 {
		return fmt.Errorf("it cannot reach %s: %s", addr, cmp.Or(socksReplies[reply[1]], "unknown reason"))
	}
	left := map[byte]int{1: 4, 3: int(reply[4]) + 1, 4: 16}[reply[3]]
	if left == 0 {
		return errors.New("its answer is not socks5")
	}
	_, err = io.ReadFull(to, make([]byte, left-1+2))
	return err
}

func exchange(with net.Conn, say, hear []byte) error {
	if _, err := with.Write(say); err != nil {
		return err
	}
	if _, err := io.ReadFull(with, hear); err != nil {
		return fmt.Errorf("it is no socks5 proxy, or it is closing: %w", err)
	}
	return nil
}
