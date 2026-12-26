package webauthn

import "encoding/binary"

// The kinds of values of CBOR, RFC 8949, that an authenticator writes.
const (
	unsigned = 0
	negative = 1
	binaries = 2
	text     = 3
	mapping  = 5
)

// head starts a value: its kind, and its size or itself.
func head(kind byte, n int) []byte {
	kind <<= 5
	switch {
	case n < 24:
		return []byte{kind | byte(n)}
	case n < 1<<8:
		return []byte{kind | 24, byte(n)}
	case n < 1<<16:
		return binary.BigEndian.AppendUint16([]byte{kind | 25}, uint16(n))
	}
	return binary.BigEndian.AppendUint32([]byte{kind | 26}, uint32(n))
}

func number(n int) []byte {
	if n < 0 {
		return head(negative, -1-n)
	}
	return head(unsigned, n)
}

func blob(b []byte) []byte  { return append(head(binaries, len(b)), b...) }
func words(s string) []byte { return append(head(text, len(s)), s...) }
func pairs(kv ...[]byte) (b []byte) {
	b = head(mapping, len(kv)/2)
	for _, v := range kv {
		b = append(b, v...)
	}
	return b
}

// cose writes a public key of ES256 as RFC 9053 has it: the type EC2, the algorithm, the
// curve P-256 and the point.
func cose(x, y []byte) []byte {
	return pairs(number(1), number(2), number(3), number(ES256), number(-1), number(1), number(-2), blob(x), number(-3), blob(y))
}

// attestation says that nobody vouches for the authenticator.
func attestation(data []byte) []byte {
	return pairs(words("fmt"), words("none"), words("attStmt"), pairs(), words("authData"), blob(data))
}
