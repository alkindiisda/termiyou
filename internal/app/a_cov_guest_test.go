package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"termiyou/internal/store"
)

func TestACovNormalizePublicURL(t *testing.T) {
	for in, want := range map[string]string{
		"":                           "",
		"  https://x.example.com/  ": "https://x.example.com",
		"http://localhost:8080":      "http://localhost:8080",
	} {
		if got, err := NormalizePublicURL(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, in := range []string{
		"https://x.example.com/?a=1",
		"https://x.example.com/#frag",
		"http://x.example.com",
		"ftp://x.example.com",
		"/relative",
	} {
		if got, err := NormalizePublicURL(in); err == nil {
			t.Errorf("%q must be refused, got %q", in, got)
		}
	}
}

func TestACovCommandsValidation(t *testing.T) {
	e := newEnv(t)
	st, _, _ := rawReq(t, e.c, "POST", e.ts.URL+"/api/commands", strings.NewReader("{"), "application/json")
	if st != 400 {
		t.Fatalf("bad JSON: %d", st)
	}
	var out map[string]any
	if c := e.do("POST", "/api/commands", map[string]any{}, &out); c != 400 {
		t.Fatalf("no commands: %d", c)
	}
	many := make([]map[string]string, maxCommandsPerPost+1)
	for i := range many {
		many[i] = map[string]string{"command": "ls"}
	}
	if c := e.do("POST", "/api/commands", map[string]any{"commands": many}, &out); c != 400 || out["error"] != "too many commands" {
		t.Fatalf("too many: %d %v", c, out)
	}
	if c := e.do("POST", "/api/commands", map[string]any{"command": "ls", "hostId": strings.Repeat("h", store.MaxWorkspaceStr+1)}, &out); c != 400 || out["error"] != "hostId too long" {
		t.Fatalf("hostId: %d %v", c, out)
	}
	if c := e.do("POST", "/api/commands", map[string]any{"commands": []map[string]string{{"command": "  "}}}, &out); c != 400 || out["error"] != "command is empty" {
		t.Fatalf("empty: %d %v", c, out)
	}
}

func TestACovGuestEndpointsValidation(t *testing.T) {
	e := newGuestEnv(t)
	_, token := e.share("g@example.com", true, "rw")
	g := browser(t)

	for _, p := range []string{"/api/guest/start", "/api/guest/verify"} {
		if st, _, _ := rawReq(t, g, "POST", e.ts.URL+p, strings.NewReader("{"), "application/json"); st != 400 {
			t.Errorf("%s with bad JSON: %d", p, st)
		}
		big := `{"token":"` + strings.Repeat("a", 5000) + `"}`
		if st, _, _ := rawReq(t, g, "POST", e.ts.URL+p, strings.NewReader(big), "application/json"); st != 400 {
			t.Errorf("%s with a huge body: %d", p, st)
		}
	}

	// The code mail cannot be sent: 502, and no code stays behind.
	e.mail.mu.Lock()
	e.mail.fail = true
	e.mail.mu.Unlock()
	if c, _ := bcall(t, g, "POST", e.ts.URL+"/api/guest/start", map[string]string{"token": token}); c != http.StatusBadGateway {
		t.Fatalf("mail failure: %d", c)
	}
	a := e.owner()
	a.guest.mu.Lock()
	left := len(a.guest.codes)
	a.guest.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d codes left after a mail failure", left)
	}
	e.mail.mu.Lock()
	e.mail.fail = false
	e.mail.mu.Unlock()

	// The invitation page is a 404 when the static file is missing.
	e.srv.static = fstest.MapFS{}
	res, err := http.Get(e.ts.URL + "/g/" + token)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 404 {
		t.Fatalf("missing guest page: %d", res.StatusCode)
	}

	// Too many failed code checks from one address are throttled.
	for i := 0; i < guestIPPerHr; i++ {
		e.srv.glim.verifyBad.add("127.0.0.1", time.Hour)
	}
	if c, _ := bcall(t, g, "POST", e.ts.URL+"/api/guest/verify", map[string]string{"token": token, "code": "000000"}); c != http.StatusTooManyRequests {
		t.Fatalf("verify throttle: %d", c)
	}
}

func TestACovGuestSessionStates(t *testing.T) {
	e := newGuestEnv(t)
	e.trustHost()
	_, token := e.share("g@example.com", true, "rw")
	g := e.redeem(token)
	a := e.owner()
	u, _ := url.Parse(e.ts.URL)

	// A plain GET on the guest socket is no upgrade.
	if st, _, _ := rawReq(t, g, "GET", e.ts.URL+"/ws/guest/terminal", nil, ""); st != http.StatusBadRequest {
		t.Fatalf("guest socket without upgrade: %d", st)
	}

	// A cookie for an owner that is not signed in is refused.
	stranger := browser(t)
	stranger.Jar.SetCookies(u, []*http.Cookie{{Name: guestCookie, Value: "nobody.token", Path: "/"}})
	if c, _ := bcall(t, stranger, "GET", e.ts.URL+"/api/guest/me", nil); c != 401 {
		t.Fatalf("unknown owner: %d", c)
	}
	// A cookie nobody redeemed is refused.
	stranger.Jar.SetCookies(u, []*http.Cookie{{Name: guestCookie, Value: a.id + ".unknown", Path: "/"}})
	if c, _ := bcall(t, stranger, "GET", e.ts.URL+"/api/guest/me", nil); c != 401 {
		t.Fatalf("unknown session: %d", c)
	}

	// The session is dropped once its time is up.
	if c, _ := bcall(t, g, "GET", e.ts.URL+"/api/guest/me", nil); c != 200 {
		t.Fatalf("me: %d", c)
	}
	a.guest.mu.Lock()
	for k, gs := range a.guest.sessions {
		gs.expires = time.Now().Add(-time.Second)
		a.guest.sessions[k] = gs
	}
	a.guest.mu.Unlock()
	if c, _ := bcall(t, g, "GET", e.ts.URL+"/api/guest/me", nil); c != 401 {
		t.Fatalf("expired session: %d", c)
	}
	a.guest.mu.Lock()
	n := len(a.guest.sessions)
	a.guest.mu.Unlock()
	if n != 0 {
		t.Fatalf("expired session kept: %d", n)
	}
}

func TestACovSweepDropsStaleGuestState(t *testing.T) {
	e := newGuestEnv(t)
	a := e.owner()
	past := time.Now().Add(-time.Minute)
	a.guest.mu.Lock()
	a.guest.sessions["old"] = guestSession{shareID: "gone", expires: past}
	a.guest.codes["gone"] = &pendingCode{hash: "x", expires: past}
	a.guest.mu.Unlock()
	a.sweepShares()
	a.guest.mu.Lock()
	defer a.guest.mu.Unlock()
	if len(a.guest.sessions) != 0 || len(a.guest.codes) != 0 {
		t.Fatalf("stale state kept: %v %v", a.guest.sessions, a.guest.codes)
	}
}

func TestACovGuestSFTPOpenFailures(t *testing.T) {
	e := newGuestEnv(t)
	e.trustHost()
	id, token := e.share("g@example.com", false, "ro")
	g := e.redeem(token)
	a := e.owner()

	// The guest cannot connect when the stored password is wrong.
	h := e.host
	h.Password = "wrong"
	if c, _ := e.ownerJSON("PUT", "/api/hosts/"+h.ID, h, nil); c != 200 {
		t.Fatalf("update host: %d", c)
	}
	var out map[string]any
	if c, _ := bcall(t, g, "POST", e.ts.URL+"/api/guest/sftp/open", map[string]string{}); c != http.StatusBadGateway {
		t.Fatalf("wrong password: %d %v", c, out)
	}
	if hist := acovWaitHistory(t, a, "failed"); hist.Guest != "g@example.com" {
		t.Fatalf("history: %+v", hist)
	}

	// The shared host is gone.
	_ = a.store.Update(func(v *store.Vault) error {
		for i := range v.Shares {
			if v.Shares[i].ID == id {
				v.Shares[i].HostID = "ghost"
			}
		}
		return nil
	})
	if c, _ := bcall(t, g, "POST", e.ts.URL+"/api/guest/sftp/open", map[string]string{}); c != 404 {
		t.Fatalf("missing host: %d", c)
	}
	// And the terminal of a share without that permission is refused.
	if c, _ := bcall(t, g, "GET", e.ts.URL+"/ws/guest/terminal", nil); c != http.StatusForbidden {
		t.Fatalf("terminal not part of the share: %d", c)
	}

	// The handler cuts off a request that has no matching share.
	req := httptest.NewRequest("POST", "/api/guest/sftp/open", nil)
	ctx := context.WithValue(req.Context(), accountKey{}, a)
	ctx = context.WithValue(ctx, guestKey{}, "no-such-share")
	rec := httptest.NewRecorder()
	e.srv.handleGuestSFTPOpen(rec, req.WithContext(ctx))
	if rec.Code != 401 || !strings.Contains(rec.Body.String(), `"code":"guest"`) {
		t.Fatalf("missing share: %d %s", rec.Code, rec.Body.String())
	}
}

func TestACovShareListAndLimits(t *testing.T) {
	e := newGuestEnv(t)
	st, _, _ := rawReq(t, e.c, "POST", e.ts.URL+"/api/shares", strings.NewReader("{"), "application/json")
	if st != 400 {
		t.Fatalf("bad JSON: %d", st)
	}
	id, _ := e.share("g@example.com", true, "")
	if c, _ := e.ownerJSON("POST", "/api/shares/"+id+"/revoke", nil, nil); c != 200 {
		t.Fatalf("revoke: %d", c)
	}
	var list []shareView
	e.ownerJSON("GET", "/api/shares", nil, &list)
	if len(list) != 1 || list[0].Status != "revoked" || list[0].HostLabel != e.host.Label {
		t.Fatalf("list: %+v", list)
	}
	if c, _ := e.ownerJSON("POST", "/api/shares/nope/revoke", nil, nil); c != 404 {
		t.Fatalf("revoke unknown: %d", c)
	}
	if c, _ := e.ownerJSON("DELETE", "/api/shares/nope", nil, nil); c != 404 {
		t.Fatalf("delete unknown: %d", c)
	}

	// The number of active shares is capped.
	a := e.owner()
	_ = a.store.Update(func(v *store.Vault) error {
		now := time.Now().UTC()
		for i := 0; i < maxActiveShares; i++ {
			v.Shares = append(v.Shares, store.Share{
				Meta:   store.Meta{ID: store.NewID(), CreatedAt: now, UpdatedAt: now},
				HostID: e.host.ID, GuestEmail: "x@example.com", Terminal: true, ExpiresAt: now.Add(time.Hour),
			})
		}
		return nil
	})
	var out map[string]any
	c, _ := e.ownerJSON("POST", "/api/shares", map[string]any{"hostId": e.host.ID, "email": "g2@example.com", "terminal": true}, &out)
	if c != 400 || !strings.Contains(out["error"].(string), "too many active shares") {
		t.Fatalf("share cap: %d %v", c, out)
	}
	if c, _ := e.ownerJSON("DELETE", "/api/shares/"+id, nil, nil); c != 200 {
		t.Fatalf("delete: %d", c)
	}
}
