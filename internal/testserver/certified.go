package testserver

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"sync"
	"time"
)

// clients are the certificates that a page can show: alice has one of an authority that the
// servers of Certified know, and bob has signed his own. They are the same for the process.
var clients = sync.OnceValues(func() (map[string]tls.Certificate, error) {
	authority, err := clientCert("clients of the test server", nil)
	if err != nil {
		return nil, err
	}
	alice, err := clientCert("alice", &authority)
	if err != nil {
		return nil, err
	}
	bob, err := clientCert("bob", nil)
	return map[string]tls.Certificate{"authority": authority, "alice": alice, "bob": bob}, err
})

func clientCert(name string, by *tls.Certificate) (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true, IsCA: by == nil,
	}
	parent, signer := template, any(key)
	if by != nil {
		parent, signer = by.Leaf, by.PrivateKey
	}
	der, err := x509.CreateCertificate(rand.Reader, template, parent, key.Public(), signer)
	if err != nil {
		return tls.Certificate{}, err
	}
	leaf, err := x509.ParseCertificate(der)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, err
}

// ClientCert returns the certificate and the key of alice or of bob, as PEM.
func ClientCert(name string) (cert, key []byte, err error) {
	all, err := clients()
	if err != nil {
		return nil, nil, err
	}
	c, ok := all[name]
	if !ok {
		return nil, nil, fmt.Errorf("no client %q", name)
	}
	der, err := x509.MarshalPKCS8PrivateKey(c.PrivateKey)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Certificate[0]}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

// Certified starts another server, which asks for a certificate, and returns its port. It
// answers {"who", "protocol", "host"}: with status 200 to alice, 403 to anybody else and 401 to
// nobody. The path /ws has WebSockets. words can have:
//
//	h2       HTTP/2, and HTTP/1.1 for a browser that has no HTTP/2
//	tls1.2   no newer one
//	strict   the handshake fails without a certificate of the authority
//	closed   the handshake always fails
func (s *Server) Certified(words ...string) (port string, err error) {
	all, err := clients()
	if err != nil {
		return "", err
	}
	port, listeners, err := listen()
	if err != nil {
		return "", err
	}
	own, err := selfSigned()
	if err != nil {
		closeAll(listeners)
		return "", err
	}
	known := x509.NewCertPool()
	known.AddCert(all["authority"].Leaf)
	settings := &tls.Config{Certificates: []tls.Certificate{own}, ClientCAs: known, ClientAuth: tls.RequestClientCert, NextProtos: []string{"http/1.1"}}
	for _, word := range words {
		switch word {
		case "h2":
			settings.NextProtos = []string{"h2", "http/1.1"}
		case "tls1.2":
			settings.MaxVersion = tls.VersionTLS12
		case "strict":
			settings.ClientAuth = tls.RequireAndVerifyClientCert
		case "closed":
			settings.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) { return nil, net.ErrClosed }
		default:
			closeAll(listeners)
			return "", fmt.Errorf("a server with certificates does not know %q", word)
		}
	}
	srv := &http.Server{
		ReadHeaderTimeout: 10 * time.Second, ErrorLog: discardLog,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.whoAreYou(w, r, known) }),
	}
	s.mu.Lock()
	s.servers = append(s.servers, srv)
	s.certified[port] = true
	s.mu.Unlock()
	for _, l := range listeners {
		go func() { _ = srv.Serve(tls.NewListener(l, settings)) }()
	}
	return port, nil
}

func (s *Server) whoAreYou(w http.ResponseWriter, r *http.Request, known *x509.CertPool) {
	if r.URL.Path == "/ws" {
		s.webSocket(w, r)
		return
	}
	who, status := "nobody", http.StatusUnauthorized
	if len(r.TLS.PeerCertificates) > 0 {
		shown := r.TLS.PeerCertificates[0]
		who, status = shown.Subject.CommonName, http.StatusForbidden
		if _, err := shown.Verify(x509.VerifyOptions{Roots: known, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err == nil {
			status = http.StatusOK
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"who": who, "protocol": r.TLS.NegotiatedProtocol, "host": r.TLS.ServerName})
}
