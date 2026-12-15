package app

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"testing"

	"golang.org/x/crypto/ssh"

	"termiyou/internal/store"
)

type countPrompter struct{ asked int }

func (p *countPrompter) ConfirmHostKey(*HostKeyInfo) bool { p.asked++; return true }
func (p *countPrompter) Password(string) (string, error)  { return "", nil }

// A known-host entry flagged Conflict (two devices trusted different keys)
// must not be trusted: the callback asks again, and accepting clears the flag.
func TestHostKeyCallbackConflictPrompts(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	fp := ssh.FingerprintSHA256(key)
	prov, err := store.NewFileProvider(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(context.Background(), prov.Vault("me@example.com"), "master")
	if err != nil {
		t.Fatal(err)
	}
	add := func(conflict bool) {
		if err := st.Update(func(v *store.Vault) error {
			v.KnownHosts = []store.KnownHost{{Host: "h:22", KeyType: key.Type(), Fingerprint: fp, Conflict: conflict}}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	a := &account{store: st}
	addr := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 22}

	add(false)
	p := &countPrompter{}
	if err := a.hostKeyCallback("lbl", p)("h:22", addr, key); err != nil || p.asked != 0 {
		t.Fatalf("trusted entry: err=%v asked=%d", err, p.asked)
	}

	add(true)
	if err := a.hostKeyCallback("lbl", p)("h:22", addr, key); err != nil || p.asked != 1 {
		t.Fatalf("conflicted entry must prompt: err=%v asked=%d", err, p.asked)
	}
	st.Read(func(v *store.Vault) {
		if len(v.KnownHosts) != 1 || v.KnownHosts[0].Conflict {
			t.Fatalf("accepting should leave one unflagged entry: %+v", v.KnownHosts)
		}
	})
	if err := a.hostKeyCallback("lbl", p)("h:22", addr, key); err != nil || p.asked != 1 {
		t.Fatalf("after accepting: err=%v asked=%d", err, p.asked)
	}
}
