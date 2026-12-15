package app

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"termiyou/internal/store"
)

const bobKey = "bobs-own-long-key"

func cookieValue(t *testing.T, c *http.Client, base, name string) string {
	t.Helper()
	for _, ck := range c.Jar.Cookies(mustURL(t, base)) {
		if ck.Name == name {
			return ck.Value
		}
	}
	return ""
}

func TestUsersCannotSeeEachOther(t *testing.T) {
	r := newRecEnv(t) // user A is the admin, with a host and a recorded session
	histID := r.session(t)
	bob := r.signup("bob", bobKey)

	// Bob starts empty in every collection.
	for _, path := range []string{"/api/hosts", "/api/history", "/api/knownhosts", "/api/keys", "/api/groups", "/api/snippets", "/api/forwards", "/api/commands"} {
		var list []any
		if c := r.doAs(bob, "GET", path, nil, &list); c != 200 || len(list) != 0 {
			t.Fatalf("bob %s: %d %v", path, c, list)
		}
	}
	var hosts []store.Host
	r.do("GET", "/api/hosts", nil, &hosts)
	if len(hosts) != 1 {
		t.Fatalf("A must keep its host: %+v", hosts)
	}
	hostID := hosts[0].ID

	// Guessing A's ids returns 404 and changes nothing.
	if c := r.doAs(bob, "PUT", "/api/hosts/"+hostID, map[string]any{"label": "hijack", "address": "10.0.0.1"}, nil); c != 404 {
		t.Fatalf("bob PUT A's host: %d", c)
	}
	if c := r.doAs(bob, "DELETE", "/api/hosts/"+hostID, nil, nil); c != 404 {
		t.Fatalf("bob DELETE A's host: %d", c)
	}
	if c := r.doAs(bob, "DELETE", "/api/history/"+histID, nil, nil); c != 404 {
		t.Fatalf("bob DELETE A's history: %d", c)
	}
	if c := r.doAs(bob, "POST", "/api/exec", map[string]any{"hostId": hostID, "script": "hi"}, nil); c != 404 {
		t.Fatalf("bob exec on A's host: %d", c)
	}
	if c := r.doAs(bob, "POST", "/api/sftp/open", map[string]any{"hostId": hostID}, nil); c != 404 {
		t.Fatalf("bob sftp on A's host: %d", c)
	}
	if code, _ := bcall(t, bob, "GET", r.ts.URL+"/api/recordings/"+histID, nil); code != 404 {
		t.Fatalf("bob reads A's recording: %d", code)
	}
	if code, _ := bcall(t, bob, "DELETE", r.ts.URL+"/api/recordings/"+histID, nil); code != 404 {
		t.Fatalf("bob deletes A's recording: %d", code)
	}
	if code, _ := bcall(t, r.c, "GET", r.ts.URL+"/api/recordings/"+histID, nil); code != 200 {
		t.Fatalf("A's recording must be intact: %d", code)
	}
	if c := r.do("GET", "/api/hosts", nil, &hosts); c != 200 || len(hosts) != 1 || hosts[0].Label != "rec" {
		t.Fatalf("A's host changed: %+v", hosts)
	}

	// Settings are per user, and so is the vault export.
	if c := r.doAs(bob, "PUT", "/api/settings", store.Settings{AppTheme: "light", FontSize: 20}, nil); c != 200 {
		t.Fatalf("bob settings: %d", c)
	}
	var st store.Settings
	r.do("GET", "/api/settings", nil, &st)
	if st.FontSize == 20 {
		t.Fatal("bob's settings leaked into A's vault")
	}

	// Each account has its own files.
	a, _ := r.srv.index.ByEmail(adminName)
	b, _ := r.srv.index.ByEmail(em("bob"))
	if a.ID == b.ID {
		t.Fatal("accounts must have different ids")
	}
	for _, id := range []string{a.Email, b.Email} {
		for _, f := range []string{"vault.json", "keys.json"} {
			if _, err := os.Stat(filepath.Join(r.root, "users", id, f)); err != nil {
				t.Fatalf("users/%s/%s: %v", id, f, err)
			}
		}
	}
	if r.account(adminName).master == r.account("bob").master {
		t.Fatal("accounts must not share a master secret")
	}
}

func TestGuestLinkOfOneUserCannotReachAnother(t *testing.T) {
	e := newGuestEnv(t)
	bob := e.signup("bob", bobKey)
	var bobHost store.Host
	if c := e.doAs(bob, "POST", "/api/hosts", map[string]any{"label": "bobs-private-box", "address": "10.9.9.9", "username": "b"}, &bobHost); c != 201 {
		t.Fatalf("bob host: %d", c)
	}
	id, token := e.share("guest@example.com", true, "rw")
	g := e.redeem(token)

	// The guest only sees the shared host of the owner who invited them.
	code, me := bcall(t, g, "GET", e.ts.URL+"/api/guest/me", nil)
	if code != 200 || me["hostLabel"] != "shared-box" {
		t.Fatalf("guest me: %d %v", code, me)
	}

	// Bob cannot see or revoke the owner's share.
	var list []shareView
	e.doAs(bob, "GET", "/api/shares", nil, &list)
	if len(list) != 0 {
		t.Fatalf("bob sees shares of another user: %+v", list)
	}
	if c := e.doAs(bob, "POST", "/api/shares/"+id+"/revoke", map[string]string{}, nil); c != 404 {
		t.Fatalf("bob revokes a foreign share: %d", c)
	}
	if c := e.doAs(bob, "DELETE", "/api/shares/"+id, nil, nil); c != 404 {
		t.Fatalf("bob deletes a foreign share: %d", c)
	}

	// Moving the guest cookie or the invitation token to Bob's id gets nowhere.
	guestTok := cookieValue(t, g, e.ts.URL, guestCookie)
	_, rest, _ := strings.Cut(guestTok, ".")
	bobID := e.account("bob").id
	forged := &http.Client{}
	for _, path := range []string{"/api/guest/me", "/api/guest/sftp/list?id=x"} {
		req, _ := http.NewRequest("GET", e.ts.URL+path, nil)
		req.AddCookie(&http.Cookie{Name: guestCookie, Value: bobID + "." + rest})
		res, err := forged.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 401 {
			t.Fatalf("forged guest cookie on %s: %d", path, res.StatusCode)
		}
	}
	_, tokRest, _ := strings.Cut(token, ".")
	before := e.mail.count()
	if c, _ := bcall(t, browser(t), "POST", e.ts.URL+"/api/guest/start", map[string]string{"token": bobID + "." + tokRest}); c != 200 || e.mail.count() != before {
		t.Fatalf("forged token must not send a code: %d", c)
	}
	// The guest cookie of the owner also does not open the owner's own API.
	if c, _ := bcall(t, g, "GET", e.ts.URL+"/api/hosts", nil); c != 401 {
		t.Fatalf("guest on owner API: %d", c)
	}
}

func TestAdminUsers(t *testing.T) {
	e := newEnv(t)
	bob, _ := e.signupCode("bob", bobKey)
	carol := e.signup("carol", unlockKey)
	bobUser, _ := e.srv.index.ByEmail(em("bob"))

	// Non-admins are refused everywhere.
	if c := e.doAs(bob, "GET", "/api/admin/users", nil, nil); c != 403 {
		t.Fatalf("bob list: %d", c)
	}
	if c := e.doAs(bob, "POST", "/api/admin/users/"+bobUser.ID+"/disable", map[string]string{}, nil); c != 403 {
		t.Fatalf("bob disable: %d", c)
	}
	if c := e.doAs(carol, "DELETE", "/api/admin/users/"+bobUser.ID, nil, nil); c != 403 {
		t.Fatalf("carol delete: %d", c)
	}

	var users []adminUserView
	if c := e.do("GET", "/api/admin/users", nil, &users); c != 200 || len(users) != 3 {
		t.Fatalf("admin list: %d %+v", c, users)
	}
	roles := map[string]string{}
	for _, u := range users {
		roles[u.Email] = u.Role
		if !u.Online {
			t.Errorf("%s should be online", u.Email)
		}
	}
	if roles[adminName] != "admin" || roles[em("bob")] != "user" || roles[em("carol")] != "user" {
		t.Fatalf("roles: %v", roles)
	}

	// You cannot disable or delete yourself.
	self, _ := e.srv.index.ByEmail(adminName)
	if c := e.do("POST", "/api/admin/users/"+self.ID+"/disable", map[string]string{}, nil); c != 400 {
		t.Fatalf("disable self: %d", c)
	}
	if c := e.do("DELETE", "/api/admin/users/"+self.ID, nil, nil); c != 400 {
		t.Fatalf("delete self: %d", c)
	}
	if c := e.do("DELETE", "/api/admin/users/nosuchid", nil, nil); c != 404 {
		t.Fatalf("delete unknown: %d", c)
	}

	// Disabling ends bob's sessions and blocks new logins with the usual error.
	if c := e.do("POST", "/api/admin/users/"+bobUser.ID+"/disable", map[string]string{}, nil); c != 200 {
		t.Fatalf("disable: %d", c)
	}
	if c := e.doAs(bob, "GET", "/api/hosts", nil, nil); c != 401 {
		t.Fatalf("disabled user keeps a session: %d", c)
	}
	if e.srv.runningAccount(bobUser.ID) != nil {
		t.Fatal("disabling must close the runtime")
	}
	_, code, body := e.login("bob", bobKey)
	if code != 401 || body["code"] != "badlogin" {
		t.Fatalf("disabled login: %d %v", code, body)
	}
	e.do("GET", "/api/admin/users", nil, &users)
	for _, u := range users {
		if u.Email == em("bob") && (!u.Disabled || u.Online) {
			t.Fatalf("bob must be listed as disabled and offline: %+v", u)
		}
	}
	if c := e.do("POST", "/api/admin/users/"+bobUser.ID+"/enable", map[string]string{}, nil); c != 200 {
		t.Fatalf("enable: %d", c)
	}
	bob2, code, _ := e.login("bob", bobKey)
	if code != 200 {
		t.Fatalf("login after enable: %d", code)
	}
	if c := e.doAs(bob2, "POST", "/api/hosts", map[string]any{"label": "x", "address": "10.0.0.2"}, nil); c != 201 {
		t.Fatalf("create host: %d", c)
	}

	// Deleting removes the sessions, the stored data and the recordings.
	recDir := e.srv.recDir(bobUser.Email)
	if err := os.MkdirAll(recDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(recDir, "x.cast"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c := e.do("DELETE", "/api/admin/users/"+bobUser.ID, nil, nil); c != 200 {
		t.Fatalf("delete: %d", c)
	}
	if c := e.doAs(bob2, "GET", "/api/hosts", nil, nil); c != 401 {
		t.Fatalf("deleted user keeps a session: %d", c)
	}
	for _, p := range []string{filepath.Join(e.root, "users", bobUser.Email), recDir} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s must be removed: %v", p, err)
		}
	}
	if _, ok := e.srv.index.ByEmail(em("bob")); ok {
		t.Fatal("bob must leave the index")
	}
	if _, code, _ := e.login("bob", bobKey); code != 401 {
		t.Fatalf("deleted login: %d", code)
	}
	// The name is free again, and carol is untouched.
	if _, code, _ := e.login("carol", unlockKey); code != 200 {
		t.Fatalf("carol login: %d", code)
	}
	if c := e.doAs(carol, "GET", "/api/hosts", nil, nil); c != 200 {
		t.Fatalf("carol session: %d", c)
	}
	e.signup("bob", unlockKey)
}

func TestServerAccessGating(t *testing.T) {
	e := newEnv(t)
	alice := e.signup("alice", unlockKey)

	// The admin may use the server's files and forwards.
	var s1 map[string]string
	if c := e.do("POST", "/api/sftp/open", map[string]any{"hostId": "local"}, &s1); c != 200 {
		t.Fatalf("admin local sftp: %d", c)
	}
	// A normal user may not: local files, or starting forwards.
	for _, id := range []string{"local", ""} {
		var out map[string]any
		if c := e.doAs(alice, "POST", "/api/sftp/open", map[string]any{"hostId": id}, &out); c != 403 || out["error"] == nil {
			t.Fatalf("user local sftp %q: %d %v", id, c, out)
		}
	}
	if c := e.doAs(alice, "POST", "/api/forwards/whatever/start", map[string]any{}, nil); c != 403 {
		t.Fatalf("user forward start: %d", c)
	}
	// The admin gets past the gate (404: no such rule).
	if c := e.do("POST", "/api/forwards/whatever/start", map[string]any{}, nil); c != 404 {
		t.Fatalf("admin forward start: %d", c)
	}
	// The account view tells the UI.
	var info map[string]any
	e.doAs(alice, "GET", "/api/info", nil, &info)
	if u, _ := info["user"].(map[string]any); u["serverAccess"] != false {
		t.Fatalf("alice info: %v", info)
	}

	// Autostart: a rule on a missing host fails for the admin (the error shows
	// in the status) and is skipped for the user.
	rule := map[string]any{"type": "dynamic", "hostId": "nohost", "bindPort": 1080, "autoStart": true}
	for _, c := range []*http.Client{e.c, alice} {
		if code := e.doAs(c, "POST", "/api/forwards", rule, nil); code != 201 {
			t.Fatalf("create rule: %d", code)
		}
	}
	relog := func(name, key string, c *http.Client) *http.Client {
		bcall(t, c, "POST", e.ts.URL+"/api/auth/logout", map[string]string{})
		n, code, _ := e.login(name, key)
		if code != 200 {
			t.Fatalf("relogin %s: %d", name, code)
		}
		return n
	}
	alice = relog("alice", unlockKey, alice)
	admin := relog(adminName, unlockKey, e.c)
	deadline := time.Now().Add(3 * time.Second)
	for {
		var status map[string]fwdStatus
		e.doAs(admin, "GET", "/api/forwards/status", nil, &status)
		if len(status) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("admin autostart did not run: %v", status)
		}
		time.Sleep(50 * time.Millisecond)
	}
	var status map[string]fwdStatus
	e.doAs(alice, "GET", "/api/forwards/status", nil, &status)
	if len(status) != 0 {
		t.Fatalf("autostart must be skipped for a normal user: %v", status)
	}
}

func TestUserServerAccessFlag(t *testing.T) {
	e := newTestServer(t, func(c *Config) { c.UserServerAccess = true })
	e.c = e.signup(adminName, unlockKey)
	alice := e.signup("alice", unlockKey)
	if c := e.doAs(alice, "POST", "/api/sftp/open", map[string]any{"hostId": "local"}, nil); c != 200 {
		t.Fatalf("user local sftp with the flag: %d", c)
	}
	if c := e.doAs(alice, "POST", "/api/forwards/whatever/start", map[string]any{}, nil); c != 404 {
		t.Fatalf("user forward start with the flag: %d", c)
	}
}

func TestRecoveryCodeResetsKey(t *testing.T) {
	e := newTestServer(t, nil)
	e.signup(adminName, unlockKey)
	alice, code1 := e.signupCode("alice", unlockKey)
	var host store.Host
	if c := e.doAs(alice, "POST", "/api/hosts", map[string]any{"label": "keep-me", "address": "10.0.0.5"}, &host); c != 201 {
		t.Fatalf("host: %d", c)
	}
	if c := e.doAs(alice, "POST", "/api/auth/logout", map[string]string{}, nil); c != 200 {
		t.Fatalf("logout: %d", c)
	}
	recoverWith := func(code, newKey string) (*http.Client, int, map[string]any) {
		c := browser(t)
		st, body := bcall(t, c, "POST", e.ts.URL+"/api/auth/recover", map[string]string{"email": "alice@example.com", "recoveryCode": code, "newKey": newKey})
		return c, st, body
	}

	// Wrong or malformed codes and weak keys are refused.
	other, _ := store.NewRecoveryCode()
	for name, tc := range map[string]struct{ code, key string }{
		"wrong code": {other, "brand-new-long-key"},
		"malformed":  {"not-a-code", "brand-new-long-key"},
		"short key":  {code1, "short"},
	} {
		if _, st, _ := recoverWith(tc.code, tc.key); st != 401 && st != 400 {
			t.Fatalf("%s: got %d", name, st)
		}
	}
	if _, st, _ := e.login("alice", "brand-new-long-key"); st != 401 {
		t.Fatalf("a refused recovery must not change the key: %d", st)
	}

	// The right code, typed loosely, sets a new key, logs in and rotates the code.
	loose := strings.ToLower(strings.ReplaceAll(code1, "-", " "))
	c, st, body := recoverWith(loose, "brand-new-long-key")
	code2, _ := body["recoveryCode"].(string)
	if st != 200 || code2 == "" || code2 == code1 {
		t.Fatalf("recover: %d %v", st, body)
	}
	var hosts []store.Host
	if code := e.doAs(c, "GET", "/api/hosts", nil, &hosts); code != 200 || len(hosts) != 1 || hosts[0].Label != "keep-me" {
		t.Fatalf("data must survive a recovery: %d %+v", code, hosts)
	}
	if _, st, _ := e.login("alice", unlockKey); st != 401 {
		t.Fatalf("old key must stop working: %d", st)
	}
	if _, st, _ := e.login("alice", "brand-new-long-key"); st != 200 {
		t.Fatalf("new key: %d", st)
	}
	// The used code is dead; the new one works.
	if _, st, _ := recoverWith(code1, "yet-another-long-key"); st != 401 {
		t.Fatalf("used recovery code: %d", st)
	}
	if _, st, _ := recoverWith(code2, "yet-another-long-key"); st != 200 {
		t.Fatalf("rotated recovery code: %d", st)
	}
}

func TestSessionsEndOnKeyChangeAndRelogin(t *testing.T) {
	e := newTestServer(t, nil)
	e.signup(adminName, unlockKey)
	first := e.signup("alice", unlockKey)
	second, st, _ := e.login("alice", unlockKey)
	if st != 200 {
		t.Fatalf("second login: %d", st)
	}
	if c := e.doAs(first, "GET", "/api/hosts", nil, nil); c != 200 {
		t.Fatalf("first session before key change: %d", c)
	}
	body := map[string]string{"current": unlockKey, "new": "brand-new-long-key"}
	if c := e.doAs(second, "POST", "/api/account/key", body, nil); c != 200 {
		t.Fatalf("change key: %d", c)
	}
	if c := e.doAs(first, "GET", "/api/hosts", nil, nil); c != 401 {
		t.Fatalf("other sessions must end after a key change: %d", c)
	}
	if c := e.doAs(second, "GET", "/api/hosts", nil, nil); c != 200 {
		t.Fatalf("the session that changed the key must stay: %d", c)
	}

	// Logging in again with a live cookie ends the old session, so one logout
	// closes the runtime.
	if c := e.doAs(second, "POST", "/api/auth/login", map[string]string{"email": "alice@example.com", "key": "brand-new-long-key"}, nil); c != 200 {
		t.Fatalf("relogin: %d", c)
	}
	if c := e.doAs(second, "POST", "/api/auth/logout", map[string]string{}, nil); c != 200 {
		t.Fatalf("logout: %d", c)
	}
	e.srv.mu.Lock()
	n := len(e.srv.running)
	e.srv.mu.Unlock()
	if n != 1 { // only the admin remains
		t.Fatalf("running accounts after logout: %d", n)
	}
}

func TestChangeKeyAndRegenerateRecovery(t *testing.T) {
	e := newTestServer(t, nil)
	e.signup(adminName, unlockKey)
	alice, code1 := e.signupCode("alice", unlockKey)

	if c := e.doAs(alice, "POST", "/api/account/key", map[string]string{"current": "wrong-current-key", "new": "new-long-key-1234"}, nil); c != 401 {
		t.Fatalf("wrong current key: %d", c)
	}
	if c := e.doAs(alice, "POST", "/api/account/key", map[string]string{"current": unlockKey, "new": "short"}, nil); c != 400 {
		t.Fatalf("short new key: %d", c)
	}
	if c := e.doAs(alice, "POST", "/api/account/key", map[string]string{"current": unlockKey, "new": "new-long-key-1234"}, nil); c != 200 {
		t.Fatalf("change key: %d", c)
	}
	if _, st, _ := e.login("alice", unlockKey); st != 401 {
		t.Fatalf("old key after change: %d", st)
	}
	if _, st, _ := e.login("alice", "new-long-key-1234"); st != 200 {
		t.Fatalf("new key after change: %d", st)
	}
	// The open session keeps working.
	if c := e.doAs(alice, "GET", "/api/hosts", nil, nil); c != 200 {
		t.Fatalf("session after key change: %d", c)
	}

	// Regenerating the recovery code needs the key and invalidates the old code.
	if c := e.doAs(alice, "POST", "/api/account/recovery", map[string]string{"key": "wrong-current-key"}, nil); c != 401 {
		t.Fatalf("recovery with a wrong key: %d", c)
	}
	var out map[string]any
	if c := e.doAs(alice, "POST", "/api/account/recovery", map[string]string{"key": "new-long-key-1234"}, &out); c != 200 {
		t.Fatalf("regenerate: %d", c)
	}
	code2, _ := out["recoveryCode"].(string)
	if code2 == "" || code2 == code1 {
		t.Fatalf("new code: %q", code2)
	}
	st, _ := bcall(t, browser(t), "POST", e.ts.URL+"/api/auth/recover", map[string]string{"email": "alice@example.com", "recoveryCode": code1, "newKey": "other-long-key-123"})
	if st != 401 {
		t.Fatalf("old recovery code after regenerate: %d", st)
	}
	st, _ = bcall(t, browser(t), "POST", e.ts.URL+"/api/auth/recover", map[string]string{"email": "alice@example.com", "recoveryCode": code2, "newKey": "other-long-key-123"})
	if st != 200 {
		t.Fatalf("new recovery code: %d", st)
	}
}
