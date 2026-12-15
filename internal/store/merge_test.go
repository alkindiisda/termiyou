package store

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

var t0 = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

func meta(id string, age time.Duration) Meta {
	return Meta{ID: id, CreatedAt: t0, UpdatedAt: t0.Add(age)}
}

func vaultJSON(t *testing.T, v *Vault) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestMergeSameIDNewerWins(t *testing.T) {
	l := NewVault()
	l.Hosts = []Host{{Meta: meta("h1", time.Hour), Label: "local-new", Address: "a", Port: 22, Username: "u"}}
	r := NewVault()
	r.Hosts = []Host{{Meta: meta("h1", 0), Label: "remote-old", Address: "a", Port: 22, Username: "u"}}
	if got := Merge(l, r).Hosts[0].Label; got != "local-new" {
		t.Fatalf("local newer should win, got %q", got)
	}
	l.Hosts[0].UpdatedAt = t0.Add(-time.Hour)
	if got := Merge(l, r).Hosts[0].Label; got != "remote-old" {
		t.Fatalf("remote newer should win, got %q", got)
	}
	// A tie keeps the local entry.
	l.Hosts[0].UpdatedAt = t0
	if got := Merge(l, r).Hosts[0].Label; got != "local-new" {
		t.Fatalf("tie should keep local, got %q", got)
	}
}

func TestMergeNaturalKeys(t *testing.T) {
	l := NewVault()
	l.Keys = []Key{{Meta: meta("k1", 0), Label: "mine", Fingerprint: "SHA256:aaa"}}
	l.Identities = []Identity{{Meta: meta("i1", 0), Label: "Deploy"}}
	l.Snippets = []Snippet{{Meta: meta("s1", 0), Label: "Restart"}}
	l.Groups = []Group{{Meta: meta("g1", 0), Label: "Prod"}}
	l.Forwards = []Forward{{Meta: meta("f1", 0), Label: "db"}}
	l.Hosts = []Host{{Meta: meta("h1", 0), Label: "web", Address: "Web.Example.com", Port: 22, Username: "root", KeyID: "k1"}}

	r := NewVault()
	r.Keys = []Key{{Meta: meta("k9", time.Hour), Label: "renamed", Fingerprint: "SHA256:aaa"}}
	r.Identities = []Identity{{Meta: meta("i9", 0), Label: "deploy"}}
	r.Snippets = []Snippet{{Meta: meta("s9", 0), Label: "restart"}}
	r.Groups = []Group{{Meta: meta("g9", 0), Label: "prod"}}
	r.Forwards = []Forward{{Meta: meta("f9", time.Hour), Label: "DB", HostID: "h9"}}
	// Same host by address, port 0 meaning 22, and user; it uses the remote key id.
	r.Hosts = []Host{
		{Meta: meta("h9", time.Hour), Label: "web-remote", Address: "web.example.com", Port: 0, Username: "root", KeyID: "k9"},
		{Meta: meta("h8", 0), Label: "other-port", Address: "web.example.com", Port: 2222, Username: "root"},
	}

	m := Merge(l, r)
	if len(m.Keys) != 1 || len(m.Identities) != 1 || len(m.Snippets) != 1 || len(m.Groups) != 1 || len(m.Forwards) != 1 {
		t.Fatalf("natural keys should collapse duplicates: %s", vaultJSON(t, m))
	}
	if m.Keys[0].ID != "k1" || m.Keys[0].Label != "renamed" {
		t.Fatalf("newer content under the local id expected, got %+v", m.Keys[0])
	}
	if len(m.Hosts) != 2 {
		t.Fatalf("different port is a different host, got %d hosts", len(m.Hosts))
	}
	if m.Hosts[0].ID != "h1" || m.Hosts[0].Label != "web-remote" || m.Hosts[0].KeyID != "k1" {
		t.Fatalf("host id kept and key reference rewritten, got %+v", m.Hosts[0])
	}
	if m.Forwards[0].HostID != "h1" {
		t.Fatalf("forward should follow the merged host, got %q", m.Forwards[0].HostID)
	}
}

func TestMergeKnownHostConflict(t *testing.T) {
	l := NewVault()
	l.KnownHosts = []KnownHost{
		{Meta: meta("a", 0), Host: "h:22", KeyType: "ssh-ed25519", Fingerprint: "SHA256:one"},
		{Meta: meta("c", 0), Host: "other:22", KeyType: "ssh-ed25519", Fingerprint: "SHA256:x"},
	}
	r := NewVault()
	r.KnownHosts = []KnownHost{
		{Meta: meta("b", 0), Host: "h:22", KeyType: "ssh-ed25519", Fingerprint: "SHA256:two"},
		{Meta: meta("d", 0), Host: "h:22", KeyType: "ssh-rsa", Fingerprint: "SHA256:rsa"},
		{Meta: meta("e", 0), Host: "other:22", KeyType: "ssh-ed25519", Fingerprint: "SHA256:x"},
	}
	m := Merge(l, r)
	if len(m.KnownHosts) != 4 {
		t.Fatalf("want 4 known hosts, got %d", len(m.KnownHosts))
	}
	for _, k := range m.KnownHosts {
		want := k.Host == "h:22" && k.KeyType == "ssh-ed25519"
		if k.Conflict != want {
			t.Fatalf("%s %s conflict=%v want %v", k.Host, k.KeyType, k.Conflict, want)
		}
	}
}

func TestMergeCommandsAndHistory(t *testing.T) {
	l := NewVault()
	l.Hosts = []Host{{Meta: meta("h1", 0), Address: "a", Port: 22, Username: "u"}}
	l.Commands = []CommandEntry{{Command: "ls", HostID: "h1", Count: 5, LastUsed: t0}}
	l.History = []HistoryEntry{{Meta: meta("x2", 0), StartedAt: t0.Add(2 * time.Hour)}}
	r := NewVault()
	r.Hosts = []Host{{Meta: meta("h9", 0), Address: "a", Port: 22, Username: "u"}}
	r.Commands = []CommandEntry{
		{Command: "ls", HostID: "h9", Count: 3, LastUsed: t0.Add(time.Hour)},
		{Command: "pwd", HostID: "h9", Count: 1, LastUsed: t0},
	}
	r.History = []HistoryEntry{{Meta: meta("x1", 0), HostID: "h9", StartedAt: t0.Add(time.Hour)}}
	m := Merge(l, r)
	if len(m.Commands) != 2 {
		t.Fatalf("want 2 commands, got %+v", m.Commands)
	}
	if c := m.Commands[0]; c.Count != 5 || !c.LastUsed.Equal(t0.Add(time.Hour)) || c.HostID != "h1" {
		t.Fatalf("counts and last-used should merge, got %+v", c)
	}
	if m.Commands[1].HostID != "h1" {
		t.Fatalf("command host should be rewritten, got %+v", m.Commands[1])
	}
	if len(m.History) != 2 || m.History[0].ID != "x1" || m.History[0].HostID != "h1" {
		t.Fatalf("history combined in time order, got %+v", m.History)
	}
}

func TestMergeSettingsAndWorkspaceFromRemote(t *testing.T) {
	l := NewVault()
	l.Settings.FontSize = 20
	l.Workspace.Tabs = []WorkspaceTab{{HostID: "h1"}}
	r := NewVault()
	r.Settings.FontSize = 11
	m := Merge(l, r)
	if m.Settings.FontSize != 11 {
		t.Fatalf("settings should come from remote, got %d", m.Settings.FontSize)
	}
	if len(m.Workspace.Tabs) != 1 {
		t.Fatal("local workspace should be kept when remote has none")
	}
	r.Workspace.Tabs = []WorkspaceTab{{HostID: "h2"}, {HostID: "h3"}}
	m = Merge(l, r)
	if len(m.Workspace.Tabs) != 2 || m.Workspace.Tabs[0].HostID != "h2" {
		t.Fatalf("remote workspace should win, got %+v", m.Workspace.Tabs)
	}
}

func TestMergeNeverDeletesIdempotentAndPure(t *testing.T) {
	l := NewVault()
	l.Hosts = []Host{
		{Meta: meta("h1", 0), Label: "a", Address: "a", Port: 22, Username: "u", Tags: []string{"x"}},
		{Meta: meta("h2", 0), Label: "only-local", Address: "b", Port: 22, Username: "u"},
	}
	l.Keys = []Key{{Meta: meta("k1", 0), Fingerprint: "SHA256:aaa"}}
	r := NewVault()
	r.Hosts = []Host{
		{Meta: meta("h7", time.Hour), Label: "a2", Address: "a", Port: 22, Username: "u", KeyID: "k7"},
		{Meta: meta("h8", 0), Label: "only-remote", Address: "c", Port: 22, Username: "u"},
	}
	r.Keys = []Key{{Meta: meta("k7", 0), Fingerprint: "SHA256:aaa"}, {Meta: meta("k8", 0), Fingerprint: "SHA256:bbb"}}
	before, beforeR := vaultJSON(t, l), vaultJSON(t, r)

	m := Merge(l, r)
	if vaultJSON(t, l) != before || vaultJSON(t, r) != beforeR {
		t.Fatal("Merge changed its inputs")
	}
	labels := map[string]bool{}
	for _, h := range m.Hosts {
		labels[h.Label] = true
	}
	for _, want := range []string{"a2", "only-local", "only-remote"} {
		if !labels[want] {
			t.Fatalf("missing host %q in %v", want, labels)
		}
	}
	if len(m.Keys) != 2 {
		t.Fatalf("want 2 keys, got %d", len(m.Keys))
	}
	// Same remote again, and the other direction applied twice, change nothing.
	again := Merge(m, r)
	if !reflect.DeepEqual(again, m) {
		t.Fatalf("merge is not idempotent:\n%s\n%s", vaultJSON(t, m), vaultJSON(t, again))
	}
	if !reflect.DeepEqual(Merge(again, m), m) {
		t.Fatal("merging the result with itself changed it")
	}
}

func TestMergeNil(t *testing.T) {
	v := NewVault()
	v.Hosts = []Host{{Meta: meta("h1", 0), Address: "a"}}
	if got := Merge(v, nil); len(got.Hosts) != 1 {
		t.Fatal("nil remote must keep local")
	}
	if got := Merge(nil, v); len(got.Hosts) != 1 {
		t.Fatal("nil local must give remote")
	}
}
