package store

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
)

func TestKeyWrap(t *testing.T) {
	keys, master, code, err := CreateKeys("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if len(master) != 64 {
		t.Fatalf("master length %d", len(master))
	}
	tests := []struct {
		name string
		key  string
		ok   bool
	}{
		{"right key", "correct horse battery", true},
		{"wrong key", "correct horse batterY", false},
		{"empty key", "", false},
	}
	for _, tc := range tests {
		got, err := keys.UnlockWithKey(tc.key)
		if tc.ok {
			if err != nil || got != master {
				t.Errorf("%s: got %q, %v", tc.name, got, err)
			}
		} else if !errors.Is(err, ErrBadKey) {
			t.Errorf("%s: want ErrBadKey, got %v", tc.name, err)
		}
	}
	if got, err := keys.UnlockWithRecovery(code); err != nil || got != master {
		t.Errorf("recovery: got %q, %v", got, err)
	}
	if _, err := keys.UnlockWithRecovery("AAAA-BBBB"); !errors.Is(err, ErrBadRecoveryCode) {
		t.Errorf("malformed code: %v", err)
	}
}

func TestRecoveryFlow(t *testing.T) {
	keys, master, code, err := CreateKeys("first key 123456")
	if err != nil {
		t.Fatal(err)
	}
	m, err := keys.UnlockWithRecovery(code)
	if err != nil || m != master {
		t.Fatalf("recovery unlock: %v", err)
	}
	if err := keys.RewrapKey(m, "second key 123456"); err != nil {
		t.Fatal(err)
	}
	if _, err := keys.UnlockWithKey("first key 123456"); !errors.Is(err, ErrBadKey) {
		t.Errorf("old key must stop working, got %v", err)
	}
	if got, err := keys.UnlockWithKey("second key 123456"); err != nil || got != master {
		t.Errorf("new key: %q %v", got, err)
	}
	newCode, err := keys.RewrapRecovery(master)
	if err != nil {
		t.Fatal(err)
	}
	if newCode == code {
		t.Error("recovery code must rotate")
	}
	if _, err := keys.UnlockWithRecovery(code); !errors.Is(err, ErrBadKey) {
		t.Errorf("old code must stop working, got %v", err)
	}
	if got, err := keys.UnlockWithRecovery(newCode); err != nil || got != master {
		t.Errorf("new code: %q %v", got, err)
	}
}

func TestRecoveryCodeNormalise(t *testing.T) {
	code, err := NewRecoveryCode()
	if err != nil {
		t.Fatal(err)
	}
	if len(code) != 39 || strings.Count(code, "-") != 7 {
		t.Fatalf("unexpected format %q", code)
	}
	variants := []string{
		code,
		strings.ToLower(code),
		strings.ReplaceAll(code, "-", ""),
		strings.ReplaceAll(code, "-", " "),
		"  " + strings.ToLower(strings.ReplaceAll(code, "-", " ")) + "\n",
	}
	for _, v := range variants {
		got, err := ParseRecoveryCode(v)
		if err != nil || got != code {
			t.Errorf("ParseRecoveryCode(%q) = %q, %v", v, got, err)
		}
	}
	for _, bad := range []string{"", "ABCD", code + "A", "0189-0189-0189-0189-0189-0189-0189-0189"} {
		if _, err := ParseRecoveryCode(bad); err == nil {
			t.Errorf("ParseRecoveryCode(%q) should fail", bad)
		}
	}
}

func TestKeysFileHasNoPlaintext(t *testing.T) {
	dir := t.TempDir()
	p, err := NewFileProvider(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	keys, master, code, err := CreateKeys("a long login key")
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveKeys(ctx, p.Keys("abc123@example.com"), keys); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "users", "abc123@example.com", "keys.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"a long login key", master, code, strings.ReplaceAll(code, "-", "")} {
		if bytes.Contains(raw, []byte(secret)) {
			t.Errorf("keys.json contains a secret: %q", secret)
		}
	}
	back, err := LoadKeys(ctx, p.Keys("abc123@example.com"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := back.UnlockWithKey("a long login key"); err != nil || got != master {
		t.Errorf("reload unlock: %v", err)
	}
}

func TestValidate(t *testing.T) {
	emails := []struct {
		in string
		ok bool
	}{
		{"bob@example.com", true}, {"a.b_c-d+tag%x@sub.example.co", true}, {"  Bob@Example.COM ", true},
		{"bob", false}, {"bob@", false}, {"@example.com", false}, {"bob@example", false},
		{"a@b@example.com", false}, {"a..b@example.com", false}, {"bob@example..com", false},
		{"../x@example.com", false}, {"a/b@example.com", false}, {`a\b@example.com`, false},
		{"bob@exa/mple.com", false}, {".bob@example.com", false}, {"bob.@example.com", false},
		{"bob@example.com.", false}, {"bob@-.com", true}, {"bob smith@example.com", false},
		{strings.Repeat("x", 65) + "@example.com", false},
		{strings.Repeat("x", 64) + "@" + strings.Repeat("y", 63) + "." + strings.Repeat("z", 63) + "." + strings.Repeat("w", 63) + "." + strings.Repeat("v", 60), false},
	}
	for _, tc := range emails {
		err := ValidateEmail(NormalizeEmail(tc.in))
		if (err == nil) != tc.ok {
			t.Errorf("ValidateEmail(%q) = %v, want ok=%v", tc.in, err, tc.ok)
		}
	}
	if got := NormalizeEmail("  Bob@Example.COM "); got != "bob@example.com" {
		t.Errorf("NormalizeEmail = %q", got)
	}
	if ValidateKey("short") == nil || ValidateKey("exactly12chr") != nil || ValidateKey("üüüüüüüüüüüü") != nil {
		t.Error("key length check wrong (counts runes, min 12)")
	}
}

func TestIndex(t *testing.T) {
	ctx := context.Background()
	b := &FileBackend{Path: filepath.Join(t.TempDir(), "users.json")}
	ix, err := OpenIndex(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := ix.Create("Alice@Example.com", RoleAdmin)
	if err != nil || admin.Email != "alice@example.com" || admin.ID == "" {
		t.Fatalf("create: %+v %v", admin, err)
	}
	if _, err := ix.Create("ALICE@example.com", RoleUser); !errors.Is(err, ErrUserExists) {
		t.Errorf("duplicate (case-insensitive): %v", err)
	}
	if _, err := ix.Create("x", RoleUser); !errors.Is(err, ErrBadEmail) {
		t.Errorf("bad name: %v", err)
	}
	if _, err := ix.Create("carol@example.com", "root"); !errors.Is(err, ErrBadRole) {
		t.Errorf("bad role: %v", err)
	}
	bob, err := ix.Create("bob@example.com", RoleUser)
	if err != nil {
		t.Fatal(err)
	}
	if u, ok := ix.ByEmail("  BOB@example.com "); !ok || u.ID != bob.ID {
		t.Error("ByEmail should be case-insensitive")
	}
	if u, ok := ix.ByID(admin.ID); !ok || u.Email != "alice@example.com" {
		t.Error("ByID")
	}
	if ix.Count() != 2 || ix.AdminCount() != 1 {
		t.Errorf("counts %d %d", ix.Count(), ix.AdminCount())
	}
	if err := ix.SetDisabled(bob.ID, true); err != nil {
		t.Fatal(err)
	}
	if u, _ := ix.ByID(bob.ID); !u.Disabled {
		t.Error("bob should be disabled")
	}
	if err := ix.SetDisabled(admin.ID, true); err == nil {
		t.Error("disabling the last admin must fail")
	}
	if err := ix.Delete(admin.ID); err == nil {
		t.Error("deleting the last admin must fail")
	}
	if err := ix.SetDisabled("nope", true); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("unknown id: %v", err)
	}

	// Persistence: reopen from disk.
	ix2, err := OpenIndex(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	if ix2.Count() != 2 {
		t.Fatalf("reloaded count %d", ix2.Count())
	}
	if u, _ := ix2.ByEmail("bob@example.com"); !u.Disabled {
		t.Error("disabled flag not persisted")
	}
	if err := ix2.Delete(bob.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := ix2.ByEmail("bob@example.com"); ok || ix2.Count() != 1 {
		t.Error("bob should be deleted")
	}
	if l := ix2.List(); len(l) != 1 || l[0].Email != "alice@example.com" {
		t.Errorf("list: %+v", l)
	}
}

func TestFileProviderLayout(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "data")
	p, err := NewFileProvider(root, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	id := "u1abc@example.com"
	// Stale temp files from an interrupted write are removed on start.
	if err := os.MkdirAll(filepath.Join(root, "users", id), 0o700); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(root, "users", id, "vault.json.tmp")
	if err := os.WriteFile(stale, []byte("plaintext"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewFileProvider(root, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Error("stale temp file should be removed")
	}

	for _, b := range []Backend{p.Index(), p.Vault(id), p.Keys(id)} {
		if err := b.Save(ctx, []byte("{}")); err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range []string{"users.json", "users/u1abc@example.com/vault.json", "users/u1abc@example.com/keys.json"} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			t.Errorf("missing %s: %v", rel, err)
		}
	}
	for _, bad := range []string{"../evil", "../evil@example.com", "a/b@example.com", `a\b@example.com`, "nodomain", "Upper@example.com", ""} {
		if _, err := p.Vault(bad).Load(ctx); !errors.Is(err, ErrBadUserID) {
			t.Errorf("bad folder name %q must be rejected, got %v", bad, err)
		}
		if _, err := p.Keys(bad).Load(ctx); !errors.Is(err, ErrBadUserID) {
			t.Errorf("bad folder name %q must be rejected for keys, got %v", bad, err)
		}
	}
	if err := p.RemoveUser(ctx, "../.."); !errors.Is(err, ErrBadUserID) {
		t.Errorf("RemoveUser bad id: %v", err)
	}
	if err := p.RemoveUser(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "users", id)); !errors.Is(err, os.ErrNotExist) {
		t.Error("user directory should be gone")
	}
	if _, err := os.Stat(filepath.Join(root, "users.json")); err != nil {
		t.Error("index must stay")
	}
}

func seedLegacy(t *testing.T, b Backend, key string, encrypt bool) {
	t.Helper()
	ctx := context.Background()
	if !encrypt {
		if err := b.Save(ctx, []byte(`{"version":1,"hosts":[{"id":"h1","label":"legacy-host"}]}`)); err != nil {
			t.Fatal(err)
		}
		return
	}
	s, err := Open(ctx, b, key)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Update(func(v *Vault) error {
		v.Hosts = append(v.Hosts, Host{Label: "legacy-host"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func hasLegacyHost(t *testing.T, b Backend, master string) bool {
	t.Helper()
	s, err := Open(context.Background(), b, master)
	if err != nil {
		t.Fatalf("open migrated vault: %v", err)
	}
	found := false
	s.Read(func(v *Vault) {
		for _, h := range v.Hosts {
			if h.Label == "legacy-host" {
				found = true
			}
		}
	})
	return found
}

func TestMigrateLegacy(t *testing.T) {
	for _, encrypted := range []bool{true, false} {
		name := "plaintext"
		if encrypted {
			name = "encrypted"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			ctx := context.Background()
			p, err := NewFileProvider(root, "")
			if err != nil {
				t.Fatal(err)
			}
			key := "legacy key 123456"
			seedLegacy(t, p.Legacy(), key, encrypted)
			legacyRec := filepath.Join(root, "recordings")
			userRec := filepath.Join(root, "users", "u1@example.com", "recordings")
			if err := os.MkdirAll(legacyRec, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(legacyRec, "a.cast"), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}

			if encrypted {
				if _, _, _, err := MigrateLegacy(ctx, p, "u1@example.com", "wrong key 123456", legacyRec, userRec); !errors.Is(err, ErrBadKey) {
					t.Fatalf("wrong key: want ErrBadKey, got %v", err)
				}
				if _, err := os.Stat(filepath.Join(root, "vault.json")); err != nil {
					t.Fatal("legacy vault must stay after a failed migration")
				}
			}

			keys, code, migrated, err := MigrateLegacy(ctx, p, "u1@example.com", key, legacyRec, userRec)
			if err != nil || !migrated {
				t.Fatalf("migrate: %v migrated=%v", err, migrated)
			}
			master, err := keys.UnlockWithKey(key)
			if err != nil || master != key {
				t.Fatalf("master should equal the typed key: %q %v", master, err)
			}
			if m, err := keys.UnlockWithRecovery(code); err != nil || m != key {
				t.Errorf("recovery after migration: %v", err)
			}
			if st, _ := Inspect(ctx, p.Vault("u1@example.com")); st != "encrypted" {
				t.Errorf("migrated vault state %q", st)
			}
			if !hasLegacyHost(t, p.Vault("u1@example.com"), master) {
				t.Error("migrated vault lost its content")
			}
			if _, err := LoadKeys(ctx, p.Keys("u1@example.com")); err != nil {
				t.Errorf("keys.json not saved: %v", err)
			}
			if _, err := os.Stat(filepath.Join(root, "vault.json")); !errors.Is(err, os.ErrNotExist) {
				t.Error("legacy vault.json should be renamed")
			}
			if _, err := os.Stat(filepath.Join(root, "vault.json.migrated")); err != nil {
				t.Errorf("vault.json.migrated missing: %v", err)
			}
			if _, err := os.Stat(filepath.Join(userRec, "a.cast")); err != nil {
				t.Errorf("recording not moved: %v", err)
			}
			if _, err := os.Stat(filepath.Join(legacyRec, "a.cast")); !errors.Is(err, os.ErrNotExist) {
				t.Error("recording should leave the legacy dir")
			}
			// A second run finds nothing to migrate.
			if _, _, again, err := MigrateLegacy(ctx, p, "u2@example.com", key, "", ""); err != nil || again {
				t.Errorf("second migrate: %v migrated=%v", err, again)
			}
		})
	}
}

// fakeS3 is a minimal path-style S3 server: PUT, GET, DELETE and list-type=2.
type fakeS3 struct {
	mu   sync.Mutex
	objs map[string][]byte
}

func (f *fakeS3) keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for k := range f.objs {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") {
		http.Error(w, "unsigned", http.StatusForbidden)
		return
	}
	key := strings.TrimPrefix(r.URL.Path, "/bkt/")
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.Method {
	case http.MethodPut:
		b, _ := io.ReadAll(r.Body)
		f.objs[key] = b
	case http.MethodDelete:
		delete(f.objs, key)
		w.WriteHeader(http.StatusNoContent)
	case http.MethodGet:
		if key == "" {
			prefix := r.URL.Query().Get("prefix")
			var res struct {
				XMLName  xml.Name `xml:"ListBucketResult"`
				Contents []struct {
					Key string
				}
				IsTruncated bool
			}
			for k := range f.objs {
				if strings.HasPrefix(k, prefix) {
					res.Contents = append(res.Contents, struct{ Key string }{k})
				}
			}
			_ = xml.NewEncoder(w).Encode(res)
			return
		}
		b, ok := f.objs[key]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b)
	}
}

func TestS3Provider(t *testing.T) {
	fake := &fakeS3{objs: map[string][]byte{}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	ctx := context.Background()
	p := &S3Provider{
		Base: S3Backend{
			Bucket: "bkt", Region: "us-east-1", Endpoint: srv.URL, PathStyle: true,
			AccessKey: "ak", SecretKey: "sk", Client: srv.Client(),
		},
		Prefix:    "termiyou",
		LegacyKey: "termiyou/vault.json",
	}
	if got := p.Describe(); got != "s3://bkt/termiyou/" {
		t.Errorf("describe %q", got)
	}
	for _, b := range []Backend{p.Index(), p.Vault("u1@example.com"), p.Keys("u1@example.com"), p.Vault("u2@example.com")} {
		if err := b.Save(ctx, []byte("{}")); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"termiyou/users.json", "termiyou/users/u1@example.com/keys.json", "termiyou/users/u1@example.com/vault.json", "termiyou/users/u2@example.com/vault.json"}
	if got := fake.keys(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("object keys %v", got)
	}
	if _, err := p.Vault("../x@example.com").Load(ctx); !errors.Is(err, ErrBadUserID) {
		t.Errorf("bad id: %v", err)
	}
	if err := p.RemoveUser(ctx, "u1@example.com"); err != nil {
		t.Fatal(err)
	}
	want = []string{"termiyou/users.json", "termiyou/users/u2@example.com/vault.json"}
	if got := fake.keys(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("after RemoveUser: %v", got)
	}
	if _, err := p.Keys("u1@example.com").Load(ctx); !errors.Is(err, ErrNotFound) {
		t.Errorf("removed object: %v", err)
	}

	// S3 legacy migration: copy to the user's vault, then delete the legacy object.
	seedLegacy(t, p.Legacy(), "s3 legacy key 12", true)
	keys, _, migrated, err := MigrateLegacy(ctx, p, "u3@example.com", "s3 legacy key 12", "", "")
	if err != nil || !migrated {
		t.Fatalf("s3 migrate: %v %v", err, migrated)
	}
	if m, err := keys.UnlockWithKey("s3 legacy key 12"); err != nil || m != "s3 legacy key 12" {
		t.Errorf("unlock: %v", err)
	}
	if !hasLegacyHost(t, p.Vault("u3@example.com"), "s3 legacy key 12") {
		t.Error("s3 migrated vault lost its content")
	}
	if _, err := p.Legacy().Load(ctx); !errors.Is(err, ErrNotFound) {
		t.Errorf("legacy object should be deleted: %v", err)
	}
}
