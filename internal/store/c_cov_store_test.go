package store

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

var errCCov = errors.New("ccov: injected failure")

// ccovMem is an in-memory versioned backend with failure injection.
type ccovMem struct {
	mu      sync.Mutex
	data    []byte
	n       int
	loadErr error
	saveErr error
	onLoad  func() // called at the start of LoadVersion, without the lock
}

func (m *ccovMem) Describe() string { return "ccov-mem" }

func (m *ccovMem) put(data []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data = append([]byte(nil), data...)
	m.n++
}

func (m *ccovMem) raw() []byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]byte(nil), m.data...)
}

func (m *ccovMem) Load(context.Context) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.loadErr != nil {
		return nil, m.loadErr
	}
	if m.data == nil {
		return nil, ErrNotFound
	}
	return append([]byte(nil), m.data...), nil
}

func (m *ccovMem) Save(_ context.Context, d []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.saveErr != nil {
		return m.saveErr
	}
	m.data = append([]byte(nil), d...)
	m.n++
	return nil
}

func (m *ccovMem) Delete(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data = nil
	return nil
}

func (m *ccovMem) LoadVersion(_ context.Context, have string) ([]byte, string, bool, error) {
	if m.onLoad != nil {
		m.onLoad()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.loadErr != nil {
		return nil, "", false, m.loadErr
	}
	if m.data == nil {
		return nil, "", false, ErrNotFound
	}
	ver := strconv.Itoa(m.n)
	if have == ver {
		return nil, ver, false, nil
	}
	return append([]byte(nil), m.data...), ver, true, nil
}

func (m *ccovMem) SaveVersion(_ context.Context, d []byte, expect string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.saveErr != nil {
		return "", m.saveErr
	}
	cur := ""
	if m.data != nil {
		cur = strconv.Itoa(m.n)
	}
	if cur != expect && !(expect == "*" && cur != "") {
		return "", ErrConflict
	}
	m.data = append([]byte(nil), d...)
	m.n++
	return strconv.Itoa(m.n), nil
}

// ccovPlain hides the versioned methods of the wrapped backend.
type ccovPlain struct{ Backend }

// ccovProv is a Provider made of arbitrary backends.
type ccovProv struct {
	mu        sync.Mutex
	idx, leg  Backend
	vaults    map[string]Backend
	keys      map[string]Backend
	retireErr error
	removeErr error
}

func newCCovProv() *ccovProv {
	return &ccovProv{idx: &ccovMem{}, leg: &ccovMem{}, vaults: map[string]Backend{}, keys: map[string]Backend{}}
}

func (p *ccovProv) pick(m map[string]Backend, k string) Backend {
	p.mu.Lock()
	defer p.mu.Unlock()
	if m[k] == nil {
		m[k] = &ccovMem{}
	}
	return m[k]
}

func (p *ccovProv) Index() Backend                           { return p.idx }
func (p *ccovProv) Vault(e string) Backend                   { return p.pick(p.vaults, e) }
func (p *ccovProv) Keys(e string) Backend                    { return p.pick(p.keys, e) }
func (p *ccovProv) Legacy() Backend                          { return p.leg }
func (p *ccovProv) Describe() string                         { return "ccov-provider" }
func (p *ccovProv) RetireLegacy(context.Context) error       { return p.retireErr }
func (p *ccovProv) RemoveUser(context.Context, string) error { return p.removeErr }

func ccovEnc(t *testing.T, pass string, plain []byte) []byte {
	t.Helper()
	b, err := (&cipherState{passphrase: pass}).encrypt(plain)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func ccovVaultBytes(t *testing.T, pass string, mod func(*Vault)) []byte {
	t.Helper()
	v := NewVault()
	if mod != nil {
		mod(v)
	}
	s := &Store{vault: v, cipher: &cipherState{passphrase: pass}}
	b, err := s.Export()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCCovInspect(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	m := &ccovMem{}
	if st, err := Inspect(ctx, m); err != nil || st != "new" {
		t.Fatalf("new: %q %v", st, err)
	}
	m.put([]byte(`{"hosts":[]}`))
	if st, _ := Inspect(ctx, m); st != "plaintext" {
		t.Fatalf("plaintext: %q", st)
	}
	m.put(ccovVaultBytes(t, "pw", nil))
	if st, _ := Inspect(ctx, m); st != "encrypted" {
		t.Fatalf("encrypted: %q", st)
	}
	m.loadErr = errCCov
	if _, err := Inspect(ctx, m); !errors.Is(err, errCCov) {
		t.Fatalf("error: %v", err)
	}
}

func TestCCovOpenErrors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	if _, err := Open(ctx, &ccovMem{}, ""); !errors.Is(err, ErrNoKey) {
		t.Errorf("no key: %v", err)
	}
	// Load error with a plain and with a versioned backend.
	if _, err := Open(ctx, ccovPlain{&ccovMem{loadErr: errCCov}}, "pw"); !errors.Is(err, errCCov) {
		t.Errorf("plain load error: %v", err)
	}
	if _, err := Open(ctx, &ccovMem{loadErr: errCCov}, "pw"); !errors.Is(err, errCCov) {
		t.Errorf("versioned load error: %v", err)
	}
	m := &ccovMem{}
	m.put(ccovVaultBytes(t, "right", nil))
	if _, err := Open(ctx, m, "wrong"); err == nil || !strings.Contains(err.Error(), "wrong encryption key") {
		t.Errorf("wrong key: %v", err)
	}
	// Decrypts, but the content is not a vault.
	m.put(ccovEnc(t, "pw", []byte("not json")))
	if _, err := Open(ctx, m, "pw"); err == nil || !strings.Contains(err.Error(), "parse vault") {
		t.Errorf("garbage vault: %v", err)
	}
	// Plaintext that is not JSON.
	m.put([]byte(`{"hosts": 5`))
	if _, err := Open(ctx, m, "pw"); err == nil {
		t.Error("broken plaintext vault")
	}
	// A plaintext vault that cannot be re-saved encrypted.
	m.put([]byte(`{"version":1}`))
	m.saveErr = errCCov
	if _, err := Open(ctx, m, "pw"); err == nil || !strings.Contains(err.Error(), "encrypt existing vault") {
		t.Errorf("legacy save failure: %v", err)
	}
	m.saveErr = nil
	s, err := Open(ctx, m, "pw")
	if err != nil {
		t.Fatal(err)
	}
	if !isEncrypted(m.raw()) {
		t.Error("legacy vault was not encrypted in place")
	}
	if info := s.Info(); info["backend"] != "ccov-mem" || info["encrypted"] != true {
		t.Errorf("Info = %v", info)
	}
}

func ccovOpenMem(t *testing.T) (*Store, *ccovMem) {
	t.Helper()
	m := &ccovMem{}
	s, err := Open(context.Background(), m, "pw")
	if err != nil {
		t.Fatal(err)
	}
	return s, m
}

func TestCCovUpdateErrors(t *testing.T) {
	t.Parallel()
	s, m := ccovOpenMem(t)
	if err := s.Update(addHost("h1", "one")); err != nil {
		t.Fatal(err)
	}
	// fn error rolls the vault back.
	err := s.Update(func(v *Vault) error {
		v.Hosts = nil
		return errCCov
	})
	if !errors.Is(err, errCCov) || hostIDs(s) != "h1" {
		t.Fatalf("fn error: %v hosts=%q", err, hostIDs(s))
	}
	// Persistent conflict: every attempt runs fn and the error is ErrConflict.
	tries := 0
	m.saveErr = ErrConflict
	err = s.Update(func(v *Vault) error { tries++; return addHost("h2", "two")(v) })
	if !errors.Is(err, ErrConflict) || tries != maxTries || hostIDs(s) != "h1" {
		t.Fatalf("conflict: %v tries=%d hosts=%q", err, tries, hostIDs(s))
	}
	// Other save error: no retry.
	tries = 0
	m.saveErr = errCCov
	err = s.Update(func(v *Vault) error { tries++; return addHost("h2", "two")(v) })
	if !errors.Is(err, errCCov) || tries != 1 {
		t.Fatalf("save error: %v tries=%d", err, tries)
	}
	// Refresh error before the change.
	m.saveErr = nil
	m.loadErr = errCCov
	if err := s.Update(addHost("h3", "three")); !errors.Is(err, errCCov) {
		t.Fatalf("refresh error: %v", err)
	}
	m.loadErr = nil
	// History is capped.
	err = s.Update(func(v *Vault) error {
		for i := 0; i < MaxHistory+25; i++ {
			v.History = append(v.History, HistoryEntry{Meta: Meta{ID: strconv.Itoa(i)}})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	s.Read(func(v *Vault) {
		if len(v.History) != MaxHistory || v.History[0].ID != "25" {
			t.Errorf("history len %d first %q", len(v.History), v.History[0].ID)
		}
	})
}

func TestCCovUpdateWithoutVersions(t *testing.T) {
	t.Parallel()
	m := &ccovMem{}
	s, err := Open(context.Background(), ccovPlain{m}, "pw")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Update(addHost("h1", "one")); err != nil {
		t.Fatal(err)
	}
	if s.Version() != "" {
		t.Errorf("version = %q", s.Version())
	}
	m.saveErr = errCCov
	if err := s.Update(addHost("h2", "two")); !errors.Is(err, errCCov) || hostIDs(s) != "h1" {
		t.Fatalf("save error: %v hosts %q", err, hostIDs(s))
	}
	if changed, err := s.Refresh(context.Background()); changed || err != nil {
		t.Errorf("refresh without versions: %v %v", changed, err)
	}
	if changed, err := s.refreshLocked(context.Background()); changed || err != nil {
		t.Errorf("refreshLocked without versions: %v %v", changed, err)
	}
}

func TestCCovRefresh(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, m := ccovOpenMem(t) // nothing stored yet
	if changed, err := s.Refresh(ctx); changed || err != nil {
		t.Fatalf("missing object: %v %v", changed, err)
	}
	if err := s.Update(addHost("h1", "one")); err != nil {
		t.Fatal(err)
	}
	if changed, err := s.Refresh(ctx); changed || err != nil {
		t.Fatalf("unchanged: %v %v", changed, err)
	}
	if changed, err := s.RefreshIfOlder(ctx, time.Hour); changed || err != nil {
		t.Fatalf("fresh: %v %v", changed, err)
	}
	// Another instance writes a new vault.
	m.put(ccovVaultBytes(t, "pw", func(v *Vault) { v.Hosts = []Host{{Meta: Meta{ID: "x"}}} }))
	if changed, err := s.RefreshIfOlder(ctx, 0); !changed || err != nil || hostIDs(s) != "x" {
		t.Fatalf("changed: %v %v hosts %q", changed, err, hostIDs(s))
	}
	// Errors.
	m.loadErr = errCCov
	if _, err := s.Refresh(ctx); !errors.Is(err, errCCov) {
		t.Errorf("load error: %v", err)
	}
	m.loadErr = nil
	m.put(ccovVaultBytes(t, "other", nil))
	if _, err := s.Refresh(ctx); err == nil || !strings.Contains(err.Error(), "wrong encryption key") {
		t.Errorf("decode error: %v", err)
	}
	m.put(ccovEnc(t, "pw", []byte("{")))
	if _, err := s.Refresh(ctx); err == nil || !strings.Contains(err.Error(), "parse vault") {
		t.Errorf("parse error: %v", err)
	}
	// Update refreshes first and reports the same problems.
	if err := s.Update(addHost("h", "h")); err == nil {
		t.Error("update over a corrupt stored vault")
	}
	m.put(ccovVaultBytes(t, "other", nil))
	if err := s.Update(addHost("h", "h")); err == nil {
		t.Error("update over a vault of another key")
	}
	// A local change that lands while the network read is in flight wins.
	m.put(ccovVaultBytes(t, "pw", nil))
	m.onLoad = func() {
		m.onLoad = nil
		s.mu.Lock()
		s.version = "moved-on"
		s.mu.Unlock()
	}
	if changed, err := s.Refresh(ctx); changed || err != nil {
		t.Errorf("raced refresh: %v %v", changed, err)
	}
}

func TestCCovExportImport(t *testing.T) {
	t.Parallel()
	s, _ := ccovOpenMem(t)
	if err := s.Update(addHost("h1", "one")); err != nil {
		t.Fatal(err)
	}
	blob, err := s.Export()
	if err != nil || !isEncrypted(blob) {
		t.Fatalf("export: %v", err)
	}
	other, _ := ccovOpenMem(t)
	if err := other.Import(blob); err != nil || hostIDs(other) != "h1" {
		t.Fatalf("import: %v hosts %q", err, hostIDs(other))
	}
	if err := other.Import(ccovVaultBytes(t, "foreign", nil)); err == nil {
		t.Error("import of a foreign key")
	}
	if err := other.Import([]byte("[1,2")); err == nil {
		t.Error("import of garbage")
	}
	if err := other.Import([]byte(`{"hosts":[{"id":"p"}]}`)); err != nil || hostIDs(other) != "p" {
		t.Errorf("plaintext import: %v hosts %q", err, hostIDs(other))
	}
}

func TestCCovCipherErrors(t *testing.T) {
	c := &cipherState{passphrase: "pw"}
	if _, err := c.decrypt([]byte("nope")); err == nil {
		t.Error("garbage envelope")
	}
	if _, err := c.decrypt([]byte(`{"format":"` + encFormat + `"}`)); err == nil || !strings.Contains(err.Error(), "missing salt") {
		t.Errorf("missing salt: %v", err)
	}
	// Reusing the derived key for a second encrypt.
	a, err := c.encrypt([]byte("one"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := c.encrypt([]byte("one"))
	if err != nil || bytes.Equal(a, b) {
		t.Fatalf("second encrypt: %v same=%v", err, bytes.Equal(a, b))
	}
}

func TestCCovPasskeys(t *testing.T) {
	t.Parallel()
	master, err := NewMaster()
	if err != nil {
		t.Fatal(err)
	}
	k, _, err := CreateKeysWithMaster("login-key-123456", master)
	if err != nil {
		t.Fatal(err)
	}
	secret := strings.Repeat("ab", 32)
	pk := PasskeyKey{PublicKey: []byte{1, 2}, Alg: -7, RPID: "example.com", Origin: "https://example.com"}
	if err := k.AddPasskey(master, "", "n", secret, pk); !errors.Is(err, ErrBadPasskey) {
		t.Errorf("empty id: %v", err)
	}
	if err := k.AddPasskey(master, "id", "n", "short", pk); !errors.Is(err, ErrBadPasskey) {
		t.Errorf("short secret: %v", err)
	}
	if err := k.AddPasskey(master, "id", "n", strings.Repeat("zz", 32), pk); !errors.Is(err, ErrBadPasskey) {
		t.Errorf("non hex secret: %v", err)
	}
	if err := k.AddPasskey(master, "id", "n", secret, PasskeyKey{}); !errors.Is(err, ErrBadPasskey) {
		t.Errorf("no public key: %v", err)
	}
	if err := k.AddPasskey(master, strings.Repeat("i", 1025), "n", secret, pk); !errors.Is(err, ErrBadPasskey) {
		t.Errorf("long id: %v", err)
	}
	if err := k.AddPasskey(master, "p0", strings.Repeat("n", 100), secret, pk); err != nil {
		t.Fatal(err)
	}
	if got := k.Passkeys[0].Name; len(got) != 80 {
		t.Errorf("name length %d, want 80", len(got))
	}
	if err := k.AddPasskey(master, "p0", "renamed", secret, pk); err != nil || len(k.Passkeys) != 1 || k.Passkeys[0].Name != "renamed" {
		t.Errorf("replace: %v %v", err, k.Passkeys)
	}
	for i := 1; i < MaxPasskeys; i++ {
		if err := k.AddPasskey(master, fmt.Sprintf("p%d", i), "n", secret, pk); err != nil {
			t.Fatal(err)
		}
	}
	if err := k.AddPasskey(master, "extra", "n", secret, pk); !errors.Is(err, ErrTooManyPasskeys) {
		t.Errorf("limit: %v", err)
	}
	if !k.HasPasskey("p3") || k.HasPasskey("nope") {
		t.Error("HasPasskey")
	}
	if got, err := k.UnlockWithPasskey("p3", secret); err != nil || got != master {
		t.Errorf("unlock: %q %v", got, err)
	}
	if _, err := k.UnlockWithPasskey("p3", strings.Repeat("cd", 32)); !errors.Is(err, ErrBadKey) {
		t.Errorf("wrong secret: %v", err)
	}
	if _, err := k.UnlockWithPasskey("p3", "short"); !errors.Is(err, ErrBadKey) {
		t.Errorf("invalid secret: %v", err)
	}
	if _, err := k.UnlockWithPasskey("nope", secret); !errors.Is(err, ErrBadKey) {
		t.Errorf("unknown id: %v", err)
	}
	// An entry from an earlier build has no public key and is ignored.
	k.Passkeys = append(k.Passkeys, PasskeyWrap{ID: "old"})
	if k.HasPasskey("old") {
		t.Error("entry without a public key must be absent")
	}
	if _, err := k.UnlockWithPasskey("old", secret); !errors.Is(err, ErrBadKey) {
		t.Errorf("old entry: %v", err)
	}
	if !k.RemovePasskey("p3") || k.RemovePasskey("p3") {
		t.Error("RemovePasskey")
	}
}

func TestCCovKeyUnlockErrors(t *testing.T) {
	t.Parallel()
	k, master, code, err := CreateKeys("login-key-123456")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.UnlockWithKey(""); !errors.Is(err, ErrBadKey) {
		t.Errorf("empty key: %v", err)
	}
	if _, err := k.UnlockWithKey("not the key"); !errors.Is(err, ErrBadKey) {
		t.Errorf("wrong key: %v", err)
	}
	if got, err := k.UnlockWithRecovery(strings.ToLower(code)); err != nil || got != master {
		t.Errorf("recovery: %q %v", got, err)
	}
	if _, err := k.UnlockWithRecovery("short"); !errors.Is(err, ErrBadRecoveryCode) {
		t.Errorf("short code: %v", err)
	}
	other, _ := NewRecoveryCode()
	if _, err := k.UnlockWithRecovery(other); !errors.Is(err, ErrBadKey) {
		t.Errorf("wrong code: %v", err)
	}
	if _, err := ParseRecoveryCode(strings.Repeat("1", 32)); !errors.Is(err, ErrBadRecoveryCode) {
		t.Errorf("non base32: %v", err)
	}
	if _, _, err := CreateKeysWithMaster("", "m"); !errors.Is(err, ErrNoKey) {
		t.Errorf("empty key: %v", err)
	}
	if _, _, err := CreateKeysWithMaster("k", ""); !errors.Is(err, ErrNoKey) {
		t.Errorf("empty master: %v", err)
	}
	if err := k.RewrapKey(master, ""); !errors.Is(err, ErrNoKey) {
		t.Errorf("rewrap empty: %v", err)
	}
	// Damaged sealed blobs.
	for name, s := range map[string]sealed{
		"empty":     {},
		"no nonce":  {Salt: []byte{1}, CT: []byte{1}},
		"no ct":     {Salt: []byte{1}, Nonce: []byte{1}},
		"bad nonce": {Salt: []byte{1}, Nonce: []byte{1, 2, 3}, CT: []byte{1}},
	} {
		if _, err := s.open("secret", aadKey); !errors.Is(err, ErrBadKey) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestCCovLoadSaveKeys(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	k, _, _, err := CreateKeys("login-key-123456")
	if err != nil {
		t.Fatal(err)
	}
	m := &ccovMem{}
	if _, err := LoadKeys(ctx, m); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing: %v", err)
	}
	m.put([]byte("{"))
	if _, err := LoadKeys(ctx, m); err == nil || !strings.Contains(err.Error(), "parse keys") {
		t.Errorf("garbage: %v", err)
	}
	m.put([]byte(`{"version":99}`))
	if _, err := LoadKeys(ctx, m); err == nil || !strings.Contains(err.Error(), "unsupported version 99") {
		t.Errorf("version: %v", err)
	}
	// A new KeysFile is written unconditionally even to a versioned backend.
	if err := SaveKeys(ctx, m, k); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadKeys(ctx, m)
	if err != nil || !loaded.tracked {
		t.Fatalf("load: %v tracked=%v", err, loaded != nil && loaded.tracked)
	}
	m.saveErr = errCCov
	if err := SaveKeys(ctx, m, loaded); !errors.Is(err, errCCov) {
		t.Errorf("tracked save error: %v", err)
	}
	m.saveErr = nil
	// Plain backends: Load/Save, errors pass through.
	pb := ccovPlain{&ccovMem{}}
	if err := SaveKeys(ctx, pb, k); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadKeys(ctx, pb); err != nil || got.tracked {
		t.Fatalf("plain load: %v", err)
	}
	if err := SaveKeys(ctx, ccovPlain{&ccovMem{saveErr: errCCov}}, k); !errors.Is(err, errCCov) {
		t.Errorf("plain save error: %v", err)
	}
}

func ccovJoinRaw(t *testing.T, plain []byte, key string) string {
	t.Helper()
	salt := bytes.Repeat([]byte{1}, joinSaltLen)
	nonce := bytes.Repeat([]byte{2}, joinNonceLen)
	k, err := deriveKey(key, salt)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := aes.NewCipher(k)
	gcm, _ := cipher.NewGCM(block)
	buf := append(append([]byte{}, salt...), nonce...)
	buf = gcm.Seal(buf, nonce, plain, []byte(joinAAD))
	return joinPrefix + base64.RawURLEncoding.EncodeToString(buf)
}

func TestCCovJoinCode(t *testing.T) {
	t.Parallel()
	const key = "join-key-123456"
	if _, err := EncryptJoin(JoinPayload{}, ""); !errors.Is(err, ErrNoKey) {
		t.Errorf("empty key: %v", err)
	}
	good := `{"v":1,"email":" A@Example.com ","s3":{"bucket":"my-bucket","accessKey":"a","secretKey":"b"}}`
	p, err := DecryptJoin("  "+ccovJoinRaw(t, []byte(good), key)+"\n", key)
	if err != nil || p.Email != "a@example.com" || p.S3.Region != "us-east-1" || p.S3.Prefix != DefaultS3Prefix {
		t.Fatalf("good: %+v %v", p, err)
	}
	enc, err := EncryptJoin(JoinPayload{Email: "a@example.com", S3: S3Settings{Bucket: "my-bucket", AccessKey: "a", SecretKey: "b"}}, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecryptJoin(enc, ""); !errors.Is(err, ErrBadJoinKey) {
		t.Errorf("empty key: %v", err)
	}
	if _, err := DecryptJoin(enc, "wrong key 123456"); !errors.Is(err, ErrBadJoinKey) {
		t.Errorf("wrong key: %v", err)
	}
	for name, code := range map[string]string{
		"too long":   joinPrefix + strings.Repeat("A", maxJoinCode),
		"no prefix":  "hello",
		"bad base64": joinPrefix + "!!!!",
		"too short":  joinPrefix + "AAAA",
	} {
		if _, err := DecryptJoin(code, key); !errors.Is(err, ErrBadJoinCode) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, plain := range map[string][]byte{
		"oversized":   bytes.Repeat([]byte("x"), maxJoinPlain+1),
		"not json":    []byte("nope"),
		"wrong ver":   []byte(`{"v":2,"email":"a@example.com"}`),
		"bad s3":      []byte(`{"v":1,"email":"a@example.com","s3":{"bucket":"x"}}`),
		"bad email":   []byte(`{"v":1,"email":"nobody","s3":{"bucket":"my-bucket","accessKey":"a","secretKey":"b"}}`),
		"empty email": []byte(`{"v":1,"email":"","s3":{"bucket":"my-bucket","accessKey":"a","secretKey":"b"}}`),
	} {
		if _, err := DecryptJoin(ccovJoinRaw(t, plain, key), key); !errors.Is(err, ErrBadJoinCode) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestCCovS3Settings(t *testing.T) {
	valid := func() S3Settings {
		return S3Settings{Bucket: "my-bucket", AccessKey: "a", SecretKey: "b"}
	}
	for name, mod := range map[string]func(*S3Settings){
		"bucket":       func(s *S3Settings) { s.Bucket = "x" },
		"region":       func(s *S3Settings) { s.Region = "US East" },
		"endpoint ftp": func(s *S3Settings) { s.Endpoint = "ftp://host" },
		"endpoint no host": func(s *S3Settings) {
			s.Endpoint = "http://"
		},
		"endpoint user":    func(s *S3Settings) { s.Endpoint = "http://u:p@host" },
		"endpoint query":   func(s *S3Settings) { s.Endpoint = "http://host?x=1" },
		"endpoint parse":   func(s *S3Settings) { s.Endpoint = "http://[::1" },
		"prefix dots":      func(s *S3Settings) { s.Prefix = "a/../b" },
		"prefix backslash": func(s *S3Settings) { s.Prefix = `a\b` },
		"prefix long":      func(s *S3Settings) { s.Prefix = strings.Repeat("p", 201) },
		"no access key":    func(s *S3Settings) { s.AccessKey = " " },
		"no secret key":    func(s *S3Settings) { s.SecretKey = "" },
		"long access key":  func(s *S3Settings) { s.AccessKey = strings.Repeat("a", 257) },
		"long session":     func(s *S3Settings) { s.SessionToken = strings.Repeat("a", 4097) },
		"long secret":      func(s *S3Settings) { s.SecretKey = strings.Repeat("a", 257) },
	} {
		s := valid()
		mod(&s)
		if err := s.Normalize(); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	s := valid()
	s.Endpoint = " https://minio.local:9000/ "
	s.Prefix = "/folder"
	s.PathStyle = true
	s.SessionToken = " tok "
	if err := s.Normalize(); err != nil {
		t.Fatal(err)
	}
	if s.Endpoint != "https://minio.local:9000" || s.Prefix != "folder/" || s.Region != "us-east-1" || s.SessionToken != "tok" {
		t.Errorf("normalized = %+v", s)
	}
	if got := s.Service(); got != "minio.local:9000" {
		t.Errorf("Service = %q", got)
	}
	if got := (S3Settings{}).Service(); got != "Amazon S3" {
		t.Errorf("Service = %q", got)
	}
	for _, ep := range []string{"nohost", "http://[::1"} {
		if got := (S3Settings{Endpoint: ep}).Service(); got != "S3-compatible storage" {
			t.Errorf("Service(%q) = %q", ep, got)
		}
	}
	p := s.Provider()
	if p.Base.Bucket != "my-bucket" || p.Base.Endpoint != s.Endpoint || !p.Base.PathStyle || p.Base.SessionToken != "tok" || p.Prefix != "folder/" {
		t.Errorf("Provider = %+v", p)
	}
}

func TestCCovSyncFile(t *testing.T) {
	dir := t.TempDir()
	f := NewSyncFile(filepath.Join(dir, "sub", "sync.json"))
	if _, ok, err := f.Load(); ok || err != nil {
		t.Fatalf("missing: %v %v", ok, err)
	}
	in := S3Settings{Bucket: "my-bucket", Region: "eu-west-1", Prefix: "termiyou/", AccessKey: "a", SecretKey: "b"}
	if err := f.Save(in); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := f.Load(); err != nil || !ok || got != in {
		t.Fatalf("load: %+v %v %v", got, ok, err)
	}
	if err := os.WriteFile(f.Path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.Load(); err == nil || !strings.Contains(err.Error(), "parse sync.json") {
		t.Errorf("garbage: %v", err)
	}
	if err := os.WriteFile(f.Path, []byte(`{"bucket":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.Load(); err == nil || !strings.Contains(err.Error(), "sync.json:") {
		t.Errorf("invalid settings: %v", err)
	}
	if err := f.Clear(); err != nil {
		t.Fatal(err)
	}
	if err := f.Clear(); err != nil {
		t.Errorf("clearing twice: %v", err)
	}
	// A directory where the file should be.
	dd := NewSyncFile(filepath.Join(dir, "isdir"))
	if err := os.MkdirAll(filepath.Join(dd.Path, "child"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := dd.Load(); err == nil {
		t.Error("load of a directory")
	}
	if err := dd.Save(in); err == nil {
		t.Error("save over a directory")
	}
	if err := dd.Clear(); err == nil {
		t.Error("clear of a non-empty directory")
	}
	// Parent is a file; temp name is a directory.
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := NewSyncFile(filepath.Join(blocker, "s.json")).Save(in); err == nil {
		t.Error("save below a file")
	}
	tf := NewSyncFile(filepath.Join(dir, "t.json"))
	if err := os.Mkdir(tf.Path+".tmp", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := tf.Save(in); err == nil {
		t.Error("save with a directory as temp file")
	}
}

func TestCCovProbe(t *testing.T) {
	ctx := context.Background()
	prov := func(rt ccovRT) *S3Provider {
		b := ccovS3(rt)
		return &S3Provider{Base: *b, Prefix: "termiyou"}
	}
	steps := func(get, put, del int) ccovRT {
		return func(r *http.Request) (*http.Response, error) {
			switch r.Method {
			case http.MethodGet:
				return ccovResp(get, "x"), nil
			case http.MethodPut:
				return ccovResp(put, "x"), nil
			}
			return ccovResp(del, "x"), nil
		}
	}
	if err := prov(steps(404, 200, 204)).Probe(ctx); err != nil {
		t.Errorf("healthy: %v", err)
	}
	for _, c := range []struct {
		get, put, del int
		want          string
	}{
		{500, 200, 204, "cannot read"},
		{404, 500, 204, "cannot write"},
		{404, 200, 500, "cannot delete"},
	} {
		if err := prov(steps(c.get, c.put, c.del)).Probe(ctx); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v", c, err)
		}
	}
}

func TestCCovHasData(t *testing.T) {
	ctx := context.Background()
	p := newCCovProv()
	if ok, err := HasData(ctx, p); ok || err != nil {
		t.Fatalf("empty: %v %v", ok, err)
	}
	p.idx.(*ccovMem).put([]byte(`{"version":1,"users":[]}`))
	if ok, err := HasData(ctx, p); !ok || err != nil {
		t.Fatalf("filled: %v %v", ok, err)
	}
	p.idx.(*ccovMem).loadErr = errCCov
	if _, err := HasData(ctx, p); !errors.Is(err, errCCov) {
		t.Fatalf("error: %v", err)
	}
}

func ccovFilledProv(t *testing.T, emails ...string) *ccovProv {
	t.Helper()
	p := newCCovProv()
	ix, err := OpenIndex(context.Background(), p.idx)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range emails {
		if _, err := ix.Create(e, RoleUser); err != nil {
			t.Fatal(err)
		}
		_ = p.Vault(e).Save(context.Background(), []byte("vault-"+e))
		_ = p.Keys(e).Save(context.Background(), []byte("keys-"+e))
	}
	return p
}

func TestCCovCopyProvider(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	from := ccovFilledProv(t, "a@example.com", "b@example.com")

	to := newCCovProv()
	if err := CopyProvider(ctx, from, to); err != nil {
		t.Fatal(err)
	}
	if d, _ := to.Vault("b@example.com").Load(ctx); string(d) != "vault-b@example.com" {
		t.Errorf("vault copy = %q", d)
	}
	if ix, _ := OpenIndex(ctx, to.idx); ix.Count() != 2 {
		t.Errorf("index copy has %d users", ix.Count())
	}

	// Keep: accounts that only the target knows stay listed.
	to2 := ccovFilledProv(t, "z@example.com")
	if err := CopyProviderKeep(ctx, from, to2); err != nil {
		t.Fatal(err)
	}
	if ix, _ := OpenIndex(ctx, to2.idx); ix.Count() != 3 {
		t.Errorf("keep: %d users, want 3", ix.Count())
	}
	to2.idx.(*ccovMem).loadErr = errCCov
	if err := CopyProviderKeep(ctx, from, to2); !errors.Is(err, errCCov) {
		t.Errorf("keep with unreadable target index: %v", err)
	}

	// Create-only into an empty target works, a second run conflicts.
	to3 := newCCovProv()
	if err := CopyProviderNew(ctx, from, to3); err != nil {
		t.Fatal(err)
	}
	if err := CopyProviderNew(ctx, from, to3); !errors.Is(err, ErrConflict) {
		t.Errorf("second create-only copy: %v", err)
	}
	// Only the index exists in the target: conflict at the index.
	to4 := newCCovProv()
	to4.idx.(*ccovMem).put([]byte(`{"version":1,"users":[]}`))
	onlyIdx := newCCovProv()
	if ix, err := OpenIndex(ctx, onlyIdx.idx); err != nil {
		t.Fatal(err)
	} else if _, err := ix.Create("a@example.com", RoleUser); err != nil {
		t.Fatal(err)
	}
	if err := CopyProviderNew(ctx, onlyIdx, to4); !errors.Is(err, ErrConflict) {
		t.Errorf("index conflict: %v", err)
	}

	// Source problems.
	bad := ccovFilledProv(t, "a@example.com")
	bad.idx.(*ccovMem).loadErr = errCCov
	if err := CopyProvider(ctx, bad, newCCovProv()); !errors.Is(err, errCCov) {
		t.Errorf("unreadable source index: %v", err)
	}
	bad = ccovFilledProv(t, "a@example.com")
	bad.Vault("a@example.com").(*ccovMem).loadErr = errCCov
	if err := CopyProvider(ctx, bad, newCCovProv()); err == nil || !strings.Contains(err.Error(), "copy vault") {
		t.Errorf("unreadable vault: %v", err)
	}
	bad = ccovFilledProv(t, "a@example.com")
	bad.Keys("a@example.com").(*ccovMem).loadErr = errCCov
	if err := CopyProvider(ctx, bad, newCCovProv()); err == nil || !strings.Contains(err.Error(), "copy keys") {
		t.Errorf("unreadable keys: %v", err)
	}
	// Target problems.
	dst := newCCovProv()
	dst.Vault("a@example.com").(*ccovMem).saveErr = errCCov
	if err := CopyProvider(ctx, from, dst); err == nil || !strings.Contains(err.Error(), "copy vault") {
		t.Errorf("unwritable vault: %v", err)
	}
	dst = newCCovProv()
	dst.Keys("a@example.com").(*ccovMem).saveErr = errCCov
	if err := CopyProvider(ctx, from, dst); err == nil || !strings.Contains(err.Error(), "copy keys") {
		t.Errorf("unwritable keys: %v", err)
	}
	dst = newCCovProv()
	dst.idx.(*ccovMem).saveErr = errCCov
	if err := CopyProvider(ctx, from, dst); err == nil || !strings.Contains(err.Error(), "copy accounts") {
		t.Errorf("unwritable index: %v", err)
	}
	dst = newCCovProv()
	dst.idx.(*ccovMem).saveErr = errCCov
	if err := CopyProviderNew(ctx, from, dst); err == nil || !strings.Contains(err.Error(), "copy accounts") {
		t.Errorf("unwritable index (create only): %v", err)
	}
	dst = newCCovProv()
	dst.idx.(*ccovMem).saveErr = errCCov
	if err := CopyProviderKeep(ctx, from, dst); err == nil || !strings.Contains(err.Error(), "copy accounts") {
		t.Errorf("unwritable index (keep): %v", err)
	}
	// An empty source: nothing to copy, no index written.
	empty := newCCovProv()
	dst = newCCovProv()
	if err := CopyProvider(ctx, empty, dst); err != nil || dst.idx.(*ccovMem).raw() != nil && len(dst.idx.(*ccovMem).raw()) != 0 {
		t.Errorf("empty source: %v", err)
	}
}

func TestCCovMigrateLegacy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const email, key = "a@example.com", "legacy-key-123456"
	run := func(p *ccovProv) error {
		_, _, _, err := MigrateLegacy(ctx, p, email, key, "", "")
		return err
	}
	if _, _, _, err := MigrateLegacy(ctx, newCCovProv(), email, "", "", ""); !errors.Is(err, ErrNoKey) {
		t.Errorf("no key: %v", err)
	}
	if _, _, migrated, err := MigrateLegacy(ctx, newCCovProv(), email, key, "", ""); migrated || err != nil {
		t.Errorf("nothing to migrate: %v %v", migrated, err)
	}
	p := newCCovProv()
	p.leg.(*ccovMem).loadErr = errCCov
	if err := run(p); !errors.Is(err, errCCov) {
		t.Errorf("legacy load error: %v", err)
	}
	// Encrypted under another key.
	p = newCCovProv()
	p.leg.(*ccovMem).put(ccovVaultBytes(t, "other-key-123456", nil))
	if err := run(p); !errors.Is(err, ErrBadKey) {
		t.Errorf("wrong key: %v", err)
	}
	// Plaintext that is broken.
	p = newCCovProv()
	p.leg.(*ccovMem).put([]byte(`{"hosts":5}`))
	if err := run(p); err == nil || errors.Is(err, ErrBadKey) {
		t.Errorf("broken plaintext: %v", err)
	}
	enc := func() *ccovProv {
		p := newCCovProv()
		p.leg.(*ccovMem).put(ccovVaultBytes(t, key, nil))
		return p
	}
	p = enc()
	p.Vault(email).(*ccovMem).saveErr = errCCov
	if err := run(p); !errors.Is(err, errCCov) {
		t.Errorf("vault save error: %v", err)
	}
	p = enc()
	p.Keys(email).(*ccovMem).saveErr = errCCov
	if err := run(p); !errors.Is(err, errCCov) {
		t.Errorf("keys save error: %v", err)
	}
	p = enc()
	p.retireErr = errCCov
	if err := run(p); err == nil || !strings.Contains(err.Error(), "retire legacy vault") {
		t.Errorf("retire error: %v", err)
	}
	// Plaintext legacy vault: the retired copy gets encrypted too, and a save
	// failure of that copy is reported.
	p = newCCovProv()
	p.leg.(*ccovMem).put([]byte(`{"version":1}`))
	if _, _, ok, err := MigrateLegacy(ctx, p, email, key, "", ""); !ok || err != nil {
		t.Fatalf("plaintext migration: %v %v", ok, err)
	}
	if !isEncrypted(p.leg.(*ccovMem).raw()) {
		t.Error("legacy copy still plaintext")
	}
	p = newCCovProv()
	p.leg.(*ccovMem).put([]byte(`{"version":1}`))
	p.leg.(*ccovMem).saveErr = errCCov
	if err := run(p); err == nil || !strings.Contains(err.Error(), "encrypt legacy vault copy") {
		t.Errorf("legacy copy save error: %v", err)
	}
	// Recordings: moved, existing files kept, errors only logged.
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "old"), filepath.Join(dir, "new")
	for _, d := range []string{src, dst, filepath.Join(src, "subdir")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for path, body := range map[string]string{
		filepath.Join(src, "a.cast"): "A", filepath.Join(src, "dup.cast"): "SRC", filepath.Join(dst, "dup.cast"): "DST",
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p = enc()
	if _, _, ok, err := MigrateLegacy(ctx, p, email, key, src, dst); !ok || err != nil {
		t.Fatalf("migration with recordings: %v %v", ok, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "a.cast")); string(b) != "A" {
		t.Errorf("a.cast = %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "dup.cast")); string(b) != "DST" {
		t.Errorf("dup.cast = %q", b)
	}
	file := filepath.Join(dir, "afile")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	p = enc()
	if _, _, ok, err := MigrateLegacy(ctx, p, email, key, file, filepath.Join(dir, "dst2")); !ok || err != nil {
		t.Errorf("recording move failure must not fail the migration: %v %v", ok, err)
	}
}

func TestCCovMoveFiles(t *testing.T) {
	dir := t.TempDir()
	if err := moveFiles("", "x"); err != nil {
		t.Error(err)
	}
	if err := moveFiles("x", ""); err != nil {
		t.Error(err)
	}
	if err := moveFiles(filepath.Join(dir, "absent"), filepath.Join(dir, "d")); err != nil {
		t.Errorf("missing source: %v", err)
	}
	empty := filepath.Join(dir, "empty")
	if err := os.Mkdir(empty, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := moveFiles(empty, filepath.Join(dir, "d")); err != nil {
		t.Errorf("empty source: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "d")); err == nil {
		t.Error("an empty source must not create the target")
	}
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	full := filepath.Join(dir, "full")
	if err := os.Mkdir(full, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(full, "a"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := moveFiles(full, filepath.Join(file, "sub")); err == nil {
		t.Error("target below a file")
	}
}
