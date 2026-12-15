package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"termiyou/internal/store"
)

const testPublicURL = "https://termiyou.example.com"

// fakeMailer records mail instead of sending it.
type fakeMailer struct {
	mu   sync.Mutex
	sent []Mail
	fail bool
}

func (f *fakeMailer) Send(_ context.Context, m Mail) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return io.ErrUnexpectedEOF
	}
	f.sent = append(f.sent, m)
	return nil
}

func (f *fakeMailer) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sent)
}

func (f *fakeMailer) last() Mail {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sent) == 0 {
		return Mail{}
	}
	return f.sent[len(f.sent)-1]
}

var (
	linkRe = regexp.MustCompile(`https://termiyou\.example\.com/g/([A-Za-z0-9_.-]+)`)
	codeRe = regexp.MustCompile(`\b(\d{6})\b`)
)

type genv struct {
	*tenv
	mail *fakeMailer
	host store.Host
}

// newGuestEnv starts a server with sharing enabled, a signed-in owner (the
// admin account) and one saved host pointing at the in-process SSH server.
func newGuestEnv(t *testing.T) *genv {
	t.Helper()
	fm := &fakeMailer{}
	e := newTestServer(t, func(c *Config) {
		c.Mailer = fm
		c.PublicURL = testPublicURL
	})
	e.c = e.signup(adminName, unlockKey)
	g := &genv{tenv: e, mail: fm}

	g.addr = startSSHServer(t)
	hostname, port, _ := net.SplitHostPort(g.addr)
	p, _ := strconv.Atoi(port)
	if code, _ := g.ownerJSON("POST", "/api/hosts", map[string]any{
		"label": "shared-box", "address": hostname, "port": p, "username": "u", "password": "p",
	}, &g.host); code != 201 {
		t.Fatalf("create host: %d", code)
	}
	return g
}

// owner returns the runtime of the owner account.
func (e *genv) owner() *account { return e.account(adminName) }

// trustHost stores the SSH server's host key, as the owner would by connecting once.
func (e *genv) trustHost() {
	e.t.Helper()
	var r1 map[string]any
	if c, _ := e.ownerJSON("POST", "/api/exec", map[string]any{"hostId": e.host.ID, "script": "hi"}, &r1); c != 409 {
		e.t.Fatalf("expected hostkey prompt, got %d %v", c, r1)
	}
	fp := r1["hostkey"].(map[string]any)["fingerprint"].(string)
	if c, _ := e.ownerJSON("POST", "/api/exec", map[string]any{"hostId": e.host.ID, "script": "hi", "accept": []string{fp}}, nil); c != 200 {
		e.t.Fatalf("exec: %d", c)
	}
}

func rawCall(t *testing.T, c *http.Client, method, u string, body any) (int, []byte) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, u, rd)
	req.Header.Set("X-Termiyou", "1")
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, raw
}

func (e *genv) ownerJSON(method, path string, body any, out any) (int, []byte) {
	e.t.Helper()
	code, raw := rawCall(e.t, e.c, method, e.ts.URL+path, body)
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			e.t.Fatalf("%s %s: decode %q: %v", method, path, raw, err)
		}
	}
	return code, raw
}

// share creates a share as the owner and returns its id and invitation token.
func (e *genv) share(email string, terminal bool, sftp string) (id, token string) {
	e.t.Helper()
	before := e.mail.count()
	var sv shareView
	code, raw := e.ownerJSON("POST", "/api/shares", map[string]any{
		"hostId": e.host.ID, "email": email, "terminal": terminal, "sftp": sftp,
	}, &sv)
	if code != 201 {
		e.t.Fatalf("create share: %d %s", code, raw)
	}
	if e.mail.count() != before+1 {
		e.t.Fatal("invitation email was not sent")
	}
	m := linkRe.FindStringSubmatch(e.mail.last().Text)
	if m == nil {
		e.t.Fatalf("no link in email: %q", e.mail.last().Text)
	}
	return sv.ID, m[1]
}

// redeem walks a guest through start and verify and returns the guest browser.
func (e *genv) redeem(token string) *http.Client {
	e.t.Helper()
	g := browser(e.t)
	before := e.mail.count()
	if code, _ := bcall(e.t, g, "POST", e.ts.URL+"/api/guest/start", map[string]string{"token": token}); code != 200 {
		e.t.Fatalf("guest start: %d", code)
	}
	if e.mail.count() != before+1 {
		e.t.Fatal("code email was not sent")
	}
	code := codeRe.FindString(e.mail.last().Text)
	if c, body := bcall(e.t, g, "POST", e.ts.URL+"/api/guest/verify", map[string]string{"token": token, "code": code}); c != 200 {
		e.t.Fatalf("guest verify: %d %v", c, body)
	}
	return g
}

func TestShareCreateNeedsMailerConfig(t *testing.T) {
	body := map[string]any{"hostId": "x", "email": "g@example.com", "terminal": true}

	// No mailer: not configured.
	e := newTestServer(t, nil)
	e.c = e.signup(adminName, unlockKey)
	var out map[string]any
	if code := e.do("POST", "/api/shares", body, &out); code != 400 || !strings.Contains(out["error"].(string), "guest sharing is not configured") {
		t.Fatalf("no mailer: %d %v", code, out)
	}
	// Mailer but no public URL.
	e = newTestServer(t, func(c *Config) { c.Mailer = &fakeMailer{} })
	e.c = e.signup(adminName, unlockKey)
	if code := e.do("POST", "/api/shares", body, &out); code != 400 || !strings.Contains(out["error"].(string), "guest sharing is not configured") {
		t.Fatalf("no public url: %d %v", code, out)
	}
	// Sharing needs a signed-in account.
	if code, _ := bcall(t, browser(t), "POST", e.ts.URL+"/api/shares", body); code != 401 {
		t.Fatalf("shares without session: %d", code)
	}
}

func TestShareValidationAndEmail(t *testing.T) {
	e := newGuestEnv(t)
	mailsBefore := e.mail.count() // the owner's sign-up code
	bad := []map[string]any{
		{"hostId": e.host.ID, "email": "not-an-email", "terminal": true},
		{"hostId": e.host.ID, "email": "Bob <b@example.com>", "terminal": true},
		{"hostId": e.host.ID, "email": "g@example.com"},
		{"hostId": e.host.ID, "email": "g@example.com", "terminal": true, "durationHours": 169},
		{"hostId": e.host.ID, "email": "g@example.com", "terminal": true, "durationHours": -1},
		{"hostId": e.host.ID, "email": "g@example.com", "sftp": "admin"},
		{"hostId": "local", "email": "g@example.com", "terminal": true},
		{"email": "g@example.com", "terminal": true},
	}
	for i, b := range bad {
		if code, raw := e.ownerJSON("POST", "/api/shares", b, nil); code != 400 {
			t.Errorf("case %d: expected 400, got %d %s", i, code, raw)
		}
	}
	if code, _ := e.ownerJSON("POST", "/api/shares", map[string]any{"hostId": "nope", "email": "g@example.com", "terminal": true}, nil); code != 404 {
		t.Errorf("unknown host: %d", code)
	}
	if e.mail.count() != mailsBefore {
		t.Fatal("no mail may be sent for rejected requests")
	}

	// Default is 24 hours; 168 hours (7 days) is accepted.
	before := time.Now()
	id, token := e.share("guest@example.com", true, "ro")
	var list []shareView
	e.ownerJSON("GET", "/api/shares", nil, &list)
	if len(list) != 1 || list[0].ID != id || list[0].Status != "pending" {
		t.Fatalf("list: %+v", list)
	}
	if d := list[0].ExpiresAt.Sub(before); d < 23*time.Hour || d > 25*time.Hour {
		t.Fatalf("default duration: %v", d)
	}
	if code, _ := e.ownerJSON("POST", "/api/shares", map[string]any{
		"hostId": e.host.ID, "email": "g2@example.com", "terminal": true, "durationHours": 168,
	}, nil); code != 201 {
		t.Fatalf("7 days: %d", code)
	}

	// The token starts with the owner id.
	if owner, ok := ownerOf(token); !ok || owner != e.owner().id {
		t.Fatalf("token %q must start with the owner id %q", token, e.owner().id)
	}

	// Mail has the link and expiry, but nothing about the host.
	first := e.mail.sent[mailsBefore]
	for _, secret := range []string{e.host.Address, "shared-box", unlockKey} {
		if strings.Contains(first.Text, secret) || strings.Contains(first.HTML, secret) {
			t.Fatalf("invitation leaks %q: %s", secret, first.Text)
		}
	}
	if first.To != "guest@example.com" || !strings.Contains(first.Text, "verification code") || !strings.Contains(first.Text, "expires") {
		t.Fatalf("mail: %+v", first)
	}

	// Only the hash is stored and listed.
	e.owner().store.Read(func(v *store.Vault) {
		raw, _ := json.Marshal(v)
		if bytes.Contains(raw, []byte(token)) || !bytes.Contains(raw, []byte(sha256Hex(token))) {
			t.Error("vault must hold only the token hash")
		}
	})
	_, raw := e.ownerJSON("GET", "/api/shares", nil, nil)
	if bytes.Contains(raw, []byte(token)) || bytes.Contains(bytes.ToLower(raw), []byte("tokenhash")) {
		t.Error("share list leaks token data")
	}
}

func TestShareMailFailureRemovesShare(t *testing.T) {
	e := newGuestEnv(t)
	e.mail.fail = true
	code, _ := e.ownerJSON("POST", "/api/shares", map[string]any{"hostId": e.host.ID, "email": "g@example.com", "terminal": true}, nil)
	if code != 502 {
		t.Fatalf("expected 502, got %d", code)
	}
	var list []shareView
	e.ownerJSON("GET", "/api/shares", nil, &list)
	if len(list) != 0 {
		t.Fatalf("failed share must be removed: %+v", list)
	}
}

func TestGuestCodeFlow(t *testing.T) {
	e := newGuestEnv(t)
	_, token := e.share("guest@example.com", true, "")
	g := browser(t)
	start := func(tok string) int {
		c, _ := bcall(t, g, "POST", e.ts.URL+"/api/guest/start", map[string]string{"token": tok})
		return c
	}
	verify := func(tok, code string) int {
		c, _ := bcall(t, g, "POST", e.ts.URL+"/api/guest/verify", map[string]string{"token": tok, "code": code})
		return c
	}

	// The guest page is public and never cached.
	res, err := http.Get(e.ts.URL + "/g/" + token)
	if err != nil {
		t.Fatal(err)
	}
	pg, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || string(pg) != "guest page" || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("guest page: %d %q %v", res.StatusCode, pg, res.Header)
	}

	// An unknown token looks the same and sends nothing.
	before := e.mail.count()
	if c := start("unknown-token"); c != 200 || e.mail.count() != before {
		t.Fatalf("unknown token: %d, mails %d", c, e.mail.count()-before)
	}
	if c := verify("unknown-token", "123456"); c != 401 {
		t.Fatalf("verify unknown token: %d", c)
	}
	// A well-formed token of an unknown owner looks the same too.
	if c := start("deadbeef.abc"); c != 200 || e.mail.count() != before {
		t.Fatalf("unknown owner: %d", c)
	}

	// Not signed in before verification.
	if c, _ := bcall(t, g, "GET", e.ts.URL+"/api/guest/me", nil); c != 401 {
		t.Fatalf("me before verify: %d", c)
	}

	// Five wrong codes invalidate the code; the right one then fails too.
	if c := start(token); c != 200 || e.mail.count() != before+1 {
		t.Fatalf("start: %d", c)
	}
	right := codeRe.FindString(e.mail.last().Text)
	wrong := "000000"
	if right == wrong {
		wrong = "111111"
	}
	for i := 0; i < 5; i++ {
		if c := verify(token, wrong); c != 401 {
			t.Fatalf("wrong code %d: %d", i, c)
		}
	}
	if c := verify(token, right); c != 401 {
		t.Fatalf("code must be invalid after 5 failures: %d", c)
	}

	// A fresh code works once and sets the guest cookie.
	if c := start(token); c != 200 {
		t.Fatalf("restart: %d", c)
	}
	right = codeRe.FindString(e.mail.last().Text)
	if c := verify(token, right); c != 200 {
		t.Fatalf("verify: %d", c)
	}
	var cookie *http.Cookie
	u, _ := url.Parse(e.ts.URL)
	for _, ck := range g.Jar.Cookies(u) {
		if ck.Name == guestCookie {
			cookie = ck
		}
	}
	if cookie == nil {
		t.Fatal("guest cookie not set")
	}
	code, me := bcall(t, g, "GET", e.ts.URL+"/api/guest/me", nil)
	if code != 200 || me["email"] != "guest@example.com" || me["hostLabel"] != "shared-box" || me["terminal"] != true {
		t.Fatalf("me: %d %v", code, me)
	}
	if _, leak := me["address"]; leak {
		t.Fatal("me must not expose the host address")
	}

	// The link is single use: no new code, no second session.
	n := e.mail.count()
	if c := start(token); c != 200 || e.mail.count() != n {
		t.Fatalf("redeemed token must not send codes: %d", c)
	}
	if c := verify(token, right); c != 401 {
		t.Fatalf("code reuse: %d", c)
	}
	var list []shareView
	e.ownerJSON("GET", "/api/shares", nil, &list)
	if list[0].Status != "active" || list[0].RedeemedAt == nil {
		t.Fatalf("share must be active: %+v", list[0])
	}
}

func TestGuestStartRateLimit(t *testing.T) {
	e := newGuestEnv(t)
	_, token := e.share("guest@example.com", true, "")
	g := browser(t)
	for i := 0; i < guestCodesPerHr; i++ {
		if c, _ := bcall(t, g, "POST", e.ts.URL+"/api/guest/start", map[string]string{"token": token}); c != 200 {
			t.Fatalf("start %d: %d", i, c)
		}
	}
	n := e.mail.count()
	if c, _ := bcall(t, g, "POST", e.ts.URL+"/api/guest/start", map[string]string{"token": token}); c != 429 || e.mail.count() != n {
		t.Fatalf("per-share limit: %d", c)
	}

	// Per-IP limit applies to any token.
	var l hitLimiter
	for i := 0; i < 3; i++ {
		if !l.allow("ip", 3, time.Hour) {
			t.Fatal("limiter must allow under the limit")
		}
	}
	if l.allow("ip", 3, time.Hour) {
		t.Fatal("limiter must block over the limit")
	}
	e.srv.glim.startIP.mu.Lock()
	e.srv.glim.startIP.hits = nil
	e.srv.glim.startIP.mu.Unlock()
	for i := 0; i < guestIPPerHr; i++ {
		bcall(t, g, "POST", e.ts.URL+"/api/guest/start", map[string]string{"token": "junk"})
	}
	if c, _ := bcall(t, g, "POST", e.ts.URL+"/api/guest/start", map[string]string{"token": "junk"}); c != 429 {
		t.Fatalf("per-IP limit: %d", c)
	}
}

func TestGuestCookieCannotReachOwnerRoutes(t *testing.T) {
	e := newGuestEnv(t)
	_, token := e.share("guest@example.com", true, "rw")
	g := e.redeem(token)
	for _, c := range []struct{ method, path string }{
		{"GET", "/api/hosts"}, {"GET", "/api/keys"}, {"GET", "/api/settings"}, {"GET", "/api/shares"},
		{"POST", "/api/shares"}, {"POST", "/api/exec"}, {"GET", "/api/forwards"}, {"POST", "/api/forwards"},
		{"POST", "/api/forwards/x/start"}, {"POST", "/api/sftp/open"}, {"GET", "/api/vault/export"},
		{"GET", "/api/history"}, {"GET", "/api/admin/users"}, {"POST", "/api/account/key"},
	} {
		code, _ := rawCall(t, g, c.method, e.ts.URL+c.path, map[string]string{})
		if code != 401 {
			t.Errorf("%s %s: expected 401 for a guest, got %d", c.method, c.path, code)
		}
	}
	if _, resp, err := e.wsDial(g, "/ws/terminal?host="+e.host.ID); err == nil || resp == nil || resp.StatusCode != 401 {
		t.Errorf("owner terminal reachable by guest: %v", err)
	}
	// Guest routes need the guest cookie, not the owner session.
	if c, _ := bcall(t, e.c, "GET", e.ts.URL+"/api/guest/me", nil); c != 401 {
		t.Errorf("owner cookie on guest route: %d", c)
	}
}

func TestGuestExpiryAndRevoke(t *testing.T) {
	e := newGuestEnv(t)
	id, token := e.share("guest@example.com", true, "ro")
	g := e.redeem(token)
	if c, _ := bcall(t, g, "GET", e.ts.URL+"/api/guest/me", nil); c != 200 {
		t.Fatalf("me: %d", c)
	}

	// Revoke closes live connections and blocks the very next request.
	var closed atomic.Int32
	unreg := e.owner().guest.register(id, func() { closed.Add(1) })
	defer unreg()
	var live []shareView
	e.ownerJSON("GET", "/api/shares", nil, &live)
	if !live[0].Connected {
		t.Fatal("share must show as connected")
	}
	if code, _ := e.ownerJSON("POST", "/api/shares/"+id+"/revoke", map[string]string{}, nil); code != 200 {
		t.Fatalf("revoke: %d", code)
	}
	if closed.Load() != 1 {
		t.Fatalf("revoke closed %d live connections", closed.Load())
	}
	if c, _ := bcall(t, g, "GET", e.ts.URL+"/api/guest/me", nil); c != 401 {
		t.Fatalf("me after revoke: %d", c)
	}

	// Expiry applies on the next request without waiting for the sweeper.
	id2, token2 := e.share("guest2@example.com", true, "")
	g2 := e.redeem(token2)
	_ = e.owner().store.Update(func(v *store.Vault) error {
		for i := range v.Shares {
			if v.Shares[i].ID == id2 {
				v.Shares[i].ExpiresAt = time.Now().Add(-time.Minute)
			}
		}
		return nil
	})
	if c, _ := bcall(t, g2, "GET", e.ts.URL+"/api/guest/me", nil); c != 401 {
		t.Fatalf("me after expiry: %d", c)
	}
	var closed2 atomic.Int32
	e.owner().guest.register(id2, func() { closed2.Add(1) })
	e.owner().sweepShares()
	if closed2.Load() != 1 {
		t.Fatal("sweeper must close connections of expired shares")
	}

	// Deleting removes the record.
	if code, _ := e.ownerJSON("DELETE", "/api/shares/"+id, nil, nil); code != 200 {
		t.Fatalf("delete: %d", code)
	}
	var list []shareView
	e.ownerJSON("GET", "/api/shares", nil, &list)
	for _, s := range list {
		if s.ID == id {
			t.Fatal("deleted share still listed")
		}
	}
}

func TestGuestStopsWhenOwnerSignsOut(t *testing.T) {
	e := newGuestEnv(t)
	_, token := e.share("guest@example.com", true, "ro")
	g := e.redeem(token)
	var closed atomic.Int32
	e.owner().guest.register("some-share", func() { closed.Add(1) })
	if c, _ := bcall(t, g, "GET", e.ts.URL+"/api/guest/me", nil); c != 200 {
		t.Fatalf("me: %d", c)
	}
	if c, _ := bcall(t, e.c, "POST", e.ts.URL+"/api/auth/logout", map[string]string{}); c != 200 {
		t.Fatalf("logout: %d", c)
	}
	if closed.Load() != 1 {
		t.Fatal("closing the owner runtime must close guest connections")
	}
	if c, _ := bcall(t, g, "GET", e.ts.URL+"/api/guest/me", nil); c != 401 {
		t.Fatalf("guest after owner logout: %d", c)
	}
	// The link needs the owner to be signed in again.
	before := e.mail.count()
	if c, _ := bcall(t, browser(t), "POST", e.ts.URL+"/api/guest/start", map[string]string{"token": token}); c != 200 || e.mail.count() != before {
		t.Fatalf("start while owner is offline: %d", c)
	}
}

func TestSweeperPurgesOldShares(t *testing.T) {
	e := newGuestEnv(t)
	_ = e.owner().store.Update(func(v *store.Vault) error {
		old := time.Now().Add(-40 * 24 * time.Hour)
		v.Shares = append(v.Shares,
			store.Share{Meta: store.Meta{ID: "old"}, ExpiresAt: old},
			store.Share{Meta: store.Meta{ID: "recent"}, ExpiresAt: time.Now().Add(-time.Hour)})
		return nil
	})
	e.owner().sweepShares()
	e.owner().store.Read(func(v *store.Vault) {
		if len(v.Shares) != 1 || v.Shares[0].ID != "recent" {
			t.Errorf("shares after purge: %+v", v.Shares)
		}
	})
}

func (e *genv) guestSFTPOpen(g *http.Client) (int, map[string]any) {
	return bcall(e.t, g, "POST", e.ts.URL+"/api/guest/sftp/open", map[string]any{"hostId": "local"})
}

func TestGuestSFTPPermissions(t *testing.T) {
	e := newGuestEnv(t)
	e.trustHost()

	// Terminal-only share: no SFTP at all.
	_, tokT := e.share("t@example.com", true, "")
	gt := e.redeem(tokT)
	if c, _ := e.guestSFTPOpen(gt); c != 403 {
		t.Fatalf("sftp on terminal-only share: %d", c)
	}

	// Read-only share: reads work, every mutation is 403.
	_, tokRO := e.share("ro@example.com", false, "ro")
	g := e.redeem(tokRO)
	code, open := e.guestSFTPOpen(g) // hostId "local" in the request is ignored
	if code != 200 || open["label"] != "shared-box" {
		t.Fatalf("open: %d %v", code, open)
	}
	sid := open["id"].(string)
	if c, _ := bcall(t, g, "GET", e.ts.URL+"/api/guest/sftp/list?id="+sid, nil); c != 200 {
		t.Fatalf("list: %d", c)
	}
	for _, m := range []struct {
		path string
		body any
	}{
		{"write", map[string]any{"id": sid, "path": "/tmp/x", "content": "x"}},
		{"upload", map[string]any{}},
		{"mkdir", map[string]any{"id": sid, "dir": "/tmp", "name": "d"}},
		{"rename", map[string]any{"id": sid, "path": "/tmp/a", "name": "b"}},
		{"delete", map[string]any{"id": sid, "paths": []string{"/tmp/a"}}},
		{"chmod", map[string]any{"id": sid, "path": "/tmp/a", "perm": 0o777}},
	} {
		if c, _ := bcall(t, g, "POST", e.ts.URL+"/api/guest/sftp/"+m.path, m.body); c != 403 {
			t.Errorf("read-only %s: expected 403, got %d", m.path, c)
		}
	}

	// Guest sessions and owner sessions cannot be mixed up.
	if c, _ := bcall(t, e.c, "GET", e.ts.URL+"/api/sftp/list?id="+sid, nil); c != 410 {
		t.Errorf("owner reaching guest session: %d", c)
	}
	var local map[string]any
	e.ownerJSON("POST", "/api/sftp/open", map[string]any{"hostId": "local"}, &local)
	if c, _ := bcall(t, g, "GET", e.ts.URL+"/api/guest/sftp/list?id="+local["id"].(string), nil); c != 410 {
		t.Errorf("guest reaching the server's local filesystem: %d", c)
	}
	for _, p := range []string{"/api/guest/sftp/transfer", "/api/guest/sftp/transfers"} {
		if c, _ := rawCall(t, g, "POST", e.ts.URL+p, map[string]any{}); c == 200 {
			t.Errorf("%s must not exist for guests", p)
		}
	}

	// Read-write share: writes work, then revoke closes the session.
	idRW, tokRW := e.share("rw@example.com", false, "rw")
	grw := e.redeem(tokRW)
	_, o2 := e.guestSFTPOpen(grw)
	sid2 := o2["id"].(string)
	dir := t.TempDir()
	if c, body := bcall(t, grw, "POST", e.ts.URL+"/api/guest/sftp/write", map[string]any{
		"id": sid2, "path": filepath.ToSlash(filepath.Join(dir, "f.txt")), "content": "hello",
	}); c != 200 {
		t.Fatalf("rw write: %d %v", c, body)
	}
	if c, _ := bcall(t, grw, "GET", e.ts.URL+"/api/guest/sftp/read?id="+sid2+"&path="+url.QueryEscape(filepath.ToSlash(filepath.Join(dir, "f.txt"))), nil); c != 200 {
		t.Fatalf("rw read: %d", c)
	}
	if e.owner().sftp.shareCount(idRW) != 1 {
		t.Fatal("guest sftp session must be tracked by share")
	}
	e.ownerJSON("POST", "/api/shares/"+idRW+"/revoke", map[string]string{}, nil)
	if e.owner().sftp.shareCount(idRW) != 0 {
		t.Fatal("revoke must close guest sftp sessions")
	}

	// History carries the guest email and no recording.
	e.owner().store.Read(func(v *store.Vault) {
		found := false
		for _, h := range v.History {
			if h.Guest == "rw@example.com" {
				found = true
				if h.Recorded || h.Status != "closed" || !strings.Contains(h.Label, "guest sftp: rw@example.com") {
					t.Errorf("sftp history: %+v", h)
				}
			}
		}
		if !found {
			t.Error("guest sftp not logged")
		}
	})
}

func TestGuestTerminalRecordedAndRevoked(t *testing.T) {
	e := newGuestEnv(t)
	e.trustHost()
	// Owner has recording off; guest sessions are recorded regardless.
	var st store.Settings
	e.ownerJSON("GET", "/api/settings", nil, &st)
	st.RecordSessions = false
	if c, _ := e.ownerJSON("PUT", "/api/settings", st, nil); c != 200 {
		t.Fatalf("settings: %d", c)
	}

	// A share without terminal access is refused.
	_, tokS := e.share("s@example.com", false, "ro")
	if _, resp, err := e.wsDial(e.redeem(tokS), "/ws/guest/terminal"); err == nil || resp == nil || resp.StatusCode != 403 {
		t.Fatalf("terminal without permission: %v", err)
	}

	id, tok := e.share("term@example.com", true, "")
	g := e.redeem(tok)
	ws, _, err := e.wsDial(g, "/ws/guest/terminal?host=other&quick=root@evil.example.com&cols=100&rows=30")
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	_ = ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	var out strings.Builder
	sent := false
	for !strings.Contains(out.String(), "echo:ping") {
		mt, data, err := ws.ReadMessage()
		if err != nil {
			t.Fatalf("read: %v (out=%q)", err, out.String())
		}
		if mt == websocket.BinaryMessage {
			out.Write(data)
			continue
		}
		var m map[string]any
		_ = json.Unmarshal(data, &m)
		switch m["type"] {
		case "error", "hostkey", "password":
			t.Fatalf("guest must not be prompted or fail: %v", m)
		case "status":
			if m["state"] == "connected" && !sent {
				sent = true
				_ = ws.WriteMessage(websocket.BinaryMessage, []byte("ping"))
			}
		}
	}
	if e.owner().guest.liveCount(id) == 0 {
		t.Fatal("terminal must be registered as a live guest connection")
	}

	e.ownerJSON("POST", "/api/shares/"+id+"/revoke", map[string]string{}, nil)
	_ = ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	for {
		if _, _, err := ws.ReadMessage(); err != nil {
			break
		}
	}

	// The history entry names the guest and has a recording.
	deadline := time.Now().Add(5 * time.Second)
	for {
		var h store.HistoryEntry
		e.owner().store.Read(func(v *store.Vault) {
			for _, x := range v.History {
				if x.Guest == "term@example.com" {
					h = x
				}
			}
		})
		if h.Recorded && h.Status == "closed" {
			if h.HostID != e.host.ID || !strings.Contains(h.Label, "guest: term@example.com") {
				t.Fatalf("history: %+v", h)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("guest session not logged and recorded: %+v", h)
		}
		time.Sleep(50 * time.Millisecond)
	}

	// After revoke the guest cannot reconnect.
	if _, resp, err := e.wsDial(g, "/ws/guest/terminal"); err == nil || resp == nil || resp.StatusCode != 401 {
		t.Fatalf("reconnect after revoke: %v", err)
	}
}

func TestGuestTerminalRefusesUnknownHostKey(t *testing.T) {
	e := newGuestEnv(t) // host key deliberately not trusted
	_, tok := e.share("term@example.com", true, "")
	ws, _, err := e.wsDial(e.redeem(tok), "/ws/guest/terminal")
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	_ = ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	for {
		mt, data, err := ws.ReadMessage()
		if err != nil {
			t.Fatalf("expected an error message first: %v", err)
		}
		if mt != websocket.TextMessage {
			continue
		}
		var m map[string]any
		_ = json.Unmarshal(data, &m)
		if m["type"] == "hostkey" || m["type"] == "password" {
			t.Fatalf("guest was asked to decide: %v", m)
		}
		if m["type"] == "error" {
			return
		}
	}
}
