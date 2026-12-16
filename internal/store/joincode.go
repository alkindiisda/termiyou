package store

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
)

// A join code carries the bucket settings (including the access keys) from
// one device to another, as text that fits in a QR code or a link:
//
//	termiyou-join:1:<base64url(salt | nonce | ciphertext)>
//
// The ciphertext is AES-256-GCM under an scrypt key derived from the account
// key, so the code is useless without that key.
const (
	joinPrefix    = "termiyou-join:1:"
	joinAAD       = "termiyou-join-v1"
	joinSaltLen   = 16
	joinNonceLen  = 12
	maxJoinCode   = 8 << 10
	maxJoinPlain  = 4 << 10
	joinPayloadV1 = 1
)

var (
	// ErrBadJoinCode is returned for text that is not a join code.
	ErrBadJoinCode = errors.New("this is not a valid join code")
	// ErrBadJoinKey is returned when the key does not open the join code.
	ErrBadJoinKey = errors.New("the key does not open this join code")
)

// JoinPayload is what a join code holds.
type JoinPayload struct {
	Version int `json:"v"`
	// Email is the account on the shared storage the other device should open.
	Email string     `json:"email"`
	S3    S3Settings `json:"s3"`
	// Invite marks a code for a friend: S3 points to the friend's own folder
	// with a key limited to it, and the friend creates their account there.
	// Email is then the friend's address (suggested at sign-up).
	Invite bool `json:"invite,omitempty"`
}

// EncryptJoin builds a join code for p, protected by key.
func EncryptJoin(p JoinPayload, key string) (string, error) {
	if key == "" {
		return "", ErrNoKey
	}
	p.Version = joinPayloadV1
	plain, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	salt := make([]byte, joinSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	k, err := deriveKey(key, salt)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(k)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	buf := append(append([]byte{}, salt...), nonce...)
	buf = gcm.Seal(buf, nonce, plain, []byte(joinAAD))
	return joinPrefix + base64.RawURLEncoding.EncodeToString(buf), nil
}

// DecryptJoin opens a join code and validates what it holds. Surrounding
// white space is ignored.
func DecryptJoin(code, key string) (JoinPayload, error) {
	var p JoinPayload
	code = strings.TrimSpace(code)
	if len(code) > maxJoinCode || !strings.HasPrefix(code, joinPrefix) {
		return p, ErrBadJoinCode
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(code, joinPrefix))
	if err != nil || len(raw) < joinSaltLen+joinNonceLen+16 {
		return p, ErrBadJoinCode
	}
	if key == "" {
		return p, ErrBadJoinKey
	}
	salt, rest := raw[:joinSaltLen], raw[joinSaltLen:]
	nonce, ct := rest[:joinNonceLen], rest[joinNonceLen:]
	k, err := deriveKey(key, salt)
	if err != nil {
		return p, err
	}
	block, err := aes.NewCipher(k)
	if err != nil {
		return p, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return p, err
	}
	plain, err := gcm.Open(nil, nonce, ct, []byte(joinAAD))
	if err != nil {
		return p, ErrBadJoinKey
	}
	if len(plain) > maxJoinPlain || json.Unmarshal(plain, &p) != nil || p.Version != joinPayloadV1 {
		return JoinPayload{}, ErrBadJoinCode
	}
	if err := p.S3.Normalize(); err != nil {
		return JoinPayload{}, ErrBadJoinCode
	}
	p.Email = NormalizeEmail(p.Email)
	if ValidateEmail(p.Email) != nil {
		return JoinPayload{}, ErrBadJoinCode
	}
	// A key limited to one account's folder belongs to that account only.
	if (p.S3.Account != "" && p.S3.Account != p.Email) || (p.Invite && p.S3.Account == "") {
		return JoinPayload{}, ErrBadJoinCode
	}
	return p, nil
}
