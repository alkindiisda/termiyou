package app

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"termiyou/internal/store"
)

func TestGenerateKeyTypes(t *testing.T) {
	for _, tc := range []struct {
		typ  string
		bits int
		want string
	}{
		{"", 0, "ssh-ed25519"},
		{"ed25519", 0, "ssh-ed25519"},
		{"rsa", 2048, "ssh-rsa"},
		{"ecdsa", 0, "ecdsa-sha2-nistp256"},
		{"ecdsa", 256, "ecdsa-sha2-nistp256"},
		{"ecdsa", 384, "ecdsa-sha2-nistp384"},
		{"ecdsa", 521, "ecdsa-sha2-nistp521"},
	} {
		pem, err := generateKey(tc.typ, tc.bits, "c", "")
		if err != nil {
			t.Fatalf("%s/%d: %v", tc.typ, tc.bits, err)
		}
		signer, err := ssh.ParsePrivateKey([]byte(pem))
		if err != nil || signer.PublicKey().Type() != tc.want {
			t.Fatalf("%s/%d: %v %v", tc.typ, tc.bits, signer, err)
		}
	}
	for _, tc := range []struct {
		typ  string
		bits int
	}{{"rsa", 1024}, {"rsa", 9000}, {"ecdsa", 100}, {"dsa", 0}} {
		if _, err := generateKey(tc.typ, tc.bits, "c", ""); err == nil {
			t.Errorf("%s/%d must be refused", tc.typ, tc.bits)
		}
	}
	pem, err := generateKey("ed25519", 0, "c", "secret")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ssh.ParsePrivateKey([]byte(pem)); err == nil {
		t.Fatal("a passphrase-protected key must not parse without the passphrase")
	}
	if _, err := ssh.ParsePrivateKeyWithPassphrase([]byte(pem), []byte("secret")); err != nil {
		t.Fatalf("with passphrase: %v", err)
	}
}

func TestShellQuoteAndLimitedBuffer(t *testing.T) {
	if got := shellQuote(`it's`); got != `'it'\''s'` {
		t.Fatalf("shellQuote: %s", got)
	}
	b := &limitedBuffer{max: 4}
	if n, err := b.WriteString("abcdefgh"); err != nil || n != 8 {
		t.Fatalf("WriteString: %d %v", n, err)
	}
	if got := b.String(); len(got) > 4 {
		t.Fatalf("limit not applied: %q", got)
	}
}

func TestCleanupRefsAndPrepGroup(t *testing.T) {
	newVault := func() *store.Vault {
		return &store.Vault{
			Groups: []store.Group{
				{Meta: store.Meta{ID: "root"}, Label: "root"},
				{Meta: store.Meta{ID: "mid"}, Label: "mid", ParentID: "root", KeyID: "k1", IdentityID: "i1"},
				{Meta: store.Meta{ID: "leaf"}, Label: "leaf", ParentID: "mid"},
			},
			Hosts: []store.Host{
				{Meta: store.Meta{ID: "h1"}, GroupID: "mid", KeyID: "k1", IdentityID: "i1"},
			},
			Identities: []store.Identity{{Meta: store.Meta{ID: "i1"}, KeyID: "k1"}},
		}
	}
	v := newVault()
	cleanupRefs(v, "groups", "mid")
	if v.Hosts[0].GroupID != "root" || v.Groups[2].ParentID != "root" {
		t.Fatalf("groups cleanup: host %q leaf parent %q", v.Hosts[0].GroupID, v.Groups[2].ParentID)
	}
	v = newVault()
	cleanupRefs(v, "keys", "k1")
	if v.Hosts[0].KeyID != "" || v.Groups[1].KeyID != "" || v.Identities[0].KeyID != "" {
		t.Fatalf("keys cleanup: %+v", v)
	}
	v = newVault()
	cleanupRefs(v, "identities", "i1")
	if v.Hosts[0].IdentityID != "" || v.Groups[1].IdentityID != "" {
		t.Fatalf("identities cleanup: %+v", v)
	}
	cleanupRefs(newVault(), "unknown", "x") // must not panic

	v = newVault()
	if err := prepGroup(v, &store.Group{Label: " "}); err == nil {
		t.Fatal("a group needs a label")
	}
	if err := prepGroup(v, &store.Group{Meta: store.Meta{ID: "new"}, Label: "ok", ParentID: "leaf"}); err != nil {
		t.Fatalf("valid nesting: %v", err)
	}
	if err := prepGroup(v, &store.Group{Meta: store.Meta{ID: "root"}, Label: "root", ParentID: "leaf"}); err == nil {
		t.Fatal("a group cannot be nested under its own descendant")
	}
	if err := prepGroup(v, &store.Group{Meta: store.Meta{ID: "mid"}, Label: "x", ParentID: "mid"}); err == nil {
		t.Fatal("a group cannot be its own parent")
	}
}

func TestSweepFailsAndExpireSessions(t *testing.T) {
	e := newTestServer(t, nil)
	s := e.srv
	now := time.Now()
	s.failMu.Lock()
	s.fails["old"] = &failState{last: now.Add(-2 * time.Hour), until: now.Add(-time.Hour)}
	s.fails["recent"] = &failState{last: now}
	s.fails["locked"] = &failState{last: now.Add(-2 * time.Hour), until: now.Add(time.Hour)}
	s.failMu.Unlock()
	s.sweepFails()
	s.failMu.Lock()
	_, oldLeft := s.fails["old"]
	_, recentLeft := s.fails["recent"]
	_, lockedLeft := s.fails["locked"]
	s.failMu.Unlock()
	if oldLeft || !recentLeft || !lockedLeft {
		t.Fatalf("sweepFails: old=%v recent=%v locked=%v", oldLeft, recentLeft, lockedLeft)
	}

	s.mu.Lock()
	s.sessions["expired"] = &session{userID: "u", expires: now.Add(-time.Minute), last: now}
	s.sessions["idle"] = &session{userID: "u", expires: now.Add(time.Hour), last: now.Add(-48 * time.Hour)}
	s.sessions["live"] = &session{userID: "u", expires: now.Add(time.Hour), last: now}
	s.mu.Unlock()
	s.expireSessions()
	s.mu.Lock()
	_, a := s.sessions["expired"]
	_, b := s.sessions["idle"]
	_, c := s.sessions["live"]
	s.mu.Unlock()
	if a || b || !c {
		t.Fatalf("expireSessions: expired=%v idle=%v live=%v", a, b, c)
	}
}

// TestRemoteHostFeatures drives the in-process SSH server: key export, group
// inheritance of credentials, and the remote SFTP rename, chmod and delete.
func TestRemoteHostFeatures(t *testing.T) {
	e := newEnv(t)
	host, port, _ := net.SplitHostPort(e.addr)
	p, _ := strconv.Atoi(port)

	// Credentials come from the group; the host has none of its own.
	var g store.Group
	if c := e.do("POST", "/api/groups", map[string]any{"label": "g", "username": "u", "password": "p", "port": p}, &g); c != 201 {
		t.Fatalf("create group: %d", c)
	}
	var h store.Host
	if c := e.do("POST", "/api/hosts", map[string]any{"label": "h", "address": host, "groupId": g.ID}, &h); c != 201 {
		t.Fatalf("create host: %d", c)
	}
	var r map[string]any
	if c := e.do("POST", "/api/exec", map[string]any{"hostId": h.ID, "script": "hi"}, &r); c != 409 {
		t.Fatalf("expected the host key prompt: %d %v", c, r)
	}
	fp := r["hostkey"].(map[string]any)["fingerprint"].(string)
	if c := e.do("POST", "/api/exec", map[string]any{"hostId": h.ID, "script": "hi", "accept": []string{fp}}, &r); c != 200 || r["output"] != "ran:hi" {
		t.Fatalf("exec with inherited credentials: %d %v", c, r)
	}

	// Generate a key and export its public half to the host.
	var k store.Key
	if c := e.do("POST", "/api/keys/generate", map[string]any{"label": "k", "type": "ed25519"}, &k); c != 201 {
		t.Fatalf("generate: %d", c)
	}
	if c := e.do("POST", "/api/keys/"+k.ID+"/export", map[string]any{"hostId": h.ID}, &r); c != 200 || r["ok"] != true {
		t.Fatalf("export: %d %v", c, r)
	}
	if c := e.do("POST", "/api/keys/missing/export", map[string]any{"hostId": h.ID}, &r); c != 404 {
		t.Fatalf("export of an unknown key must 404: %d", c)
	}
	if c := e.do("POST", "/api/keys/"+k.ID+"/export", map[string]any{"hostId": "nope"}, &r); c != 404 {
		t.Fatalf("export to an unknown host must 404: %d", c)
	}

	// Remote SFTP: rename, chmod and recursive delete go through remoteFS.
	var rs map[string]string
	if c := e.do("POST", "/api/sftp/open", map[string]any{"hostId": h.ID}, &rs); c != 200 {
		t.Fatalf("open remote: %d %v", c, rs)
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "d", "e"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "d", "e", "f.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	slash := filepath.ToSlash
	if c := e.do("POST", "/api/sftp/rename", map[string]any{"id": rs["id"], "path": slash(filepath.Join(dir, "d")), "name": "renamed"}, nil); c != 200 {
		t.Fatalf("remote rename: %d", c)
	}
	if _, err := os.Stat(filepath.Join(dir, "renamed", "e", "f.txt")); err != nil {
		t.Fatalf("renamed tree: %v", err)
	}
	if c := e.do("POST", "/api/sftp/chmod", map[string]any{"id": rs["id"], "path": slash(filepath.Join(dir, "renamed", "e", "f.txt")), "perm": 0o640}, nil); c != 200 {
		t.Fatalf("remote chmod: %d", c)
	}
	if c := e.do("POST", "/api/sftp/delete", map[string]any{"id": rs["id"], "paths": []string{slash(filepath.Join(dir, "renamed"))}}, nil); c != 200 {
		t.Fatalf("remote delete: %d", c)
	}
	if _, err := os.Stat(filepath.Join(dir, "renamed")); !os.IsNotExist(err) {
		t.Fatalf("remote tree not removed: %v", err)
	}
	if !strings.Contains(rs["sep"], "/") {
		t.Fatalf("remote separator: %q", rs["sep"])
	}
	e.do("POST", "/api/sftp/close", map[string]any{"id": rs["id"]}, nil)
}
