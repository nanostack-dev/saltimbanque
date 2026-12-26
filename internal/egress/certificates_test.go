package egress

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

// The files were made with OpenSSL 3.0, all from one key.
func TestEncryptedKeys(t *testing.T) {
	read := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join("testdata", "keys", name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	cert := read("cert.pem")
	add := func(key []byte, password string) error {
		var c Certificates
		return c.Add("https://bank.test", cert, key, password)
	}
	for _, name := range []string{"aes128.pem", "aes256.pem", "des3.pem", "legacy.pem"} {
		if err := add(read(name), "swordfish"); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		for _, wrong := range []string{"", "sword"} {
			if err := add(read(name), wrong); !errors.Is(err, errPassword) {
				t.Errorf("%s with the password %q: %v", name, wrong, err)
			}
		}
	}
	if err := add(read("scrypt.pem"), "swordfish"); !errors.Is(err, errEncryption) {
		t.Error(err)
	}
	for _, key := range []string{"", "no key", "-----BEGIN ENCRYPTED PRIVATE KEY-----\nMAA=\n-----END ENCRYPTED PRIVATE KEY-----\n"} {
		if err := add([]byte(key), "swordfish"); err == nil {
			t.Errorf("%q is a key", key)
		}
	}
}

func FuzzDecryptPKCS8(f *testing.F) {
	f.Add([]byte{0x30, 0}, "x")
	f.Fuzz(func(_ *testing.T, der []byte, password string) {
		if len(der) < 4096 {
			_, _ = decryptPKCS8(der, password)
		}
	})
}

func TestOriginOfACertificate(t *testing.T) {
	for origin, want := range map[string]string{
		"https://Bank.test": "bank.test:443", "https://bank.test/": "bank.test:443", "https://localhost:8443": "localhost:8443", "https://[::1]:1/": "[::1]:1",
		"": "", "bank.test": "", "http://bank.test": "", "https://": "", "https://bank.test/login": "", "https://ada:x@bank.test": "", "https://bank.test?x": "",
	} {
		if got, err := serverOf(origin); got != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q, %v", origin, got, err)
		}
	}
	var none *Certificates
	if none.For("bank.test:443") != nil {
		t.Error("there is no certificate")
	}
}

// intercepted starts a proxy that shows the certificate of alice to the server at addr, and
// returns a client that uses it like a browser.
func intercepted(t *testing.T, addr string, intercepts *Interception) (*Proxy, *http.Client) {
	t.Helper()
	cert, key, err := testserver.ClientCert("alice")
	if err != nil {
		t.Fatal(err)
	}
	intercepts.Certificates = &Certificates{}
	if err := intercepts.Certificates.Add("https://"+addr, cert, key, ""); err != nil {
		t.Fatal(err)
	}
	p, err := StartChained((&net.Dialer{}).DialContext, nil, intercepts)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: p.Addr()}), TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, DisableKeepAlives: true}
	t.Cleanup(func() {
		if err := p.Close(); err != nil {
			t.Error(err)
		}
		checkNothingRuns(t)
	})
	return p, &http.Client{Transport: transport}
}

func TestInterceptionChecksTheServer(t *testing.T) {
	site := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "hello") }))
	defer site.Close()
	addr := site.Listener.Addr().String()
	p, client := intercepted(t, addr, &Interception{})
	if _, err := client.Get("https://" + addr); err == nil {
		t.Error("an unknown certificate passed")
	}
	err := p.Failure(addr)
	if _, untrusted := errors.AsType[*tls.CertificateVerificationError](err); !untrusted || !errors.Is(err, ErrTLS) {
		t.Errorf("the reason is %v", err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(site.Certificate())
	for name, how := range map[string]*Interception{"known": {roots: roots}, "lax": {Lax: true}} {
		_, client := intercepted(t, addr, how)
		var seen string
		for range 2 {
			res, err := client.Get("https://" + addr)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			body, _ := io.ReadAll(res.Body)
			res.Body.Close()
			shown, is := res.TLS.PeerCertificates[0], site.Certificate()
			if string(body) != "hello" || shown.Issuer.String() != is.Issuer.String() || !shown.NotAfter.Equal(is.NotAfter) || strings.Join(shown.DNSNames, " ") != strings.Join(is.DNSNames, " ") {
				t.Errorf("%s: %q with %v", name, body, shown.Issuer)
			}
			if seen != "" && seen != string(shown.Raw) {
				t.Errorf("%s: another certificate each time", name)
			}
			seen = string(shown.Raw)
		}
	}
}

// A browser that goes away, or a proxy that ends, must not wait for a silent server.
func TestInterceptionOfASilentServer(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		if c, err := l.Accept(); err == nil {
			accepted <- c
		}
	}()
	p, _ := intercepted(t, l.Addr().String(), &Interception{Lax: true})
	c, err := net.Dial("tcp", p.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, _ = io.WriteString(c, "CONNECT "+l.Addr().String()+" HTTP/1.1\r\nHost: "+l.Addr().String()+"\r\n\r\n")
	if line, err := bufio.NewReader(c).ReadString('\n'); err != nil || !strings.Contains(line, "200") {
		t.Fatal(line, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	go func() { _ = tls.Client(c, &tls.Config{InsecureSkipVerify: true}).HandshakeContext(ctx) }()
	server := <-accepted
	defer server.Close()
	if _, err := server.Read(make([]byte, 1)); err != nil { // the handshake has begun
		t.Fatal(err)
	}
	began := time.Now()
	if err := p.Close(); err != nil {
		t.Error(err)
	}
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("Close took %v", took)
	}
}

// The words of the server get lost when the browser writes at the moment that it goes away.
func TestReasonOfAServerThatGoesAway(t *testing.T) {
	refused := &net.OpError{Op: "remote error", Err: errors.New("bad certificate")}
	for _, c := range []struct {
		name                 string
		asked, sent, answers bool
		errs                 []error
		want                 string
	}{
		{"its words", true, false, false, []error{refused}, "ended it: bad certificate"},
		{"its words come last", true, true, false, []error{syscall.EPIPE, refused}, "ended it: bad certificate"},
		{"its words come first", true, true, false, []error{refused, syscall.EPIPE}, "ended it: bad certificate"},
		{"no words", true, true, false, []error{io.EOF, syscall.EPIPE}, "client certificate, and then ended it: EOF"},
		{"nothing was asked of it", true, false, false, []error{io.EOF}, ""},
		{"it wanted no certificate", false, true, false, []error{io.EOF}, ""},
		{"it had answered", true, true, true, []error{io.EOF}, ""},
		{"we went away", true, true, false, []error{net.ErrClosed}, ""},
	} {
		got := ""
		a := &asking{refused: func(err error) { got = err.Error() }, sent: c.sent}
		a.asked.Store(c.asked)
		if c.answers {
			a.look(true, nil)
		}
		for _, err := range c.errs {
			a.look(false, err)
		}
		if (got == "") != (c.want == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q", c.name, got)
		}
	}
}
