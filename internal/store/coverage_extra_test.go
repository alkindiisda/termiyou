package store

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

const testSecret = "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"

func TestPasskeyWraps(t *testing.T) {
	master, err := NewMaster()
	if err != nil {
		t.Fatal(err)
	}
	k := &KeysFile{}
	pk := PasskeyKey{PublicKey: []byte{1, 2, 3}, Alg: -7, RPID: "example.com", Origin: "https://example.com"}

	for _, bad := range []struct{ id, secret string }{
		{"", testSecret}, {"id", "short"}, {"id", strings.Repeat("z", 64)}, {strings.Repeat("a", 1025), testSecret},
	} {
		if err := k.AddPasskey(master, bad.id, "n", bad.secret, pk); !errors.Is(err, ErrBadPasskey) {
			t.Fatalf("AddPasskey(%q, %q) = %v, want ErrBadPasskey", bad.id, bad.secret, err)
		}
	}
	if err := k.AddPasskey(master, "id1", "n", testSecret, PasskeyKey{}); !errors.Is(err, ErrBadPasskey) {
		t.Fatalf("a passkey without a public key must be refused: %v", err)
	}

	if err := k.AddPasskey(master, "id1", strings.Repeat("x", 200), testSecret, pk); err != nil {
		t.Fatal(err)
	}
	got, ok := k.Passkey("id1")
	if !ok || len(got.Name) != 80 || got.RPID != "example.com" || got.Alg != -7 {
		t.Fatalf("Passkey: %+v %v", got, ok)
	}
	if !k.HasPasskey("id1") || k.HasPasskey("nope") {
		t.Fatal("HasPasskey")
	}
	if m, err := k.UnlockWithPasskey("id1", testSecret); err != nil || m != master {
		t.Fatalf("UnlockWithPasskey: %q %v", m, err)
	}
	if _, err := k.UnlockWithPasskey("id1", strings.Repeat("ab", 32)); err == nil {
		t.Fatal("the wrong secret must not unlock")
	}
	if _, err := k.UnlockWithPasskey("missing", testSecret); !errors.Is(err, ErrBadKey) {
		t.Fatalf("unknown id: %v", err)
	}
	if _, err := k.UnlockWithPasskey("id1", "short"); !errors.Is(err, ErrBadKey) {
		t.Fatalf("malformed secret: %v", err)
	}

	// Same id replaces, not appends.
	if err := k.AddPasskey(master, "id1", "renamed", testSecret, pk); err != nil || len(k.Passkeys) != 1 || k.Passkeys[0].Name != "renamed" {
		t.Fatalf("replace: %v %+v", err, k.Passkeys)
	}

	// Entries without a public key (older builds) are ignored.
	k.Passkeys = append(k.Passkeys, PasskeyWrap{ID: "old"})
	if k.HasPasskey("old") {
		t.Fatal("a passkey without a public key must count as absent")
	}
	if _, err := k.UnlockWithPasskey("old", testSecret); !errors.Is(err, ErrBadKey) {
		t.Fatalf("old entry: %v", err)
	}
	k.Passkeys = k.Passkeys[:1]

	// Limit.
	for i := len(k.Passkeys); i < MaxPasskeys; i++ {
		if err := k.AddPasskey(master, "p"+strings.Repeat("x", i), "n", testSecret, pk); err != nil {
			t.Fatal(err)
		}
	}
	if err := k.AddPasskey(master, "one-too-many", "n", testSecret, pk); !errors.Is(err, ErrTooManyPasskeys) {
		t.Fatalf("limit: %v", err)
	}

	if !k.RemovePasskey("id1") || k.RemovePasskey("id1") {
		t.Fatal("RemovePasskey must report whether it existed")
	}
	if k.HasPasskey("id1") {
		t.Fatal("removed passkey still present")
	}
}

func TestStoreExportImportInfo(t *testing.T) {
	ctx := context.Background()
	b := &FileBackend{Path: t.TempDir() + "/vault.json"}
	s, err := Open(ctx, b, "pass")
	if err != nil {
		t.Fatal(err)
	}
	info := s.Info()
	if info["backend"] != b.Describe() || info["encrypted"] != true {
		t.Fatalf("Info: %v", info)
	}
	exp, err := s.Export()
	if err != nil || bytes.Contains(exp, []byte(`"hosts"`)) {
		t.Fatalf("Export must be encrypted: %v %q", err, exp)
	}

	// Importing the envelope into another store with the same key works.
	b2 := &FileBackend{Path: t.TempDir() + "/vault.json"}
	s2, err := Open(ctx, b2, "pass")
	if err != nil {
		t.Fatal(err)
	}
	if err := s2.Import(exp); err != nil {
		t.Fatalf("Import: %v", err)
	}
	if err := s2.Import([]byte("not json")); err == nil {
		t.Fatal("Import of garbage must fail")
	}

	// Refresh helpers: RefreshIfOlder skips a fresh store and checks an old one.
	if changed, err := s2.RefreshIfOlder(ctx, time.Hour); changed || err != nil {
		t.Fatalf("RefreshIfOlder(fresh) = %v %v", changed, err)
	}
	if _, err := s2.RefreshIfOlder(ctx, 0); err != nil {
		t.Fatalf("RefreshIfOlder(0): %v", err)
	}
}

func TestIndexRollback(t *testing.T) {
	ctx := context.Background()
	ix, err := OpenIndex(ctx, &FileBackend{Path: t.TempDir() + "/users.json"})
	if err != nil {
		t.Fatal(err)
	}
	admin, err := ix.Create("root@example.com", RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	// Delete refuses the only admin; Rollback is for a failed first sign-up.
	if err := ix.Delete(admin.ID); err == nil {
		t.Fatal("Delete must refuse the last admin")
	}
	if err := ix.Rollback(admin.ID); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if ix.Count() != 0 {
		t.Fatalf("count after rollback: %d", ix.Count())
	}
	if err := ix.Rollback("missing"); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("Rollback of unknown id: %v", err)
	}
}

func TestSnippetAndProviderBits(t *testing.T) {
	if got := snippet([]byte("  short \n")); got != "short" {
		t.Fatalf("snippet: %q", got)
	}
	if got := snippet(bytes.Repeat([]byte("a"), 400)); len(got) != 303 || !strings.HasSuffix(got, "...") {
		t.Fatalf("long snippet: %d", len(got))
	}
	var bb badBackend
	if bb.Describe() != "invalid" || !errors.Is(bb.Delete(context.Background()), ErrBadUserID) {
		t.Fatal("badBackend")
	}
	p := S3Settings{Bucket: "b", Region: "r", Endpoint: "http://x", PathStyle: true, AccessKey: "a", SecretKey: "s", Prefix: "p"}.Provider()
	if p.Base.Bucket != "b" || p.Base.Endpoint != "http://x" || !p.Base.PathStyle || p.Prefix != "p" {
		t.Fatalf("S3Settings.Provider: %+v", p)
	}
	sb := &switchBackend{get: func() Backend { return &plainBackend{data: []byte("z")} }}
	if got, err := sb.Load(context.Background()); err != nil || string(got) != "z" {
		t.Fatalf("switchBackend.Load: %q %v", got, err)
	}
}
