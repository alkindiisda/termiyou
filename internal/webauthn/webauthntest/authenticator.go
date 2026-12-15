// Package webauthntest is a software WebAuthn authenticator for tests. It is
// only imported by test files.
package webauthntest

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"math/big"
)

// DefaultOrigin and DefaultRPID are what the authenticator uses unless a
// Tweak overrides them.
const (
	DefaultOrigin = "https://termiyou.example"
	DefaultRPID   = "termiyou.example"
)

// Authenticator holds one credential. EC is used unless RSA is set.
type Authenticator struct {
	EC     *ecdsa.PrivateKey
	RSA    *rsa.PrivateKey
	CredID []byte
}

// Tweak changes one aspect of a response so tests can build invalid ones.
// Type, Origin and RPID override the client data type, the origin and the RP
// ID used for the rpIdHash. NoUV, NoUP and NoAT clear a flag. Truncate cuts
// authData to that length when above zero, CredIDLen sets a declared
// credential id length when above zero and BadPoint moves the EC public key
// off the curve.
type Tweak struct {
	Type      string
	Origin    string
	RPID      string
	NoUV      bool
	NoUP      bool
	NoAT      bool
	Truncate  int
	CredIDLen int
	BadPoint  bool
}

func randBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

// New returns an ES256 authenticator.
func New() *Authenticator {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	return &Authenticator{EC: k, CredID: randBytes(32)}
}

// NewRSA returns an RS256 authenticator with a 2048 bit key.
func NewRSA() *Authenticator {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return &Authenticator{RSA: k, CredID: randBytes(32)}
}

// CBOR encoding helpers.

func head(major byte, n uint64) []byte {
	switch {
	case n < 24:
		return []byte{major<<5 | byte(n)}
	case n < 256:
		return []byte{major<<5 | 24, byte(n)}
	default:
		b := []byte{major<<5 | 25, 0, 0}
		binary.BigEndian.PutUint16(b[1:], uint16(n))
		return b
	}
}

// EncInt encodes a CBOR integer.
func EncInt(n int64) []byte {
	if n >= 0 {
		return head(0, uint64(n))
	}
	return head(1, uint64(-1-n))
}

// EncBytes encodes a CBOR byte string.
func EncBytes(b []byte) []byte { return append(head(2, uint64(len(b))), b...) }

// EncText encodes a CBOR text string.
func EncText(s string) []byte { return append(head(3, uint64(len(s))), s...) }

// EncMap encodes a CBOR map header followed by the given encoded key and
// value items.
func EncMap(items ...[]byte) []byte {
	out := head(5, uint64(len(items)/2))
	for _, it := range items {
		out = append(out, it...)
	}
	return out
}

// COSEKey returns the COSE_Key encoding of the public key.
func (a *Authenticator) COSEKey(t Tweak) []byte {
	if a.RSA != nil {
		e := big.NewInt(int64(a.RSA.E)).Bytes()
		return EncMap(
			EncInt(1), EncInt(3),
			EncInt(3), EncInt(-257),
			EncInt(-1), EncBytes(a.RSA.N.Bytes()),
			EncInt(-2), EncBytes(e),
		)
	}
	x := a.EC.X.FillBytes(make([]byte, 32))
	y := a.EC.Y.FillBytes(make([]byte, 32))
	if t.BadPoint {
		y[31] ^= 0x01
	}
	return EncMap(
		EncInt(1), EncInt(2),
		EncInt(3), EncInt(-7),
		EncInt(-1), EncInt(1),
		EncInt(-2), EncBytes(x),
		EncInt(-3), EncBytes(y),
	)
}

func (t Tweak) origin() string {
	if t.Origin != "" {
		return t.Origin
	}
	return DefaultOrigin
}

func (t Tweak) rpid() string {
	if t.RPID != "" {
		return t.RPID
	}
	return DefaultRPID
}

func (t Tweak) flags(at bool) byte {
	var f byte
	if !t.NoUP {
		f |= 0x01
	}
	if !t.NoUV {
		f |= 0x04
	}
	if at && !t.NoAT {
		f |= 0x40
	}
	return f
}

func clientData(typ, challenge, origin string) []byte {
	b, err := json.Marshal(map[string]any{"type": typ, "challenge": challenge, "origin": origin, "crossOrigin": false})
	if err != nil {
		panic(err)
	}
	return b
}

func (a *Authenticator) authData(t Tweak, attested bool) []byte {
	h := sha256.Sum256([]byte(t.rpid()))
	ad := append([]byte(nil), h[:]...)
	ad = append(ad, t.flags(attested), 0, 0, 0, 0)
	if attested {
		ad = append(ad, make([]byte, 16)...)
		n := len(a.CredID)
		if t.CredIDLen > 0 {
			n = t.CredIDLen
		}
		ad = append(ad, byte(n>>8), byte(n))
		ad = append(ad, a.CredID...)
		ad = append(ad, a.COSEKey(t)...)
	}
	if t.Truncate > 0 && t.Truncate < len(ad) {
		ad = ad[:t.Truncate]
	}
	return ad
}

// Register builds a registration response for the challenge.
func (a *Authenticator) Register(challenge string, t Tweak) (clientDataJSON, attestationObject []byte) {
	typ := t.Type
	if typ == "" {
		typ = "webauthn.create"
	}
	clientDataJSON = clientData(typ, challenge, t.origin())
	attestationObject = EncMap(
		EncText("fmt"), EncText("none"),
		EncText("attStmt"), EncMap(),
		EncText("authData"), EncBytes(a.authData(t, true)),
	)
	return clientDataJSON, attestationObject
}

// Assert builds a login assertion for the challenge.
func (a *Authenticator) Assert(challenge string, t Tweak) (clientDataJSON, authData, sig []byte) {
	typ := t.Type
	if typ == "" {
		typ = "webauthn.get"
	}
	clientDataJSON = clientData(typ, challenge, t.origin())
	authData = a.authData(t, false)
	return clientDataJSON, authData, a.Sign(clientDataJSON, authData)
}

// Sign signs authData || sha256(clientDataJSON).
func (a *Authenticator) Sign(clientDataJSON, authData []byte) []byte {
	ch := sha256.Sum256(clientDataJSON)
	msg := append(append([]byte(nil), authData...), ch[:]...)
	digest := sha256.Sum256(msg)
	if a.RSA != nil {
		s, err := rsa.SignPKCS1v15(rand.Reader, a.RSA, crypto.SHA256, digest[:])
		if err != nil {
			panic(err)
		}
		return s
	}
	s, err := ecdsa.SignASN1(rand.Reader, a.EC, digest[:])
	if err != nil {
		panic(err)
	}
	return s
}
