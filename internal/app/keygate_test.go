package app

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"termiyou/internal/store"
)

// do sends a request straight to the handler so Host and RemoteAddr can be chosen.
func do(srv *Server, method, host, remote, path, body string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://"+host+path, strings.NewReader(body))
	req.RemoteAddr = remote
	req.Header.Set("X-Termiyou", "1")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func sessionCookieOf(rec *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie && c.Value != "" {
			return c
		}
	}
	return nil
}

func TestHostCheckWithoutPassword(t *testing.T) {
	srv := newTestServer(t, func(c *Config) {
		c.PublicURL = "https://vault.example.com"
		c.AllowedHosts = []string{"MyPC.local"}
	}).srv
	cases := map[string]int{
		"127.0.0.1:8000":         200,
		"localhost:8000":         200,
		"192.168.1.20:8000":      200, // IP literal: DNS rebinding needs a name
		"vault.example.com":      200, // PublicURL host
		"mypc.local:8000":        200, // allowed hosts setting, case-insensitive
		"evil.example.net":       403,
		"evil.example.net:8000":  403,
		"vault.example.com.evil": 403,
	}
	for host, want := range cases {
		if got := do(srv, "GET", host, "10.0.0.5:1234", "/", "", nil).Code; got != want {
			t.Errorf("Host %q: got %d want %d", host, got, want)
		}
	}
	// Without allowed hosts any Host is accepted.
	open := newTestServer(t, func(c *Config) { c.PublicURL = "https://vault.example.com" }).srv
	for _, host := range []string{"evil.example.net", "termiyou.example.org:8000", "vault.example.com"} {
		if got := do(open, "GET", host, "10.0.0.5:1234", "/", "", nil).Code; got != 200 {
			t.Errorf("open Host %q: got %d want 200", host, got)
		}
	}
}

func TestFirstAccountFromAnywhere(t *testing.T) {
	e := newTestServer(t, nil)
	srv := e.srv
	body := `{"email": "root@example.com","key":"` + unlockKey + `"}`

	// The auth status of a remote browser offers the setup.
	rec := do(srv, "GET", "192.168.1.20:8000", "192.168.1.30:5555", "/api/auth", "", nil)
	if !strings.Contains(rec.Body.String(), `"setupRequired":true`) || strings.Contains(rec.Body.String(), "setupAllowed") {
		t.Fatalf("remote auth status: %s", rec.Body.String())
	}

	// A remote client creates the first account, which is the admin.
	rec = do(srv, "POST", "192.168.1.20:8000", "192.168.1.30:5555", "/api/auth/signup", body, map[string]string{"X-Forwarded-For": "203.0.113.9"})
	if rec.Code != 201 || !strings.Contains(rec.Body.String(), `"role":"admin"`) {
		t.Fatalf("remote create: %d %s", rec.Code, rec.Body.String())
	}

	// Afterwards a remote browser signs up as a normal user and logs in.
	rec = do(srv, "POST", "192.168.1.20:8000", "192.168.1.30:5555", "/api/auth/signup",
		`{"email": "remote@example.com","key":"`+unlockKey+`"}`, nil)
	if rec.Code != 201 || !strings.Contains(rec.Body.String(), `"role":"user"`) {
		t.Fatalf("remote sign-up: %d %s", rec.Code, rec.Body.String())
	}
	rec = do(srv, "POST", "192.168.1.20:8000", "192.168.1.30:5555", "/api/auth/login",
		`{"email": "remote@example.com","key":"`+unlockKey+`"}`, nil)
	cookie := sessionCookieOf(rec)
	if rec.Code != 200 || cookie == nil {
		t.Fatalf("remote login: %d %s", rec.Code, rec.Body.String())
	}
	if rec = do(srv, "GET", "192.168.1.20:8000", "192.168.1.30:5555", "/api/hosts", "", nil); rec.Code != 401 {
		t.Fatalf("remote without cookie: %d", rec.Code)
	}
	if rec = do(srv, "GET", "192.168.1.20:8000", "192.168.1.30:5555", "/api/hosts", "", map[string]string{"Cookie": cookie.String()}); rec.Code != 200 {
		t.Fatalf("remote with cookie: %d", rec.Code)
	}
}

func TestSignupClosedAndMaxUsers(t *testing.T) {
	// Closed: the first local account is still allowed, later ones are not.
	e := newTestServer(t, func(c *Config) { c.SignupClosed = true })
	e.signup("admin", unlockKey)
	code, body := bcall(t, browser(t), "POST", e.ts.URL+"/api/auth/signup", map[string]string{"email": "late@example.com", "key": unlockKey})
	if code != 403 || body["code"] != "signupclosed" {
		t.Fatalf("closed sign-up: %d %v", code, body)
	}
	if _, body = bcall(t, browser(t), "GET", e.ts.URL+"/api/auth", nil); body["signupOpen"] != false {
		t.Fatalf("status must report closed sign-up: %v", body)
	}
	// The admin can still log in.
	if _, code, _ := e.login("admin", unlockKey); code != 200 {
		t.Fatalf("login: %d", code)
	}

	e = newTestServer(t, func(c *Config) { c.MaxUsers = 2 })
	e.signup("admin", unlockKey)
	e.signup("second", unlockKey)
	code, body = bcall(t, browser(t), "POST", e.ts.URL+"/api/auth/signup", map[string]string{"email": "third@example.com", "key": unlockKey})
	if code != 403 || body["code"] != "maxusers" {
		t.Fatalf("max users: %d %v", code, body)
	}
	if e.srv.UserCount() != 2 {
		t.Fatalf("users: %d", e.srv.UserCount())
	}

	// Open sign-up is the default.
	e = newTestServer(t, nil)
	e.signup("admin", unlockKey)
	if _, body = bcall(t, browser(t), "GET", e.ts.URL+"/api/auth", nil); body["signupOpen"] != true {
		t.Fatalf("sign-up must be open by default: %v", body)
	}
}

// With file storage several accounts work, each in its own folder named by
// its email.
func TestMultipleLocalAccounts(t *testing.T) {
	e := newTestServer(t, nil)
	const adminKey, bobKey = "admins-own-long-key", "bobs-own-long-key"
	admin := e.signup(adminName, adminKey)
	bob := e.signup("bob@example.com", bobKey)

	for _, email := range []string{"admin@example.com", "bob@example.com"} {
		for _, name := range []string{"vault.json", "keys.json"} {
			p := filepath.Join(e.root, "users", email, name)
			if st, err := os.Stat(p); err != nil || st.IsDir() {
				t.Fatalf("missing %s: %v", p, err)
			}
		}
	}

	// Each account opens only with its own key.
	if _, code, _ := e.login(adminName, bobKey); code != 401 {
		t.Fatalf("admin with bob's key: %d", code)
	}
	if _, code, _ := e.login("bob@example.com", adminKey); code != 401 {
		t.Fatalf("bob with admin's key: %d", code)
	}
	if _, code, _ := e.login(adminName, adminKey); code != 200 {
		t.Fatalf("admin login: %d", code)
	}
	if _, code, _ := e.login("bob@example.com", bobKey); code != 200 {
		t.Fatalf("bob login: %d", code)
	}

	// Data of one account is not visible to the other.
	var h store.Host
	if c := e.doAs(bob, "POST", "/api/hosts", map[string]any{"label": "bobs-box", "address": "10.9.9.9", "username": "b"}, &h); c != 201 {
		t.Fatalf("bob host: %d", c)
	}
	var adminHosts []store.Host
	if c := e.doAs(admin, "GET", "/api/hosts", nil, &adminHosts); c != 200 || len(adminHosts) != 0 {
		t.Fatalf("admin must not see bob's host: %d %v", c, adminHosts)
	}
	var bobHosts []store.Host
	if c := e.doAs(bob, "GET", "/api/hosts", nil, &bobHosts); c != 200 || len(bobHosts) != 1 {
		t.Fatalf("bob hosts: %d %v", c, bobHosts)
	}

	// Path-like or malformed emails are refused before anything is created.
	for _, bad := range []string{"../x@example.com", "a/b@example.com", "no-at-sign", "a@b@example.com", "x@example..com", `a\b@example.com`} {
		code, _ := bcall(t, browser(t), "POST", e.ts.URL+"/api/auth/signup", map[string]string{"email": bad, "key": unlockKey})
		if code != 400 {
			t.Errorf("signup %q: %d, want 400", bad, code)
		}
	}
	if e.srv.UserCount() != 2 {
		t.Fatalf("users: %d", e.srv.UserCount())
	}
}
func TestSignupRateLimit(t *testing.T) {
	e := newTestServer(t, nil)
	e.srv.signupIPMax = 3
	e.signup("admin", unlockKey)
	e.signup("one", unlockKey)
	e.signup("two", unlockKey)
	code, _ := bcall(t, browser(t), "POST", e.ts.URL+"/api/auth/signup", map[string]string{"email": "three@example.com", "key": unlockKey})
	if code != 429 {
		t.Fatalf("sign-up rate limit: %d", code)
	}
}

func TestWrongKeyLockoutPerUser(t *testing.T) {
	e := newTestServer(t, nil)
	e.signup("alice", unlockKey)
	e.signup("bob", unlockKey)
	srv := e.srv
	srv.failLimit = 3
	srv.lockBase = time.Hour
	try := func(name, key string) *httptest.ResponseRecorder {
		return do(srv, "POST", "10.0.0.8:8000", "10.0.0.9:5555", "/api/auth/login", `{"email":"`+em(name)+`","key":"`+key+`"}`, nil)
	}
	for i := 0; i < 3; i++ {
		if rec := try("alice", "the-wrong-key-123"); rec.Code != 401 {
			t.Fatalf("wrong key %d: %d %s", i, rec.Code, rec.Body.String())
		}
	}
	rec := try("alice", unlockKey)
	if rec.Code != 429 || rec.Header().Get("Retry-After") == "" || !strings.Contains(rec.Body.String(), "throttled") {
		t.Fatalf("locked out, even for the right key: %d %s", rec.Code, rec.Body.String())
	}
	if sessionCookieOf(rec) != nil {
		t.Fatal("no session during lockout")
	}
	// Another user is not affected by alice's failures.
	if rec = try("bob", unlockKey); rec.Code != 200 {
		t.Fatalf("bob must not be locked out: %d %s", rec.Code, rec.Body.String())
	}
	// Lockout ends, the right key works and clears the counter.
	srv.failMu.Lock()
	srv.fails[em("alice")+"|10.0.0.9"].until = time.Time{}
	srv.failMu.Unlock()
	if rec = try("alice", unlockKey); rec.Code != 200 {
		t.Fatalf("after lockout: %d %s", rec.Code, rec.Body.String())
	}
	srv.failMu.Lock()
	_, kept := srv.fails[em("alice")+"|10.0.0.9"]
	srv.failMu.Unlock()
	if kept {
		t.Fatal("counter not reset after a correct key")
	}

	// Names that do not exist share one limiter per client, so guessing names is throttled too.
	for i := 0; i < 3; i++ {
		if rec = try("ghost"+itoa(i), "whatever-key-12345"); rec.Code != 401 {
			t.Fatalf("unknown name %d: %d", i, rec.Code)
		}
	}
	if rec = try("ghost9", "whatever-key-12345"); rec.Code != 429 {
		t.Fatalf("unknown names must be throttled: %d", rec.Code)
	}
}

func TestLockoutDoesNotBlockOtherClients(t *testing.T) {
	e := newTestServer(t, nil)
	e.signup("alice", unlockKey)
	srv := e.srv
	srv.failLimit = 2
	srv.lockBase = time.Hour
	login := func(ip, key string) *httptest.ResponseRecorder {
		return do(srv, "POST", "10.0.0.8:8000", ip, "/api/auth/login", `{"email": "alice@example.com","key":"`+key+`"}`, nil)
	}
	for i := 0; i < 2; i++ {
		login("10.0.0.50:1", "the-wrong-key-123")
	}
	if rec := login("10.0.0.50:1", unlockKey); rec.Code != 429 {
		t.Fatalf("attacker must be locked out: %d", rec.Code)
	}
	if rec := login("10.0.0.60:1", unlockKey); rec.Code != 200 {
		t.Fatalf("the real user from another address must still log in: %d %s", rec.Code, rec.Body.String())
	}
}

func TestInvitationVolumeIsCapped(t *testing.T) {
	e := newGuestEnv(t)
	for i := 0; i < maxInvitesPerHour; i++ {
		e.share("guest@example.com", true, "")
	}
	code, _ := e.ownerJSON("POST", "/api/shares", map[string]any{
		"hostId": e.host.ID, "email": "guest@example.com", "terminal": true,
	}, nil)
	if code != 429 {
		t.Fatalf("invitation beyond the hourly cap: %d", code)
	}
}

func TestSharingNeedsMailerAndURL(t *testing.T) {
	m := &fakeMailer{}
	if (&Server{cfg: Config{PublicURL: testPublicURL}}).sharingEnabled() {
		t.Fatal("sharing must need a mailer")
	}
	if (&Server{cfg: Config{Mailer: m}}).sharingEnabled() {
		t.Fatal("sharing must need a public URL")
	}
	if !(&Server{cfg: Config{Mailer: m, PublicURL: testPublicURL}}).sharingEnabled() {
		t.Fatal("mailer and public URL must enable sharing")
	}
}
