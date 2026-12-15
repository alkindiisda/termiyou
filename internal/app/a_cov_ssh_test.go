package app

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"termiyou/internal/store"
)

func TestACovResolve(t *testing.T) {
	e := newEnv(t)
	a := e.account(adminName)

	var key, badKey store.Key
	pemStr, err := generateKey("ed25519", 0, "c", "")
	if err != nil {
		t.Fatal(err)
	}
	if c := e.do("POST", "/api/keys", map[string]any{"privateKey": pemStr}, &key); c != 201 {
		t.Fatalf("create key: %d", c)
	}
	if key.Label != "ssh-ed25519 key" {
		t.Fatalf("default key label: %q", key.Label)
	}
	// Store a key the vault would normally refuse, to reach the parse error.
	_ = a.store.Update(func(v *store.Vault) error {
		badKey = store.Key{Meta: store.Meta{ID: "badkey"}, Label: "broken", PrivateKey: "garbage"}
		v.Keys = append(v.Keys, badKey)
		return nil
	})

	var parent, child store.Group
	e.do("POST", "/api/groups", map[string]any{"label": "p", "username": "gu", "password": "gp", "port": 2200, "keyId": key.ID}, &parent)
	e.do("POST", "/api/groups", map[string]any{"label": "c", "parentId": parent.ID}, &child)
	var ident store.Identity
	e.do("POST", "/api/identities", map[string]any{"label": "i", "username": "iu", "password": "ip", "keyId": key.ID}, &ident)

	// Values come from the group chain.
	ep, err := a.resolve(store.Host{Address: " example.org ", GroupID: child.ID, KeepAlive: 0})
	if err != nil {
		t.Fatal(err)
	}
	if ep.user != "gu" || ep.password != "gp" || ep.addr != "example.org:2200" || ep.signer == nil {
		t.Fatalf("group chain: %+v", ep)
	}
	// An identity overrides user, password and key.
	ep, err = a.resolve(store.Host{Address: "h", IdentityID: ident.ID, Username: ""})
	if err != nil || ep.user != "iu" || ep.password != "ip" || ep.addr != "h:22" || ep.signer == nil {
		t.Fatalf("identity: %+v %v", ep, err)
	}
	// A group identity is used when the host sets no credentials of its own.
	var g3 store.Group
	e.do("POST", "/api/groups", map[string]any{"label": "g3", "identityId": ident.ID}, &g3)
	ep, err = a.resolve(store.Host{Address: "h", GroupID: g3.ID})
	if err != nil || ep.user != "iu" {
		t.Fatalf("group identity: %+v %v", ep, err)
	}
	// An unknown group ends the walk.
	if _, err := a.resolve(store.Host{Address: "h", GroupID: "nope"}); err == nil || !strings.Contains(err.Error(), "username is required") {
		t.Fatalf("unknown group: %v", err)
	}
	if _, err := a.resolve(store.Host{Address: "h", Username: "u", KeyID: "gone"}); err == nil || !strings.Contains(err.Error(), "no longer exists") {
		t.Fatalf("missing key: %v", err)
	}
	if _, err := a.resolve(store.Host{Address: "h", Username: "u", KeyID: "badkey"}); err == nil || !strings.Contains(err.Error(), `key "broken"`) {
		t.Fatalf("broken key: %v", err)
	}
	if _, err := parseSigner("  ", ""); err == nil {
		t.Fatal("an empty key must be refused")
	}
	// The vault-wide keep-alive applies when the host has none.
	_ = a.store.Update(func(v *store.Vault) error { v.Settings.KeepAlive = 7; return nil })
	ep, _ = a.resolve(store.Host{Address: "h", Username: "u"})
	if ep.keepAlive != 7 {
		t.Fatalf("keepalive: %d", ep.keepAlive)
	}
	ep, _ = a.resolve(store.Host{Address: "h", Username: "u", KeepAlive: 3})
	if ep.keepAlive != 3 {
		t.Fatalf("host keepalive: %d", ep.keepAlive)
	}
}

func TestACovDialErrors(t *testing.T) {
	e := newEnv(t)
	a := e.account(adminName)
	p := &acovPrompter{accept: true, pw: "p"}

	if _, err := a.dialDepth(store.Host{Address: "x", Username: "u"}, p, 6); err == nil || !strings.Contains(err.Error(), "too deep") {
		t.Fatalf("depth: %v", err)
	}
	if _, err := a.dial(store.Host{Address: "  "}, p); err == nil || !strings.Contains(err.Error(), "address is empty") {
		t.Fatalf("empty address: %v", err)
	}
	if _, err := a.dial(store.Host{Address: "x"}, p); err == nil || !strings.Contains(err.Error(), "username is required") {
		t.Fatalf("no user: %v", err)
	}
	// Nothing listens here.
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	dead := ln.Addr().String()
	ln.Close()
	h := acovHost(t, e, dead, nil)
	if _, err := a.dial(h, p); err == nil {
		t.Fatal("expected a connection error")
	}
	// Jump host that does not exist.
	h2 := h
	h2.JumpHostID = "missing"
	if _, err := a.dial(h2, p); err == nil || !strings.Contains(err.Error(), "jump host not found") {
		t.Fatalf("missing jump: %v", err)
	}
	// Jump host that cannot be reached.
	h3 := acovHost(t, e, e.addr, func(x *store.Host) { x.JumpHostID = h.ID; x.Label = "behind" })
	_, err := a.dial(h3, p)
	if err == nil || !strings.Contains(err.Error(), "jump host "+h.Label) {
		t.Fatalf("unreachable jump: %v", err)
	}
	// The jump works but the target refuses the connection.
	good := acovHost(t, e, e.addr, func(x *store.Host) { x.Label = "good" })
	target := acovHost(t, e, dead, func(x *store.Host) { x.Label = "target"; x.JumpHostID = good.ID })
	if _, err := a.dial(target, p); err == nil || !strings.Contains(err.Error(), "via good") {
		t.Fatalf("refused via jump: %v", err)
	}
	// The jump accepts the connection but the target rejects the login.
	badPw := acovHost(t, e, e.addr, func(x *store.Host) { x.Label = "badpw"; x.Password = "wrong"; x.JumpHostID = good.ID })
	if _, err := a.dial(badPw, &acovPrompter{accept: true, pwErr: net.ErrClosed}); err == nil {
		t.Fatal("wrong password through a jump must fail")
	}
	// A cycle of jump hosts hits the depth limit.
	loopA := acovHost(t, e, e.addr, func(x *store.Host) { x.Label = "loopA" })
	loopB := acovHost(t, e, e.addr, func(x *store.Host) { x.Label = "loopB"; x.JumpHostID = loopA.ID })
	loopA.JumpHostID = loopB.ID
	if c := e.do("PUT", "/api/hosts/"+loopA.ID, loopA, nil); c != 200 {
		t.Fatalf("update: %d", c)
	}
	if _, err := a.dial(loopA, p); err == nil || !strings.Contains(err.Error(), "too deep") {
		t.Fatalf("cycle: %v", err)
	}
}

func TestACovJumpHostSuccess(t *testing.T) {
	e := newEnv(t)
	a := e.account(adminName)
	p := &acovPrompter{accept: true, pw: "p"}
	jump := acovHost(t, e, e.addr, func(x *store.Host) { x.Label = "jump" })
	target := acovHost(t, e, e.addr, func(x *store.Host) { x.Label = "target"; x.JumpHostID = jump.ID; x.KeepAlive = 1 })
	cl, err := a.dial(target, p)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := cl.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	out, err := sess.Output("echo")
	sess.Close()
	if err != nil || string(out) != "ran:echo" {
		t.Fatalf("exec through the jump: %q %v", out, err)
	}
	cl.Close()
	// Closing the target must also close the jump connection (no hang).
	done := make(chan struct{})
	go func() { cl.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("client did not stop")
	}
}

func TestACovAuthMethods(t *testing.T) {
	pemStr, err := generateKey("ed25519", 0, "c", "")
	if err != nil {
		t.Fatal(err)
	}
	signer, _ := ssh.ParsePrivateKey([]byte(pemStr))
	addr := acovStartSSH(t, &acovOpts{pubKey: signer.PublicKey()})
	e := newEnv(t)
	a := e.account(adminName)

	var key store.Key
	e.do("POST", "/api/keys", map[string]any{"privateKey": pemStr}, &key)

	// Public key login, no prompts needed.
	pr := &acovPrompter{accept: true}
	h := acovHost(t, e, addr, func(x *store.Host) { x.Username = "k"; x.Password = ""; x.KeyID = key.ID })
	cl, err := a.dial(h, pr)
	if err != nil {
		t.Fatalf("key login: %v", err)
	}
	cl.Close()
	if len(pr.asked) != 0 {
		t.Fatalf("key login must not ask for a password: %v", pr.asked)
	}

	// Keyboard-interactive: the echoed question goes to the prompter, the
	// hidden one uses the prompter too because the host has no password.
	kb := acovHost(t, e, addr, func(x *store.Host) { x.Username = "kb"; x.Password = "" })
	pr = &acovPrompter{accept: true, pw: "p"}
	cl, err = a.dial(kb, pr)
	if err != nil {
		t.Fatalf("keyboard-interactive: %v", err)
	}
	cl.Close()
	if len(pr.asked) < 2 {
		t.Fatalf("expected prompts, got %v", pr.asked)
	}
	// A stored password answers the hidden question once.
	kb2 := acovHost(t, e, addr, func(x *store.Host) { x.Username = "kb"; x.Password = "p" })
	cl, err = a.dial(kb2, &acovPrompter{accept: true, pw: "p"})
	if err != nil {
		t.Fatalf("keyboard-interactive with stored password: %v", err)
	}
	cl.Close()
	// The prompter failing aborts the login.
	if _, err := a.dial(kb, &acovPrompter{accept: true, pwErr: net.ErrClosed}); err == nil {
		t.Fatal("a failing prompter must fail the login")
	}
}

func TestACovHostKeyCallback(t *testing.T) {
	e := newEnv(t)
	a := e.account(adminName)
	h := acovHost(t, e, e.addr, nil)

	// Refused: nothing is stored.
	pr := &acovPrompter{accept: false, pw: "p"}
	if _, err := a.dial(h, pr); err == nil || !strings.Contains(err.Error(), "was not accepted") {
		t.Fatalf("refused key: %v", err)
	}
	if len(pr.keys) == 0 || pr.keys[0].Changed || pr.keys[0].Label != h.Label {
		t.Fatalf("prompt info: %+v", pr.keys)
	}
	fp := pr.keys[0].Fingerprint
	var known []store.KnownHost
	e.do("GET", "/api/knownhosts", nil, &known)
	if len(known) != 0 {
		t.Fatalf("a refused key must not be saved: %+v", known)
	}

	// Accepted and saved; a second connection does not ask again.
	cl, err := a.dial(h, &acovPrompter{accept: true, pw: "p"})
	if err != nil {
		t.Fatal(err)
	}
	cl.Close()
	pr = &acovPrompter{pw: "p"}
	cl, err = a.dial(h, pr)
	if err != nil {
		t.Fatalf("trusted host: %v", err)
	}
	cl.Close()
	if len(pr.keys) != 0 {
		t.Fatal("a trusted key must not be asked again")
	}

	// A changed key (same host and type, other fingerprint) is flagged; the
	// unrelated entries stay.
	e.do("GET", "/api/knownhosts", nil, &known)
	if len(known) != 1 || known[0].Fingerprint != fp {
		t.Fatalf("known: %+v", known)
	}
	other := known[0]
	other.ID, other.Host, other.Fingerprint = "", "other.example:22", "SHA256:other"
	if c := e.do("POST", "/api/knownhosts", other, nil); c != 201 {
		t.Fatalf("add other: %d", c)
	}
	chg := known[0]
	chg.Fingerprint = "SHA256:old"
	if c := e.do("PUT", "/api/knownhosts/"+chg.ID, chg, nil); c != 200 {
		t.Fatalf("update known host: %d", c)
	}
	pr = &acovPrompter{accept: true, pw: "p"}
	cl, err = a.dial(h, pr)
	if err != nil {
		t.Fatal(err)
	}
	cl.Close()
	if len(pr.keys) != 1 || !pr.keys[0].Changed || pr.keys[0].OldFingerprint != "SHA256:old" {
		t.Fatalf("changed key prompt: %+v", pr.keys)
	}
	e.do("GET", "/api/knownhosts", nil, &known)
	if len(known) != 2 {
		t.Fatalf("replace must keep other hosts: %+v", known)
	}

	// A conflicting entry is not trusted even if the fingerprint matches.
	for _, k := range known {
		if k.Host == net.JoinHostPort(strings.Split(e.addr, ":")[0], strings.Split(e.addr, ":")[1]) {
			k.Conflict = true
			e.do("PUT", "/api/knownhosts/"+k.ID, k, nil)
		}
	}
	pr = &acovPrompter{accept: true, pw: "p"}
	cl, err = a.dial(h, pr)
	if err != nil {
		t.Fatal(err)
	}
	cl.Close()
	if len(pr.keys) != 1 {
		t.Fatalf("a conflicting entry must be confirmed again: %+v", pr.keys)
	}
}

func TestACovKeepAlive(t *testing.T) {
	e := newEnv(t)
	a := e.account(adminName)
	h := acovHost(t, e, e.addr, func(x *store.Host) { x.KeepAlive = 1 })
	cl, err := a.dial(h, &acovPrompter{accept: true, pw: "p"})
	if err != nil {
		t.Fatal(err)
	}
	// Let one keep-alive tick pass and check the connection is still usable.
	time.Sleep(1200 * time.Millisecond)
	sess, err := cl.NewSession()
	if err != nil {
		t.Fatalf("connection must survive keepalives: %v", err)
	}
	sess.Close()
	cl.Close()
	// keepAlive returns once the client is gone.
	done := make(chan struct{})
	go func() { keepAlive(cl, 1); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("keepAlive did not stop")
	}
}

func TestACovParseQuick(t *testing.T) {
	for _, tc := range []struct {
		in       string
		user     string
		addr     string
		port     int
		label    string
		wantFail bool
	}{
		{"ssh -l bob -X example.org", "bob", "example.org", 0, "bob@example.org", false},
		{"ssh -p 2222 bob@example.org", "bob", "example.org", 2222, "bob@example.org", false},
		{"example.org:2200", "", "example.org", 2200, "example.org", false},
		{"  ", "", "", 0, "", true},
		{"ssh -p", "", "", 0, "", true},
	} {
		h, err := parseQuick(tc.in)
		if tc.wantFail {
			if err == nil {
				t.Errorf("%q must fail", tc.in)
			}
			continue
		}
		if err != nil || h.Username != tc.user || h.Address != tc.addr || h.Port != tc.port || h.Label != tc.label {
			t.Errorf("%q: %+v %v", tc.in, h, err)
		}
	}
}

func TestACovAddHistoryResolvesUser(t *testing.T) {
	e := newEnv(t)
	a := e.account(adminName)
	var g store.Group
	e.do("POST", "/api/groups", map[string]any{"label": "g", "username": "fromgroup"}, &g)
	id := a.addHistory(store.Host{Label: "x", Address: "h", GroupID: g.ID})
	var found bool
	a.store.Read(func(v *store.Vault) {
		for _, h := range v.History {
			if h.ID == id {
				found = h.Username == "fromgroup" && h.Status == "connecting"
			}
		}
	})
	if !found {
		t.Fatal("history entry must carry the user resolved from the group")
	}
}

func TestACovWriteSSHErrAndPrompter(t *testing.T) {
	rec := httptest.NewRecorder()
	writeSSHErr(rec, &restPrompter{}, net.ErrClosed)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("plain error: %d", rec.Code)
	}
	p := &restPrompter{password: "pw"}
	for i := 0; i < 3; i++ {
		if v, err := p.Password("x"); err != nil || v != "pw" {
			t.Fatalf("attempt %d: %q %v", i, v, err)
		}
	}
	if _, err := p.Password("x"); err == nil {
		t.Fatal("the fourth attempt must fail")
	}
	if p.needPassword {
		t.Fatal("a supplied password is never prompted for")
	}
	p = &restPrompter{}
	if _, err := p.Password("pw?"); err == nil || !p.needPassword || p.prompt != "pw?" {
		t.Fatalf("missing password: %+v", p)
	}
	p = &restPrompter{accept: []string{"fp"}}
	if !p.ConfirmHostKey(&HostKeyInfo{Fingerprint: "fp"}) || p.ConfirmHostKey(&HostKeyInfo{Fingerprint: "other"}) {
		t.Fatal("only listed fingerprints are accepted")
	}
}
