package egress

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
)

// Certificates are those that servers ask the client for, by host and port. A nil one is
// empty.
type Certificates struct{ of map[string][]tls.Certificate }

// Add takes a certificate with the ones that have signed it, and its key, both as PEM.
// password is that of an encrypted key.
func (c *Certificates) Add(origin string, cert, key []byte, password string) error {
	addr, err := serverOf(origin)
	if err != nil {
		return err
	}
	if len(cert) == 0 || len(key) == 0 {
		return errors.New("it needs a Cert and a Key")
	}
	if key, err = plainKey(key, password); err != nil {
		return err
	}
	pair, err := tls.X509KeyPair(cert, key)
	if err != nil {
		return err
	}
	if c.of == nil {
		c.of = map[string][]tls.Certificate{}
	}
	c.of[addr] = append(c.of[addr], pair)
	return nil
}

func serverOf(origin string) (addr string, err error) {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || strings.Trim(u.Path, "/") != "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("its Origin is like https://bank.test or https://localhost:8443")
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	return strings.ToLower(net.JoinHostPort(u.Hostname(), port)), nil
}

// For returns the function that picks a certificate when the server at addr asks for one. It
// is nil when there is none for it.
func (c *Certificates) For(addr string) func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
	if c == nil || len(c.of[strings.ToLower(addr)]) == 0 {
		return nil
	}
	list := c.of[strings.ToLower(addr)]
	return func(asked *tls.CertificateRequestInfo) (*tls.Certificate, error) {
		for i := range list {
			if asked.SupportsCertificate(&list[i]) == nil {
				return &list[i], nil
			}
		}
		return &list[0], nil // the server says better than we do why it does not like it
	}
}

// plainKey removes the encryption from a key, if there is one.
func plainKey(key []byte, password string) ([]byte, error) {
	for rest := key; ; {
		block, more := pem.Decode(rest)
		switch {
		case block == nil:
			return key, nil
		case block.Type == "ENCRYPTED PRIVATE KEY":
			plain, err := decryptPKCS8(block.Bytes, password)
			if err != nil {
				return nil, err
			}
			return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: plain}), nil
		case x509.IsEncryptedPEMBlock(block): //nolint:staticcheck // the user has such a key, and the weakness is that of the file
			plain, err := x509.DecryptPEMBlock(block, []byte(password)) //nolint:staticcheck // as above
			if err != nil {
				return nil, fmt.Errorf("the key: %w", errPassword)
			}
			return pem.EncodeToMemory(&pem.Block{Type: block.Type, Bytes: plain}), nil
		}
		rest = more
	}
}

var errPassword = errors.New("the Password does not fit, or is missing")
