// Package webauthn verifies WebAuthn registrations and assertions with the
// standard library only. It supports ES256 (P-256) and RS256 credentials.
//
// What is checked: the client data type, challenge and origin, the RP ID hash,
// the user presence and user verification flags, and the signature.
//
// What is not checked: attestation is not verified (fmt and attStmt are
// ignored, so the authenticator model is not attested), and the signature
// counter is not enforced. Many platform authenticators always send 0, and
// tracking it would need a keys.json write per login.
package webauthn

import (
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math/big"
	"net"
	"net/url"
)

// ErrInvalid is returned for every failed check. It carries no detail so
// callers cannot leak why a registration or assertion was refused.
var ErrInvalid = errors.New("webauthn: invalid")

// COSE algorithm identifiers.
const (
	AlgES256 = -7
	AlgRS256 = -257
)

const (
	maxClientData = 4 << 10
	maxAuthData   = 8 << 10
	maxSig        = 1 << 10
	maxCredID     = 1023

	flagUP = 0x01
	flagUV = 0x04
	flagAT = 0x40
)

// Credential is what the server keeps for a registered passkey.
type Credential struct {
	ID        []byte
	PublicKey []byte // COSE_Key bytes as sent by the authenticator
	Alg       int
	RPID      string
	Origin    string
}

type clientData struct {
	Type      string `json:"type"`
	Challenge string `json:"challenge"`
	Origin    string `json:"origin"`
}

func checkClientData(raw []byte, typ, challenge string) (*clientData, error) {
	if len(raw) == 0 || len(raw) > maxClientData {
		return nil, ErrInvalid
	}
	var cd clientData
	if err := json.Unmarshal(raw, &cd); err != nil {
		return nil, ErrInvalid
	}
	if cd.Type != typ || challenge == "" {
		return nil, ErrInvalid
	}
	if subtle.ConstantTimeCompare([]byte(cd.Challenge), []byte(challenge)) != 1 {
		return nil, ErrInvalid
	}
	return &cd, nil
}

// parseOrigin returns the canonical origin and the RP ID (its host name). The
// scheme must be https, or http for localhost. IP literals are refused
// because an RP ID must be a domain.
func parseOrigin(origin string) (string, string, error) {
	u, err := url.Parse(origin)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return "", "", ErrInvalid
	}
	if u.Path != "" && u.Path != "/" {
		return "", "", ErrInvalid
	}
	host := u.Hostname()
	if host == "" || net.ParseIP(host) != nil {
		return "", "", ErrInvalid
	}
	switch u.Scheme {
	case "https":
	case "http":
		if host != "localhost" {
			return "", "", ErrInvalid
		}
	default:
		return "", "", ErrInvalid
	}
	return u.Scheme + "://" + u.Host, host, nil
}

// checkAuthData validates the fixed part of authenticator data.
func checkAuthData(ad []byte, rpID string) error {
	if len(ad) < 37 || len(ad) > maxAuthData {
		return ErrInvalid
	}
	h := sha256.Sum256([]byte(rpID))
	if subtle.ConstantTimeCompare(ad[:32], h[:]) != 1 {
		return ErrInvalid
	}
	if ad[32]&flagUP == 0 || ad[32]&flagUV == 0 {
		return ErrInvalid
	}
	return nil
}

// ParseRegistration verifies a registration response and returns the
// credential to store. wantCredID is the credential id the client reported.
func ParseRegistration(clientDataJSON, attestationObject []byte, expectChallenge string, wantCredID []byte) (*Credential, error) {
	if len(attestationObject) == 0 || len(attestationObject) > maxAuthData {
		return nil, ErrInvalid
	}
	cd, err := checkClientData(clientDataJSON, "webauthn.create", expectChallenge)
	if err != nil {
		return nil, err
	}
	origin, rpID, err := parseOrigin(cd.Origin)
	if err != nil {
		return nil, err
	}
	obj, n, err := decodeCBOR(attestationObject)
	if err != nil || n != len(attestationObject) {
		return nil, ErrInvalid
	}
	m, ok := obj.(map[any]any)
	if !ok {
		return nil, ErrInvalid
	}
	ad, ok := m["authData"].([]byte)
	if !ok {
		return nil, ErrInvalid
	}
	if err := checkAuthData(ad, rpID); err != nil {
		return nil, err
	}
	if ad[32]&flagAT == 0 || len(ad) < 55 {
		return nil, ErrInvalid
	}
	idLen := int(binary.BigEndian.Uint16(ad[53:55]))
	if idLen == 0 || idLen > maxCredID || len(ad) < 55+idLen {
		return nil, ErrInvalid
	}
	id := ad[55 : 55+idLen]
	if subtle.ConstantTimeCompare(id, wantCredID) != 1 {
		return nil, ErrInvalid
	}
	rest := ad[55+idLen:]
	_, used, err := decodeCBOR(rest)
	if err != nil {
		return nil, ErrInvalid
	}
	key := append([]byte(nil), rest[:used]...)
	alg, _, err := parseCOSEKey(key)
	if err != nil {
		return nil, err
	}
	return &Credential{
		ID:        append([]byte(nil), id...),
		PublicKey: key,
		Alg:       alg,
		RPID:      rpID,
		Origin:    origin,
	}, nil
}

func coseBytes(m map[any]any, k int64) ([]byte, bool) {
	b, ok := m[k].([]byte)
	return b, ok
}

func coseInt(m map[any]any, k int64) (int64, bool) {
	v, ok := m[k].(int64)
	return v, ok
}

// parseCOSEKey validates a COSE_Key and returns its algorithm and the Go
// public key (*ecdsa.PublicKey or *rsa.PublicKey).
func parseCOSEKey(raw []byte) (int, crypto.PublicKey, error) {
	obj, n, err := decodeCBOR(raw)
	if err != nil || n != len(raw) {
		return 0, nil, ErrInvalid
	}
	m, ok := obj.(map[any]any)
	if !ok {
		return 0, nil, ErrInvalid
	}
	kty, ok1 := coseInt(m, 1)
	alg, ok2 := coseInt(m, 3)
	if !ok1 || !ok2 {
		return 0, nil, ErrInvalid
	}
	switch {
	case kty == 2 && alg == AlgES256:
		crv, ok := coseInt(m, -1)
		x, okx := coseBytes(m, -2)
		y, oky := coseBytes(m, -3)
		if !ok || crv != 1 || !okx || !oky || len(x) != 32 || len(y) != 32 {
			return 0, nil, ErrInvalid
		}
		point := make([]byte, 0, 65)
		point = append(point, 4)
		point = append(point, x...)
		point = append(point, y...)
		if _, err := ecdh.P256().NewPublicKey(point); err != nil {
			return 0, nil, ErrInvalid
		}
		pub := &ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(x), Y: new(big.Int).SetBytes(y)}
		return AlgES256, pub, nil
	case kty == 3 && alg == AlgRS256:
		nb, okn := coseBytes(m, -1)
		eb, oke := coseBytes(m, -2)
		if !okn || !oke || len(nb) > 1024 || len(eb) == 0 || len(eb) > 4 {
			return 0, nil, ErrInvalid
		}
		nn := new(big.Int).SetBytes(nb)
		e := new(big.Int).SetBytes(eb)
		if nn.BitLen() < 2048 || !e.IsInt64() || e.Int64() < 3 || e.Int64() > 1<<31-1 || e.Bit(0) == 0 {
			return 0, nil, ErrInvalid
		}
		return AlgRS256, &rsa.PublicKey{N: nn, E: int(e.Int64())}, nil
	}
	return 0, nil, ErrInvalid
}

// VerifyAssertion verifies a login assertion against a stored credential.
func VerifyAssertion(cred *Credential, clientDataJSON, authData, sig []byte, expectChallenge string) error {
	if cred == nil || len(sig) == 0 || len(sig) > maxSig {
		return ErrInvalid
	}
	cd, err := checkClientData(clientDataJSON, "webauthn.get", expectChallenge)
	if err != nil {
		return err
	}
	if cd.Origin != cred.Origin {
		return ErrInvalid
	}
	if err := checkAuthData(authData, cred.RPID); err != nil {
		return err
	}
	alg, pub, err := parseCOSEKey(cred.PublicKey)
	if err != nil || alg != cred.Alg {
		return ErrInvalid
	}
	ch := sha256.Sum256(clientDataJSON)
	msg := make([]byte, 0, len(authData)+len(ch))
	msg = append(msg, authData...)
	msg = append(msg, ch[:]...)
	digest := sha256.Sum256(msg)
	switch k := pub.(type) {
	case *ecdsa.PublicKey:
		if !ecdsa.VerifyASN1(k, digest[:], sig) {
			return ErrInvalid
		}
	case *rsa.PublicKey:
		if rsa.VerifyPKCS1v15(k, crypto.SHA256, digest[:], sig) != nil {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}
	return nil
}
