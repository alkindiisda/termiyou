package store

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCCovFileProvider(t *testing.T) {
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "root")
	legacy := filepath.Join(t.TempDir(), "old", "vault.json")

	// Leftovers of interrupted writes must be removed on start.
	for _, f := range []string{
		filepath.Join(root, "users.json.tmp"),
		filepath.Join(root, "users", "a@example.com", "vault.json.tmp"),
		filepath.Join(root, "users", "a@example.com", "keys.json.tmp"),
		legacy + ".tmp",
	} {
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("plaintext"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	keep := filepath.Join(root, "users", "a@example.com", "other.tmp")
	if err := os.WriteFile(keep, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := NewFileProvider(root, legacy)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{
		filepath.Join(root, "users.json.tmp"),
		filepath.Join(root, "users", "a@example.com", "vault.json.tmp"),
		filepath.Join(root, "users", "a@example.com", "keys.json.tmp"),
		legacy + ".tmp",
	} {
		if _, err := os.Stat(f); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s was not removed: %v", f, err)
		}
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("unrelated temp file removed: %v", err)
	}
	if got := p.Describe(); got != "file:"+root {
		t.Errorf("Describe = %q", got)
	}
	if got := p.Legacy().Describe(); !strings.HasSuffix(got, "vault.json") {
		t.Errorf("legacy = %q", got)
	}
	if def, _ := NewFileProvider(t.TempDir(), ""); !strings.HasSuffix(def.LegacyPath, "vault.json") {
		t.Errorf("default legacy path %q", def.LegacyPath)
	}

	// An invalid account id never reaches the file system.
	for _, id := range []string{"../x", "A@Example.com", "a/b@example.com", "nobody", ""} {
		for name, b := range map[string]Backend{"vault": p.Vault(id), "keys": p.Keys(id)} {
			if _, err := b.Load(ctx); !errors.Is(err, ErrBadUserID) {
				t.Errorf("%s(%q).Load: %v", name, id, err)
			}
			if err := b.Save(ctx, []byte("x")); !errors.Is(err, ErrBadUserID) {
				t.Errorf("%s(%q).Save: %v", name, id, err)
			}
			if b.Describe() != "invalid" {
				t.Errorf("%s(%q).Describe = %q", name, id, b.Describe())
			}
		}
		if err := p.RemoveUser(ctx, id); !errors.Is(err, ErrBadUserID) {
			t.Errorf("RemoveUser(%q): %v", id, err)
		}
	}
	if err := (badBackend{}).Delete(ctx); !errors.Is(err, ErrBadUserID) {
		t.Errorf("badBackend.Delete: %v", err)
	}
	if err := validUserID("a..b@example.com"); !errors.Is(err, ErrBadUserID) {
		t.Errorf("dot-dot id: %v", err)
	}

	// Remove a real account folder.
	if err := p.Vault("a@example.com").Save(ctx, []byte("v")); err != nil {
		t.Fatal(err)
	}
	if err := p.RemoveUser(ctx, "a@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Vault("a@example.com").Load(ctx); !errors.Is(err, ErrNotFound) {
		t.Errorf("vault after RemoveUser: %v", err)
	}

	// RetireLegacy: missing is fine, existing is renamed.
	if err := p.RetireLegacy(ctx); err != nil {
		t.Errorf("retire missing: %v", err)
	}
	if err := p.Legacy().Save(ctx, []byte("old")); err != nil {
		t.Fatal(err)
	}
	if err := p.RetireLegacy(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(legacy + ".migrated"); err != nil {
		t.Errorf("legacy not renamed: %v", err)
	}
	broken := &FileProvider{Root: root, LegacyPath: filepath.Join(root, "bad\x00name")}
	if err := broken.RetireLegacy(ctx); err == nil {
		t.Error("retire with an invalid path")
	}

	// The root cannot be created below a file.
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewFileProvider(filepath.Join(blocker, "root"), ""); err == nil {
		t.Error("NewFileProvider below a file")
	}
}

func ccovListXML(keys ...string) string {
	var sb strings.Builder
	sb.WriteString("<ListBucketResult>")
	for _, k := range keys {
		sb.WriteString("<Contents><Key>" + k + "</Key></Contents>")
	}
	sb.WriteString("</ListBucketResult>")
	return sb.String()
}

func ccovS3Prov(rt ccovRT, prefix string) *S3Provider {
	b := ccovS3(rt)
	return &S3Provider{Base: *b, Prefix: prefix, LegacyKey: "old/vault.json"}
}

func TestCCovS3ProviderBasics(t *testing.T) {
	ctx := context.Background()
	var reqs []string
	p := ccovS3Prov(func(r *http.Request) (*http.Response, error) {
		reqs = append(reqs, r.Method+" "+r.URL.Path)
		return ccovResp(204, ""), nil
	}, "/folder")
	if got := p.prefix(); got != "folder/" {
		t.Errorf("prefix = %q", got)
	}
	if got := (&S3Provider{}).prefix(); got != "" {
		t.Errorf("empty prefix = %q", got)
	}
	if got := p.Describe(); got != "s3://bkt/folder/" {
		t.Errorf("Describe = %q", got)
	}
	if got := p.Index().Describe(); got != "s3://bkt/folder/users.json" {
		t.Errorf("index = %q", got)
	}
	if got := p.Vault("a@example.com").Describe(); got != "s3://bkt/folder/users/a@example.com/vault.json" {
		t.Errorf("vault = %q", got)
	}
	if got := p.Keys("a@example.com").Describe(); got != "s3://bkt/folder/users/a@example.com/keys.json" {
		t.Errorf("keys = %q", got)
	}
	if got := p.Legacy().Describe(); got != "s3://bkt/old/vault.json" {
		t.Errorf("legacy = %q", got)
	}
	for _, bad := range []string{"../a", "nobody"} {
		if _, err := p.Vault(bad).Load(ctx); !errors.Is(err, ErrBadUserID) {
			t.Errorf("vault %q: %v", bad, err)
		}
		if _, err := p.Keys(bad).Load(ctx); !errors.Is(err, ErrBadUserID) {
			t.Errorf("keys %q: %v", bad, err)
		}
	}
	if err := p.RetireLegacy(ctx); err != nil || len(reqs) != 1 || reqs[0] != "DELETE /bkt/old/vault.json" {
		t.Errorf("RetireLegacy: %v %v", err, reqs)
	}
	if p.Base.Caps == nil {
		t.Error("backends share one Caps")
	}
}

func TestCCovS3ProviderRecordings(t *testing.T) {
	ctx := context.Background()
	id := strings.Repeat("0f", 16)
	pre := "folder/users/a@example.com/recordings/"
	p := ccovS3Prov(func(r *http.Request) (*http.Response, error) {
		return ccovResp(200, ccovListXML(
			pre+id+".cast",
			pre+"short.cast",
			pre+id+".txt",
			"elsewhere/"+id+".cast",
		)), nil
	}, "folder")
	ids, err := p.ListRecordings(ctx, "a@example.com")
	if err != nil || len(ids) != 1 || ids[0] != id {
		t.Fatalf("ids = %v err = %v", ids, err)
	}
	if _, err := p.ListRecordings(ctx, "../x"); !errors.Is(err, ErrBadUserID) {
		t.Errorf("bad email: %v", err)
	}
	failing := ccovS3Prov(ccovStatus(500, "boom"), "folder")
	if _, err := failing.ListRecordings(ctx, "a@example.com"); err == nil {
		t.Error("list failure")
	}
	if got := p.RecordingObject("a@example.com", id).(*S3Backend).ContentType; got != "application/octet-stream" {
		t.Errorf("content type = %q", got)
	}
}

func TestCCovS3ProviderRemoveUser(t *testing.T) {
	ctx := context.Background()
	pre := "folder/users/a@example.com/"
	var mu sync.Mutex
	var deleted []string
	rt := func(failDelete bool) ccovRT {
		return func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodDelete {
				if failDelete {
					return ccovResp(500, "no"), nil
				}
				mu.Lock()
				deleted = append(deleted, strings.TrimPrefix(r.URL.Path, "/bkt/"))
				mu.Unlock()
				return ccovResp(204, ""), nil
			}
			return ccovResp(200, ccovListXML(pre+"vault.json", "stray/key", pre+"keys.json")), nil
		}
	}
	p := ccovS3Prov(rt(false), "folder")
	if err := p.RemoveUser(ctx, "a@example.com"); err != nil {
		t.Fatal(err)
	}
	if strings.Join(deleted, ",") != pre+"vault.json,"+pre+"keys.json" {
		t.Errorf("deleted %v", deleted)
	}
	if err := p.RemoveUser(ctx, "../x"); !errors.Is(err, ErrBadUserID) {
		t.Errorf("bad id: %v", err)
	}
	if err := ccovS3Prov(rt(true), "folder").RemoveUser(ctx, "a@example.com"); err == nil {
		t.Error("delete failure")
	}
	if err := ccovS3Prov(ccovStatus(500, ""), "folder").RemoveUser(ctx, "a@example.com"); err == nil {
		t.Error("list failure")
	}
}

func ccovIndex(t *testing.T, b Backend) *Index {
	t.Helper()
	ix, err := OpenIndex(context.Background(), b)
	if err != nil {
		t.Fatal(err)
	}
	return ix
}

func TestCCovIndexOpenErrors(t *testing.T) {
	ctx := context.Background()
	if _, err := OpenIndex(ctx, &ccovMem{loadErr: errCCov}); !errors.Is(err, errCCov) {
		t.Errorf("versioned load error: %v", err)
	}
	if _, err := OpenIndex(ctx, ccovPlain{&ccovMem{loadErr: errCCov}}); !errors.Is(err, errCCov) {
		t.Errorf("plain load error: %v", err)
	}
	m := &ccovMem{}
	m.put([]byte("{"))
	if _, err := OpenIndex(ctx, m); err == nil || !strings.Contains(err.Error(), "parse users") {
		t.Errorf("garbage: %v", err)
	}
	// An index file with stale temp: FileBackend cleans it up on open.
	fb := &FileBackend{Path: filepath.Join(t.TempDir(), "users.json")}
	if err := os.WriteFile(fb.Path+".tmp", []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	ccovIndex(t, fb)
	if _, err := os.Stat(fb.Path + ".tmp"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stale temp file kept: %v", err)
	}
}

func TestCCovIndexPlainBackend(t *testing.T) {
	ctx := context.Background()
	m := &ccovMem{}
	ix := ccovIndex(t, ccovPlain{m})
	if err := ix.Refresh(ctx); err != nil {
		t.Errorf("refresh on a plain backend: %v", err)
	}
	u, err := ix.Create("a@example.com", RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	m.saveErr = errCCov
	if _, err := ix.Create("b@example.com", RoleUser); !errors.Is(err, errCCov) {
		t.Errorf("save error: %v", err)
	}
	if ix.Count() != 1 {
		t.Errorf("failed create changed the list: %d", ix.Count())
	}
	m.saveErr = nil
	if got, ok := ix.ByID(u.ID); !ok || got.Email != "a@example.com" {
		t.Errorf("ByID: %+v %v", got, ok)
	}
	if _, ok := ix.ByID("nope"); ok {
		t.Error("ByID of an unknown id")
	}
	if _, ok := ix.ByEmail(" A@EXAMPLE.com "); !ok {
		t.Error("ByEmail is case insensitive")
	}
}

func TestCCovIndexVersionedErrors(t *testing.T) {
	ctx := context.Background()
	m := &ccovMem{}
	ix := ccovIndex(t, m)
	admin, err := ix.Create("a@example.com", RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	// Validation.
	if _, err := ix.Create("not an email", RoleUser); err == nil {
		t.Error("bad email")
	}
	if _, err := ix.Create("b@example.com", "root"); !errors.Is(err, ErrBadRole) {
		t.Errorf("bad role: %v", err)
	}
	if _, err := ix.Create("A@example.com", RoleUser); !errors.Is(err, ErrUserExists) {
		t.Errorf("duplicate: %v", err)
	}
	// Conflicts are retried, then reported.
	m.saveErr = ErrConflict
	if _, err := ix.Create("b@example.com", RoleUser); !errors.Is(err, ErrConflict) {
		t.Errorf("persistent conflict: %v", err)
	}
	m.saveErr = nil
	// Refresh problems surface from Refresh and from mutations.
	m.loadErr = errCCov
	if err := ix.Refresh(ctx); !errors.Is(err, errCCov) {
		t.Errorf("refresh: %v", err)
	}
	if _, err := ix.Create("b@example.com", RoleUser); !errors.Is(err, errCCov) {
		t.Errorf("mutation after refresh error: %v", err)
	}
	m.loadErr = nil
	// Last admin protections and unknown ids.
	if err := ix.SetDisabled(admin.ID, true); err == nil || !strings.Contains(err.Error(), "last admin") {
		t.Errorf("disable last admin: %v", err)
	}
	if err := ix.Delete(admin.ID); err == nil || !strings.Contains(err.Error(), "last admin") {
		t.Errorf("delete last admin: %v", err)
	}
	if err := ix.SetDisabled("nope", true); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("SetDisabled unknown: %v", err)
	}
	if err := ix.Delete("nope"); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("Delete unknown: %v", err)
	}
	if err := ix.Rollback("nope"); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("Rollback unknown: %v", err)
	}
	if ix.AdminCount() != 1 {
		t.Errorf("AdminCount = %d", ix.AdminCount())
	}
	// Rollback removes even the only admin.
	if err := ix.Rollback(admin.ID); err != nil || ix.Count() != 0 {
		t.Errorf("Rollback: %v count %d", err, ix.Count())
	}
	// With a second admin the first can be disabled and deleted.
	a, _ := ix.Create("a@example.com", RoleAdmin)
	b, _ := ix.Create("b@example.com", RoleAdmin)
	if err := ix.SetDisabled(a.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := ix.SetDisabled(a.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := ix.Delete(b.ID); err != nil {
		t.Fatal(err)
	}
	if got := ix.List(); len(got) != 1 || got[0].ID != a.ID {
		t.Errorf("List = %+v", got)
	}
}

func TestCCovValidateKey(t *testing.T) {
	if err := ValidateKey("short"); !errors.Is(err, ErrKeyTooShort) {
		t.Errorf("short: %v", err)
	}
	if err := ValidateKey(strings.Repeat("a", maxKeyBytes+1)); !errors.Is(err, ErrKeyTooLong) {
		t.Errorf("long: %v", err)
	}
	if err := ValidateKey(strings.Repeat("é", MinKeyLen)); err != nil {
		t.Errorf("multi-byte key counted in runes: %v", err)
	}
}

func TestCCovCloneAndMerge(t *testing.T) {
	if got := CloneVault(nil); got == nil || got.Version != 1 {
		t.Errorf("CloneVault(nil) = %+v", got)
	}
	if got := Merge(nil, nil); got == nil || len(got.Hosts) != 0 {
		t.Errorf("Merge(nil, nil) = %+v", got)
	}
	v := NewVault()
	v.Hosts = []Host{{Meta: meta("h", 0), Label: "x"}}
	if got := Merge(nil, v); len(got.Hosts) != 1 || &got.Hosts[0] == &v.Hosts[0] {
		t.Errorf("Merge(nil, v) must be a copy: %+v", got.Hosts)
	}
	if got := Merge(v, nil); len(got.Hosts) != 1 {
		t.Errorf("Merge(v, nil) = %+v", got.Hosts)
	}
}

func TestCCovMergeDetails(t *testing.T) {
	l, r := NewVault(), NewVault()
	// Shares with different ids and the same token hash are one share; the
	// remote one is newer and refers to a host that was merged away.
	l.Hosts = []Host{{Meta: meta("hl", 0), Label: "web", Address: "web.example.com", Username: "root"}}
	r.Hosts = []Host{{Meta: meta("hr", 0), Label: "web", Address: "WEB.example.com", Port: 22, Username: "root"}}
	l.Shares = []Share{{Meta: meta("sl", 0), HostID: "hl", TokenHash: "abc"}}
	r.Shares = []Share{{Meta: meta("sr", time.Hour), HostID: "hr", TokenHash: " abc "}}
	// Hosts without an address are only matched by id.
	l.Hosts = append(l.Hosts, Host{Meta: meta("n1", 0), Label: "no address"})
	r.Hosts = append(r.Hosts, Host{Meta: meta("n2", 0), Label: "no address either"})
	// Known hosts without a host or fingerprint are only matched by id.
	l.KnownHosts = []KnownHost{{Meta: meta("kl", 0), Host: "h", KeyType: "ssh-ed25519"}}
	r.KnownHosts = []KnownHost{{Meta: meta("kr", 0), Host: "h", KeyType: "ssh-ed25519"}}
	// A newer remote entry keeps the earlier creation time of the local one.
	earlier := t0.Add(-48 * time.Hour)
	l.Snippets = []Snippet{{Meta: Meta{ID: "s", CreatedAt: earlier, UpdatedAt: t0}, Label: "x"}}
	r.Snippets = []Snippet{{Meta: Meta{ID: "s", CreatedAt: t0, UpdatedAt: t0.Add(time.Hour)}, Label: "y"}}
	// A newer remote entry without any creation time keeps the local one.
	l.Groups = []Group{{Meta: Meta{ID: "g", CreatedAt: earlier, UpdatedAt: t0}, Label: "g"}}
	r.Groups = []Group{{Meta: Meta{ID: "g", UpdatedAt: t0.Add(time.Hour)}, Label: "g2"}}
	// Command history: higher count and later use win, remapped host ids join.
	l.Commands = []CommandEntry{{Command: "ls", HostID: "hl", Count: 1, LastUsed: t0}}
	r.Commands = []CommandEntry{{Command: "ls", HostID: "hr", Count: 5, LastUsed: t0.Add(time.Hour)}}
	r.Version = 7
	r.Workspace.SFTP = []WorkspaceSFTPPane{{HostID: "hr", Path: "/"}}

	out := Merge(l, r)
	if out.Version != 7 {
		t.Errorf("version = %d", out.Version)
	}
	if len(out.Hosts) != 3 {
		t.Errorf("hosts = %d, want 3 (one merged, two without address)", len(out.Hosts))
	}
	if len(out.Shares) != 1 || out.Shares[0].HostID != "hl" || out.Shares[0].ID != "sl" {
		t.Errorf("shares = %+v", out.Shares)
	}
	if len(out.KnownHosts) != 2 {
		t.Errorf("known hosts = %d", len(out.KnownHosts))
	}
	if got := out.Snippets[0]; got.Label != "y" || !got.CreatedAt.Equal(earlier) {
		t.Errorf("snippet = %+v", got)
	}
	if got := out.Groups[0]; got.Label != "g2" || !got.CreatedAt.Equal(earlier) {
		t.Errorf("group = %+v", got)
	}
	if len(out.Commands) != 1 || out.Commands[0].Count != 5 || !out.Commands[0].LastUsed.Equal(t0.Add(time.Hour)) {
		t.Errorf("commands = %+v", out.Commands)
	}
	if len(out.Workspace.SFTP) != 1 {
		t.Errorf("workspace = %+v", out.Workspace)
	}
}

func TestCCovMergeTrimsCommands(t *testing.T) {
	l, r := NewVault(), NewVault()
	for i := 0; i < MaxCommands; i++ {
		l.Commands = append(l.Commands, CommandEntry{Command: "l" + strconv.Itoa(i), LastUsed: t0.Add(time.Duration(i) * time.Second)})
	}
	r.Commands = []CommandEntry{
		{Command: "newest", LastUsed: t0.Add(24 * time.Hour)},
		{Command: "oldest", LastUsed: t0.Add(-24 * time.Hour)},
	}
	out := Merge(l, r)
	if len(out.Commands) != MaxCommands {
		t.Fatalf("commands = %d", len(out.Commands))
	}
	if out.Commands[0].Command != "newest" {
		t.Errorf("first = %q", out.Commands[0].Command)
	}
	for _, c := range out.Commands {
		if c.Command == "oldest" {
			t.Error("oldest command must be dropped")
		}
	}
}

func TestCCovApplyRemap(t *testing.T) {
	v := NewVault()
	v.Hosts = []Host{{Meta: meta("h", 0), KeyID: "old", IdentityID: "old", GroupID: "old", JumpHostID: "old", StartupSnippetID: "old"}}
	v.Groups = []Group{{Meta: meta("g", 0), ParentID: "old", KeyID: "old", IdentityID: "old"}}
	v.Identities = []Identity{{Meta: meta("i", 0), KeyID: "old"}}
	v.Forwards = []Forward{{Meta: meta("f", 0), HostID: "old"}}
	v.Shares = []Share{{Meta: meta("s", 0), HostID: "old"}}
	v.History = []HistoryEntry{{Meta: meta("hi", 0), HostID: "old"}}
	v.Commands = []CommandEntry{{Command: "c", HostID: "old"}}
	applyRemap(v, nil)
	if v.Hosts[0].KeyID != "old" {
		t.Fatal("an empty remap changes nothing")
	}
	applyRemap(v, map[string]string{"old": "new"})
	h := v.Hosts[0]
	for name, got := range map[string]string{
		"host key": h.KeyID, "host identity": h.IdentityID, "host group": h.GroupID, "host jump": h.JumpHostID,
		"host snippet": h.StartupSnippetID, "group parent": v.Groups[0].ParentID, "group key": v.Groups[0].KeyID,
		"group identity": v.Groups[0].IdentityID, "identity key": v.Identities[0].KeyID,
		"forward": v.Forwards[0].HostID, "share": v.Shares[0].HostID, "history": v.History[0].HostID,
		"command": v.Commands[0].HostID,
	} {
		if got != "new" {
			t.Errorf("%s = %q", name, got)
		}
	}
}

func TestCCovNormalizeFillsDefaults(t *testing.T) {
	v := &Vault{}
	v.normalize()
	d := DefaultSettings()
	if v.Version != 1 || v.Settings.AppTheme != d.AppTheme || v.Settings.TermTheme != d.TermTheme ||
		v.Settings.FontSize != d.FontSize || v.Settings.FontFamily != d.FontFamily ||
		v.Settings.CursorStyle != d.CursorStyle || v.Settings.Scrollback != d.Scrollback {
		t.Errorf("normalize defaults = %+v", v.Settings)
	}
	if v.Workspace.Tabs == nil || v.Workspace.SFTP == nil || v.Shares == nil {
		t.Error("normalize must replace nil lists")
	}
	if id := NewID(); len(id) != 32 {
		t.Errorf("NewID = %q", id)
	}
}
