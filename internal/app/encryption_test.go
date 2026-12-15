package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"termiyou/internal/recording"
	"termiyou/internal/store"
)

const legacyVault = `{"version":1,"hosts":[{"id":"h1","label":"legacy-host-label","address":"10.9.8.7","port":22,"username":"root","password":"legacy-password-xyz"}],"settings":{"appTheme":"dark","fontSize":14}}`

func TestOpenRequiresKey(t *testing.T) {
	b := &store.FileBackend{Path: filepath.Join(t.TempDir(), "v.json")}
	if _, err := store.Open(context.Background(), b, ""); err == nil {
		t.Fatal("open without key must fail")
	}
	if _, err := os.Stat(b.Path); !os.IsNotExist(err) {
		t.Fatal("open without key must not write a vault")
	}
}

func TestLegacyVaultMigrated(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vault.json")
	if err := os.WriteFile(path, []byte(legacyVault), 0o600); err != nil {
		t.Fatal(err)
	}
	// A stale plaintext temp file from an older version is removed.
	if err := os.WriteFile(path+".tmp", []byte(legacyVault), 0o600); err != nil {
		t.Fatal(err)
	}
	b := &store.FileBackend{Path: path}
	st, err := store.Open(context.Background(), b, "migrate-key")
	if err != nil {
		t.Fatal(err)
	}
	st.Read(func(v *store.Vault) {
		if len(v.Hosts) != 1 || v.Hosts[0].Label != "legacy-host-label" || v.Hosts[0].Password != "legacy-password-xyz" {
			t.Fatalf("data lost in migration: %+v", v.Hosts)
		}
	})
	assertNoPlaintext(t, dir, "legacy-host-label", "legacy-password-xyz", "10.9.8.7")
	raw, _ := os.ReadFile(path)
	if !bytes.Contains(raw, []byte("termiyou-encrypted-v1")) {
		t.Fatal("vault on disk is not an encrypted envelope")
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("stale temp file not removed")
	}

	// Wrong key fails and leaves the file untouched.
	if _, err := store.Open(context.Background(), b, "wrong-key"); err == nil {
		t.Fatal("wrong key must fail")
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(raw, after) {
		t.Fatal("wrong key changed the stored vault")
	}

	// The same key opens it again (any machine with the key can read it).
	st2, err := store.Open(context.Background(), b, "migrate-key")
	if err != nil {
		t.Fatal(err)
	}
	st2.Read(func(v *store.Vault) {
		if len(v.Hosts) != 1 || v.Hosts[0].Label != "legacy-host-label" {
			t.Fatalf("reopen failed: %+v", v.Hosts)
		}
	})
}

func TestExportEncrypted(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "vault.json"), []byte(legacyVault), 0o600); err != nil {
		t.Fatal(err)
	}
	// The first sign-up migrates the plaintext legacy vault; the account master
	// is then the typed key.
	e := newTestServerAt(t, root, nil)
	e.c = e.signup(adminName, "export-key-123456")

	res, err := e.c.Get(e.ts.URL + "/api/vault/export")
	if err != nil {
		t.Fatal(err)
	}
	exported, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("export: %d %s", res.StatusCode, exported)
	}
	if !bytes.Contains(exported, []byte("termiyou-encrypted-v1")) {
		t.Fatal("export is not an encrypted envelope")
	}
	for _, s := range []string{"legacy-host-label", "legacy-password-xyz", "10.9.8.7"} {
		if bytes.Contains(exported, []byte(s)) {
			t.Fatalf("export leaks %q", s)
		}
	}
	assertNoPlaintext(t, root, "legacy-host-label", "legacy-password-xyz", "10.9.8.7")

	// Encrypted export imports into another vault that uses the same secret.
	other, err := store.Open(context.Background(), &store.FileBackend{Path: filepath.Join(t.TempDir(), "v.json")}, "export-key-123456")
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Import(exported); err != nil {
		t.Fatal(err)
	}
	other.Read(func(v *store.Vault) {
		if len(v.Hosts) != 1 || v.Hosts[0].Password != "legacy-password-xyz" {
			t.Fatalf("import of encrypted export failed: %+v", v.Hosts)
		}
	})

	// A different key cannot import it.
	wrong, err := store.Open(context.Background(), &store.FileBackend{Path: filepath.Join(t.TempDir(), "v.json")}, "other-key")
	if err != nil {
		t.Fatal(err)
	}
	if err := wrong.Import(exported); err == nil {
		t.Fatal("import with a different key must fail")
	}

	// Legacy plaintext backups still import, and are stored encrypted.
	if c := e.do("POST", "/api/vault/import", json.RawMessage(legacyVault), nil); c != 200 {
		t.Fatalf("plaintext import: %d", c)
	}
	assertNoPlaintext(t, root, "legacy-host-label", "legacy-password-xyz")
}

func TestFirstAccountMigratesLegacyVault(t *testing.T) {
	root := t.TempDir()
	// An encrypted single-user vault of the previous version, with a recording.
	const key = "legacy-vault-key-1"
	legacy := filepath.Join(root, "vault.json")
	st, err := store.Open(context.Background(), &store.FileBackend{Path: legacy}, key)
	if err != nil {
		t.Fatal(err)
	}
	recID := "abababababababababababababababab"
	if err := st.Update(func(v *store.Vault) error {
		v.Hosts = append(v.Hosts, store.Host{Meta: store.Meta{ID: "h1"}, Label: "legacy-host-label", Address: "10.9.8.7"})
		v.History = append(v.History, store.HistoryEntry{Meta: store.Meta{ID: recID}, Recorded: true})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	recDir := filepath.Join(root, "recordings")
	r, err := recording.Open(filepath.Join(recDir, recID+".cast"), key, 80, 24, "t", 0)
	if err != nil {
		t.Fatal(err)
	}
	r.Write([]byte("legacy-recording-output"))
	if _, err := r.Close(); err != nil {
		t.Fatal(err)
	}

	e := newTestServerAt(t, root, nil)
	// A wrong key does not create the account or touch the vault.
	before, _ := os.ReadFile(legacy)
	code, body := bcall(t, browser(t), "POST", e.ts.URL+"/api/auth/signup", map[string]string{"email": "root@example.com", "key": "not-the-legacy-key"})
	if code != 401 || body["code"] != "badkey" {
		t.Fatalf("wrong legacy key: %d %v", code, body)
	}
	if after, _ := os.ReadFile(legacy); !bytes.Equal(before, after) || e.srv.UserCount() != 0 {
		t.Fatal("a wrong key must change nothing")
	}

	c, recovery := e.signupCode("root", key)
	if recovery == "" {
		t.Fatal("recovery code missing")
	}
	// The legacy vault moved into the account, recordings with it.
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatal("legacy vault must be renamed")
	}
	if _, err := os.Stat(legacy + ".migrated"); err != nil {
		t.Fatalf("legacy vault must be kept as .migrated: %v", err)
	}
	var hosts []store.Host
	if code := e.doAs(c, "GET", "/api/hosts", nil, &hosts); code != 200 || len(hosts) != 1 || hosts[0].Label != "legacy-host-label" {
		t.Fatalf("migrated hosts: %d %+v", code, hosts)
	}
	if code, _ := bcall(t, c, "GET", e.ts.URL+"/api/recordings/"+recID, nil); code != 200 {
		t.Fatalf("migrated recording: %d", code)
	}
	var info map[string]any
	e.doAs(c, "GET", "/api/info", nil, &info)
	if u, _ := info["user"].(map[string]any); u["role"] != "admin" {
		t.Fatalf("migrated account must be admin: %v", info)
	}
	// The key opens it from a new login, and the vault is not readable without it.
	if _, code, _ := e.login("root", key); code != 200 {
		t.Fatalf("login with the legacy key: %d", code)
	}
	assertNoPlaintext(t, root, "legacy-host-label", "legacy-recording-output")
	// A second signup does not migrate anything again.
	c2 := e.signup("second", unlockKey)
	var h2 []store.Host
	e.doAs(c2, "GET", "/api/hosts", nil, &h2)
	if len(h2) != 0 {
		t.Fatalf("second user must start empty: %+v", h2)
	}
}

func TestMigrateRecordings(t *testing.T) {
	dir := t.TempDir()
	cast := "{\"version\":2,\"width\":80,\"height\":24}\n[0.1,\"o\",\"plain-recording-output\"]\n"
	plainPath := filepath.Join(dir, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.cast")
	if err := os.WriteFile(plainPath, []byte(cast), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb.cast.tmp"), []byte(cast), 0o600); err != nil {
		t.Fatal(err)
	}
	// An already encrypted file is left as is.
	encPath := filepath.Join(dir, "cccccccccccccccccccccccccccccccc.cast")
	r, err := recording.Open(encPath, "rk", 80, 24, "t", 0)
	if err != nil {
		t.Fatal(err)
	}
	r.Write([]byte("enc-output"))
	if _, err := r.Close(); err != nil {
		t.Fatal(err)
	}
	encBefore, _ := os.ReadFile(encPath)

	if _, err := recording.ReadFile(plainPath, "rk"); err == nil {
		t.Fatal("plaintext recording must not be served before migration")
	}
	n, err := recording.MigrateDir(dir, "rk")
	if err != nil || n != 1 {
		t.Fatalf("migrate: n=%d err=%v", n, err)
	}
	got, err := recording.ReadFile(plainPath, "rk")
	if err != nil || string(got) != cast {
		t.Fatalf("replay after migration: %v %q", err, got)
	}
	encAfter, _ := os.ReadFile(encPath)
	if !bytes.Equal(encBefore, encAfter) {
		t.Fatal("encrypted recording was rewritten")
	}
	assertNoPlaintext(t, dir, "plain-recording-output", "enc-output")
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".tmp" {
			t.Fatalf("temp file left: %s", e.Name())
		}
	}
	if n, err := recording.MigrateDir(dir, "rk"); err != nil || n != 0 {
		t.Fatalf("second migrate: n=%d err=%v", n, err)
	}
	if _, err := recording.Open(filepath.Join(dir, "x.cast"), "", 80, 24, "t", 0); err == nil {
		t.Fatal("recording without key must fail")
	}
}

func TestRecordingDisabledWithoutDirectory(t *testing.T) {
	e := newTestServer(t, func(c *Config) { c.RecordingsDir = nil })
	e.c = e.signup(adminName, unlockKey)
	a := e.account(adminName)
	if err := a.store.Update(func(v *store.Vault) error {
		v.Settings.RecordSessions = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if rec := a.startRecording("dddddddddddddddddddddddddddddddd", "t", 80, 24); rec != nil {
		rec.Close()
		t.Fatal("recording must be disabled without a directory")
	}
}

// assertNoPlaintext fails if any file under dir contains one of the markers.
func assertNoPlaintext(t *testing.T, dir string, markers ...string) {
	t.Helper()
	filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		data, _ := os.ReadFile(p)
		for _, m := range markers {
			if bytes.Contains(data, []byte(m)) {
				t.Fatalf("%s contains plaintext %q", p, m)
			}
		}
		return nil
	})
}
