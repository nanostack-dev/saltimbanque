package saltimbanque

import (
	"cmp"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/url"

	"github.com/nanostack-dev/saltimbanque/internal/egress"
)

// ClientCertificate is what a client shows to a server that asks who it is.
type ClientCertificate struct {
	Origin string // of the server, https://bank.test or https://localhost:8443

	// Cert can have the certificates that have signed it after it. Both are PEM, the text
	// that starts with -----BEGIN. openssl makes it from a .p12 or .pfx file:
	//
	//	openssl pkcs12 -in client.p12 -nodes -out client.pem
	Cert, Key []byte
	Password  string // of an encrypted key
}

// ClientCertificates shows certificates to the servers that ask for one. Of several for a
// server, it gets the first one that fits its question.
//
//	page, err := browser.NewPage(ctx, saltimbanque.ClientCertificates(saltimbanque.ClientCertificate{
//		Origin: "https://bank.test", Cert: cert, Key: key,
//	}))
//
// A browser gives nobody its keys to use, so in such a context saltimbanque itself makes the
// secure connections, to all servers, and checks their certificates with those that this
// computer trusts, unless there is IgnoreHTTPSErrors. The browser never gets the key.
func ClientCertificates(list ...ClientCertificate) SharedOption {
	return sharedOption(func(c *contextConfig) { c.certificates = list })
}

// newCertificates returns nil without any.
func newCertificates(list []ClientCertificate) (*egress.Certificates, error) {
	if len(list) == 0 {
		return nil, nil //nolint:nilnil // without any
	}
	all := &egress.Certificates{}
	for _, k := range list {
		if err := all.Add(k.Origin, k.Cert, k.Key, k.Password); err != nil {
			return nil, fmt.Errorf("%w: the client certificate for %q: %w", ErrInvalid, withoutLogin(k.Origin), err)
		}
	}
	return all, nil
}

// trustHint says what helps against a certificate that nobody knows.
func trustHint(err error) error {
	if _, untrusted := errors.AsType[*tls.CertificateVerificationError](err); untrusted {
		return fmt.Errorf("%w: IgnoreHTTPSErrors accepts the certificate of a test server", err)
	}
	return err
}

// serverAddress returns the host and port of an address of a server.
func serverAddress(u *url.URL) string {
	port := map[string]string{"http": "80", "https": "443", "ws": "80", "wss": "443"}[u.Scheme]
	return net.JoinHostPort(u.Hostname(), cmp.Or(u.Port(), port))
}
