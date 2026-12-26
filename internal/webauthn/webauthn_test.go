package webauthn

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"strings"
	"testing"
)

func must[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

// Checks what a site checks: the signature over the data and the hash of the client data.
func TestSign(t *testing.T) {
	key := must[*Key](t)(NewKey())
	again := must[*Key](t)(ReadKey(key.Private))
	if again.Public != key.Public {
		t.Error("the private key has another public key")
	}
	r := Request{RPID: "shop.test", Challenge: "AQID", Origin: "https://www.shop.test"}
	a := must[*Assertion](t)(again.Sign(r, 7))
	client, data := must[[]byte](t)(Decode(a.ClientData)), must[[]byte](t)(Decode(a.AuthenticatorData))
	if want := `{"type":"webauthn.get","challenge":"AQID","origin":"https://www.shop.test","crossOrigin":false}`; string(client) != want {
		t.Errorf("client data %s", client)
	}
	site := sha256.Sum256([]byte("shop.test"))
	if want := append(site[:], 5, 0, 0, 0, 7); !bytes.Equal(data, want) {
		t.Errorf("authenticator data %x, want %x", data, want)
	}
	public := must[any](t)(x509.ParsePKIXPublicKey(must[[]byte](t)(Decode(key.Public)))).(*ecdsa.PublicKey)
	sum := sha256.Sum256(client)
	digest := sha256.Sum256(append(data, sum[:]...))
	if !ecdsa.VerifyASN1(public, digest[:], must[[]byte](t)(Decode(a.Signature))) {
		t.Error("the signature is wrong")
	}
}

func TestRegister(t *testing.T) {
	key := must[*Key](t)(NewKey())
	r := must[*Registration](t)(key.Register(Request{RPID: "a", Challenge: "AQ", Origin: "http://a", CrossOrigin: true}, "AQIDBA"))
	if client := must[[]byte](t)(Decode(r.ClientData)); string(client) != `{"type":"webauthn.create","challenge":"AQ","origin":"http://a","crossOrigin":true}` {
		t.Errorf("client data %s", client)
	}
	data := must[[]byte](t)(Decode(r.AuthenticatorData))
	if data[32] != 0x45 || !bytes.Equal(data[33:59], append(make([]byte, 20), 0, 4, 1, 2, 3, 4)) {
		t.Errorf("flags, count, model and id: %x", data[32:59])
	}
	point := must[[]byte](t)(must[any](t)(x509.ParsePKIXPublicKey(must[[]byte](t)(Decode(r.PublicKey)))).(*ecdsa.PublicKey).Bytes())
	// {1: 2, 3: -7, -1: 1, -2: x, -3: y}
	if got, want := hex.EncodeToString(data[59:]), "a5010203262001215820"+hex.EncodeToString(point[1:33])+"225820"+hex.EncodeToString(point[33:]); got != want {
		t.Errorf("key\n%s\n%s", got, want)
	}
	object := must[[]byte](t)(Decode(r.Attestation))
	start := "\xa3\x63fmt\x64none\x67attStmt\xa0\x68authData\x58" + string([]byte{byte(len(data))})
	if !bytes.Equal(object, append([]byte(start), data...)) {
		t.Errorf("attestation %x", object)
	}
}

func TestHead(t *testing.T) {
	for n, want := range map[int]string{0: "40", 23: "57", 24: "5818", 255: "58ff", 256: "590100", 65535: "59ffff", 65536: "5a00010000"} {
		if got := hex.EncodeToString(head(binaries, n)); got != want {
			t.Errorf("%d: %s, want %s", n, got, want)
		}
	}
	if n := binary.Size(number(-257)); n != 3 {
		t.Errorf("-257 has %d bytes", n)
	}
}

func TestReadKeyRefuses(t *testing.T) {
	_, ed, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	other := must[*ecdh.PrivateKey](t)(ecdh.X25519().GenerateKey(rand.Reader))
	for text, want := range map[string]string{
		"a+b=": "base64url",
		"AQID": "PKCS#8",
		Encode(must[[]byte](t)(x509.MarshalPKCS8PrivateKey(ed))):    "ES256",
		Encode(must[[]byte](t)(x509.MarshalPKCS8PrivateKey(other))): "ES256",
	} {
		if _, err := ReadKey(text); err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), text) {
			t.Errorf("%s: %v", want, err)
		}
	}
}
