package store

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Each account has a random master secret. It is the passphrase of the vault
// and of the recordings. keys.json stores the master sealed twice (AES-256-GCM
// under scrypt of the login key, and under scrypt of the recovery code), so a
// key change or recovery only rewrites keys.json.

const (
	keysVersion = 1
	aadKey      = "termiyou-keywrap-v1/key"
	aadRecovery = "termiyou-keywrap-v1/recovery"
	aadPasskey  = "termiyou-keywrap-v1/passkey"

	// MaxPasskeys is the number of passkeys one account can have.
	MaxPasskeys = 10
)

// ErrBadKey is returned when a key or recovery code does not open keys.json.
var ErrBadKey = errors.New("wrong key")

// ErrBadRecoveryCode is returned for a malformed recovery code.
var ErrBadRecoveryCode = errors.New("invalid recovery code")

type sealed struct {
	Salt  []byte `json:"salt"`
	Nonce []byte `json:"nonce"`
	CT    []byte `json:"ct"`
}

// KeysFile is the content of users/<id>/keys.json.
type KeysFile struct {
	Version           int           `json:"version"`
	WrappedByKey      sealed        `json:"wrappedByKey"`
	WrappedByRecovery sealed        `json:"wrappedByRecovery"`
	Passkeys          []PasskeyWrap `json:"passkeys,omitempty"`

	// version and tracked are set by LoadKeys for conditional writes.
	version string
	tracked bool
}

// PasskeyWrap is the master sealed under the WebAuthn PRF output of one
// credential, plus the public key the server verifies assertions with. ID is
// the base64url credential id. Entries without a PublicKey come from an
// earlier development build and are ignored.
type PasskeyWrap struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
	Wrapped   sealed    `json:"wrapped"`
	PublicKey []byte    `json:"publicKey"`
	Alg       int       `json:"alg"`
	RPID      string    `json:"rpId"`
	Origin    string    `json:"origin"`
}

// PasskeyKey is the verified WebAuthn credential data stored with a passkey.
type PasskeyKey struct {
	PublicKey []byte
	Alg       int
	RPID      string
	Origin    string
}

// ErrTooManyPasskeys is returned by AddPasskey at the limit.
var ErrTooManyPasskeys = errors.New("too many passkeys")

// ErrBadPasskey is returned for a malformed credential id or secret.
var ErrBadPasskey = errors.New("invalid passkey data")

func validPasskey(id, secret string) bool {
	if id == "" || len(id) > 1024 || len(secret) != 64 {
		return false
	}
	_, err := hex.DecodeString(secret)
	return err == nil
}

// AddPasskey wraps the master under the PRF secret (64 hex chars) of a
// credential. A passkey with the same id is replaced.
func (k *KeysFile) AddPasskey(master, id, name, secret string, pk PasskeyKey) error {
	if !validPasskey(id, secret) || len(pk.PublicKey) == 0 {
		return ErrBadPasskey
	}
	if len(name) > 80 {
		name = name[:80]
	}
	w, err := seal(secret, aadPasskey, []byte(master))
	if err != nil {
		return err
	}
	p := PasskeyWrap{ID: id, Name: name, CreatedAt: time.Now().UTC(), Wrapped: w,
		PublicKey: pk.PublicKey, Alg: pk.Alg, RPID: pk.RPID, Origin: pk.Origin}
	for i := range k.Passkeys {
		if k.Passkeys[i].ID == id {
			k.Passkeys[i] = p
			return nil
		}
	}
	if len(k.Passkeys) >= MaxPasskeys {
		return ErrTooManyPasskeys
	}
	k.Passkeys = append(k.Passkeys, p)
	return nil
}

// Passkey returns the usable passkey with the credential id. Entries without
// a public key are treated as absent.
func (k *KeysFile) Passkey(id string) (PasskeyWrap, bool) {
	for _, p := range k.Passkeys {
		if p.ID == id && len(p.PublicKey) > 0 {
			return p, true
		}
	}
	return PasskeyWrap{}, false
}

// HasPasskey reports whether the credential id is enrolled.
func (k *KeysFile) HasPasskey(id string) bool {
	_, ok := k.Passkey(id)
	return ok
}

// UnlockWithPasskey returns the master secret, or ErrBadKey.
func (k *KeysFile) UnlockWithPasskey(id, secret string) (string, error) {
	if !validPasskey(id, secret) {
		return "", ErrBadKey
	}
	for _, p := range k.Passkeys {
		if p.ID == id && len(p.PublicKey) > 0 {
			m, err := p.Wrapped.open(secret, aadPasskey)
			if err != nil {
				return "", err
			}
			return string(m), nil
		}
	}
	return "", ErrBadKey
}

// RemovePasskey deletes a passkey and reports whether it existed.
func (k *KeysFile) RemovePasskey(id string) bool {
	for i := range k.Passkeys {
		if k.Passkeys[i].ID == id {
			k.Passkeys = append(k.Passkeys[:i], k.Passkeys[i+1:]...)
			return true
		}
	}
	return false
}

// NewMaster returns a random 32 byte secret as hex.
func NewMaster() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

var recoveryEnc = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewRecoveryCode returns 20 random bytes as base32 in dash separated groups
// of four, e.g. ABCD-EFGH-... (8 groups).
func NewRecoveryCode() (string, error) {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	s := recoveryEnc.EncodeToString(b)
	parts := make([]string, 0, len(s)/4)
	for i := 0; i < len(s); i += 4 {
		parts = append(parts, s[i:i+4])
	}
	return strings.Join(parts, "-"), nil
}

// ParseRecoveryCode normalises user input (case, spaces and dashes are
// ignored) to the canonical dashed form, or fails for malformed input.
func ParseRecoveryCode(in string) (string, error) {
	var sb strings.Builder
	for _, r := range strings.ToUpper(in) {
		switch r {
		case ' ', '-', '\t', '\r', '\n':
		default:
			sb.WriteRune(r)
		}
	}
	s := sb.String()
	if len(s) != 32 {
		return "", ErrBadRecoveryCode
	}
	raw, err := recoveryEnc.DecodeString(s)
	if err != nil || len(raw) != 20 {
		return "", ErrBadRecoveryCode
	}
	parts := make([]string, 0, len(s)/4)
	for i := 0; i < len(s); i += 4 {
		parts = append(parts, s[i:i+4])
	}
	return strings.Join(parts, "-"), nil
}

func seal(secret, aad string, master []byte) (sealed, error) {
	var s sealed
	s.Salt = make([]byte, 16)
	if _, err := rand.Read(s.Salt); err != nil {
		return s, err
	}
	key, err := deriveKey(secret, s.Salt)
	if err != nil {
		return s, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return s, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return s, err
	}
	s.Nonce = make([]byte, gcm.NonceSize())
	if _, err := rand.Read(s.Nonce); err != nil {
		return s, err
	}
	s.CT = gcm.Seal(nil, s.Nonce, master, []byte(aad))
	return s, nil
}

func (s sealed) open(secret, aad string) ([]byte, error) {
	if len(s.Salt) == 0 || len(s.Nonce) == 0 || len(s.CT) == 0 {
		return nil, ErrBadKey
	}
	key, err := deriveKey(secret, s.Salt)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(s.Nonce) != gcm.NonceSize() {
		return nil, ErrBadKey
	}
	plain, err := gcm.Open(nil, s.Nonce, s.CT, []byte(aad))
	if err != nil {
		return nil, ErrBadKey
	}
	return plain, nil
}

// CreateKeys makes a new random master secret wrapped by key and by a fresh
// recovery code. The master and the code are returned once; only the wrapped
// forms are in the KeysFile.
func CreateKeys(key string) (*KeysFile, string, string, error) {
	master, err := NewMaster()
	if err != nil {
		return nil, "", "", err
	}
	k, code, err := CreateKeysWithMaster(key, master)
	if err != nil {
		return nil, "", "", err
	}
	return k, master, code, nil
}

// CreateKeysWithMaster wraps an existing master (used when migrating a legacy
// vault whose passphrase is the typed key).
func CreateKeysWithMaster(key, master string) (*KeysFile, string, error) {
	if key == "" || master == "" {
		return nil, "", ErrNoKey
	}
	code, err := NewRecoveryCode()
	if err != nil {
		return nil, "", err
	}
	k := &KeysFile{Version: keysVersion}
	if k.WrappedByKey, err = seal(key, aadKey, []byte(master)); err != nil {
		return nil, "", err
	}
	if k.WrappedByRecovery, err = seal(code, aadRecovery, []byte(master)); err != nil {
		return nil, "", err
	}
	return k, code, nil
}

// UnlockWithKey returns the master secret, or ErrBadKey.
func (k *KeysFile) UnlockWithKey(key string) (string, error) {
	if key == "" {
		return "", ErrBadKey
	}
	m, err := k.WrappedByKey.open(key, aadKey)
	if err != nil {
		return "", err
	}
	return string(m), nil
}

// UnlockWithRecovery returns the master secret for a recovery code as typed by
// the user, or ErrBadRecoveryCode / ErrBadKey.
func (k *KeysFile) UnlockWithRecovery(code string) (string, error) {
	c, err := ParseRecoveryCode(code)
	if err != nil {
		return "", err
	}
	m, err := k.WrappedByRecovery.open(c, aadRecovery)
	if err != nil {
		return "", err
	}
	return string(m), nil
}

// RewrapKey replaces the key wrapper. The old key stops working.
func (k *KeysFile) RewrapKey(master, newKey string) error {
	if newKey == "" {
		return ErrNoKey
	}
	s, err := seal(newKey, aadKey, []byte(master))
	if err != nil {
		return err
	}
	k.WrappedByKey = s
	return nil
}

// RewrapRecovery replaces the recovery wrapper and returns the new code. The
// old code stops working.
func (k *KeysFile) RewrapRecovery(master string) (string, error) {
	code, err := NewRecoveryCode()
	if err != nil {
		return "", err
	}
	s, err := seal(code, aadRecovery, []byte(master))
	if err != nil {
		return "", err
	}
	k.WrappedByRecovery = s
	return code, nil
}

// LoadKeys reads and parses keys.json from the backend (ErrNotFound if absent).
// With a versioned backend the file remembers the version it was read at, so
// SaveKeys refuses to overwrite a newer keys.json written by another instance.
func LoadKeys(ctx context.Context, b Backend) (*KeysFile, error) {
	var data []byte
	var err error
	ver := ""
	vb, versioned := b.(VersionedBackend)
	if versioned {
		data, ver, _, err = vb.LoadVersion(ctx, "")
	} else {
		data, err = b.Load(ctx)
	}
	if err != nil {
		return nil, err
	}
	var k KeysFile
	if err := json.Unmarshal(data, &k); err != nil {
		return nil, fmt.Errorf("parse keys from %s: %w", b.Describe(), err)
	}
	if k.Version != keysVersion {
		return nil, fmt.Errorf("keys in %s: unsupported version %d", b.Describe(), k.Version)
	}
	k.version, k.tracked = ver, versioned
	return &k, nil
}

// ErrKeysChanged is returned by SaveKeys when keys.json was changed by another
// instance after it was loaded.
var ErrKeysChanged = fmt.Errorf("the keys were changed by another instance, try again: %w", ErrConflict)

// SaveKeys writes keys.json to the backend. A KeysFile that came from LoadKeys
// is written conditionally; a new one is written unconditionally.
func SaveKeys(ctx context.Context, b Backend, k *KeysFile) error {
	data, err := json.MarshalIndent(k, "", "  ")
	if err != nil {
		return err
	}
	if vb, ok := b.(VersionedBackend); ok && k.tracked {
		ver, err := vb.SaveVersion(ctx, data, k.version)
		if errors.Is(err, ErrConflict) {
			return ErrKeysChanged
		}
		if err != nil {
			return err
		}
		k.version = ver
		return nil
	}
	return b.Save(ctx, data)
}
