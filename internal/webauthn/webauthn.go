// Package webauthn makes and uses passkeys as an authenticator does, with the algorithm ES256.
// The structures are those of https://www.w3.org/TR/webauthn-3/. Adapted from Playwright's
// credentials.ts.
package webauthn

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
)

// ES256 is the number of the algorithm in the lists of sites.
const ES256 = -7

// What the authenticator says about the person, the flags UP, UV and AT.
const (
	present  = 0x01
	verified = 0x04
	newKey   = 0x40
)

// Encode writes base64url without padding.
func Encode(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// Decode reads base64url without padding.
func Decode(text string) ([]byte, error) { return base64.RawURLEncoding.Strict().DecodeString(text) }

// NewID returns a random name for a passkey or a user.
func NewID() string {
	id := make([]byte, 16)
	_, _ = rand.Read(id) // it never fails
	return Encode(id)
}

// Key is a pair of keys. Private is PKCS#8 and Public SPKI, both in base64url.
type Key struct {
	Private, Public string

	key *ecdsa.PrivateKey
}

// NewKey makes a pair.
func NewKey() (*Key, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	return pair(key, Encode(private))
}

// ReadKey reads the private key of a pair.
func ReadKey(private string) (*Key, error) {
	der, err := Decode(private)
	if err != nil {
		return nil, errors.New("it is not base64url") // the text is a secret
	}
	found, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, errors.New("it is not in the format PKCS#8")
	}
	key, ok := found.(*ecdsa.PrivateKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, errors.New("it is not for ES256, with the curve P-256")
	}
	return pair(key, private)
}

func pair(key *ecdsa.PrivateKey, private string) (*Key, error) {
	public, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, err
	}
	return &Key{Private: private, Public: Encode(public), key: key}, nil
}

// Request is what a page asks for.
type Request struct {
	RPID        string // the site of the passkey
	Challenge   string // base64url
	Origin      string // of the document
	CrossOrigin bool   // an iframe of another origin asks
}

// client returns what the site checks first: that its own page has asked, just now.
func (r *Request) client(what string) ([]byte, error) {
	return json.Marshal(struct {
		Type        string `json:"type"`
		Challenge   string `json:"challenge"`
		Origin      string `json:"origin"`
		CrossOrigin bool   `json:"crossOrigin"`
	}{what, r.Challenge, r.Origin, r.CrossOrigin})
}

func (r *Request) authenticatorData(flags byte, count uint32) []byte {
	site := sha256.Sum256([]byte(r.RPID))
	return binary.BigEndian.AppendUint32(append(site[:], flags), count)
}

// Registration is the answer to navigator.credentials.create, in base64url.
type Registration struct {
	ClientData        string `json:"clientDataJSON"`
	AuthenticatorData string `json:"authenticatorData"`
	Attestation       string `json:"attestationObject"`
	PublicKey         string `json:"publicKey"`
}

// Register introduces a new passkey to a site. id is base64url.
func (k *Key) Register(r Request, id string) (*Registration, error) {
	client, err := r.client("webauthn.create")
	if err != nil {
		return nil, err
	}
	name, err := Decode(id)
	if err != nil {
		return nil, err
	}
	point, err := k.key.PublicKey.Bytes() // 4, x and y
	if err != nil {
		return nil, err
	}
	data := append(r.authenticatorData(present|verified|newKey, 0), make([]byte, 16)...) // no model
	data = binary.BigEndian.AppendUint16(data, uint16(len(name)))
	data = append(data, name...)
	data = append(data, cose(point[1:33], point[33:])...)
	return &Registration{Encode(client), Encode(data), Encode(attestation(data)), k.Public}, nil
}

// Assertion is the answer to navigator.credentials.get, in base64url.
type Assertion struct {
	ClientData        string `json:"clientDataJSON"`
	AuthenticatorData string `json:"authenticatorData"`
	Signature         string `json:"signature"`
}

// Sign proves to a site that the passkey is here. count is how often it was used, this time
// included.
func (k *Key) Sign(r Request, count uint32) (*Assertion, error) {
	client, err := r.client("webauthn.get")
	if err != nil {
		return nil, err
	}
	data, sum := r.authenticatorData(present|verified, count), sha256.Sum256(client)
	digest := sha256.Sum256(append(bytes.Clone(data), sum[:]...))
	signature, err := ecdsa.SignASN1(rand.Reader, k.key, digest[:])
	if err != nil {
		return nil, fmt.Errorf("sign: %w", err)
	}
	return &Assertion{Encode(client), Encode(data), Encode(signature)}, nil
}
