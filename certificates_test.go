package saltimbanque

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

func clientCertificate(t *testing.T, name, origin string) ClientCertificate {
	t.Helper()
	cert, key, err := testserver.ClientCert(name)
	if err != nil {
		t.Fatal(err)
	}
	return ClientCertificate{Origin: origin, Cert: cert, Key: key}
}

func TestClientCertificatesThatAreWrong(t *testing.T) {
	b := launchBrowser(t)
	good := clientCertificate(t, "alice", "https://bank.test")
	other := clientCertificate(t, "bob", "https://bank.test")
	for want, c := range map[string]ClientCertificate{
		"Origin is like":  {Origin: "http://bank.test", Cert: good.Cert, Key: good.Key},
		"needs a Cert":    {Origin: good.Origin, Cert: good.Cert},
		"does not match":  {Origin: good.Origin, Cert: good.Cert, Key: other.Key},
		"failed to find":  {Origin: good.Origin, Cert: []byte("no PEM"), Key: good.Key},
		"https://ok.test": {Origin: "https://ok.test/login", Cert: good.Cert, Key: good.Key},
	} {
		_, inBrowser := b.NewPage(testContext(t), ClientCertificates(good, c))
		_, alone := NewAPI(testContext(t), ClientCertificates(good, c))
		for _, err := range []error{inBrowser, alone} {
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), want) {
				t.Errorf("want %q: %v", want, err)
			}
		}
	}
}

// The browser talks to our proxy, but the caller asks about the server.
func TestClientCertificatesShowTheServer(t *testing.T) {
	s := startServer(t)
	port, err := s.Certified("h2")
	if err != nil {
		t.Fatal(err)
	}
	address := "https://localhost:" + port + "/"
	blocked := func(ctx context.Context, network, addr string) (net.Conn, error) {
		if strings.HasPrefix(addr, "blocked.test") {
			return nil, ErrBlocked
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	b := launchBrowser(t, Dialer(blocked))
	p, err := b.NewPage(testContext(t), IgnoreHTTPSErrors(), ClientCertificates(clientCertificate(t, "alice", address)))
	if err != nil {
		t.Fatal(err)
	}
	res, err := p.Goto(testContext(t), address)
	if err != nil {
		t.Fatal(err)
	}
	if c, err := res.TLS(testContext(t)); err != nil || res.Status() != 200 || c == nil || c.Issuer != "saltimbanque test server" || c.Protocol != "TLS 1.3" {
		t.Errorf("status %d, %+v", res.Status(), c)
	}
	if _, err := p.Goto(testContext(t), "https://blocked.test/"); !errors.Is(err, ErrBlocked) {
		t.Error(err)
	}
	// Another context of the same browser has nothing of it.
	other, err := b.NewPage(testContext(t), IgnoreHTTPSErrors())
	if err != nil {
		t.Fatal(err)
	}
	if res, err := other.Goto(testContext(t), address); err != nil || res.Status() != 401 {
		t.Errorf("%v, %v", res, err)
	}
}
