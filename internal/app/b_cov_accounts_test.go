package app

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"termiyou/internal/store"
)

const bcovKey = "correct horse battery"

func bcovPost(t *testing.T, e *tenv, c *http.Client, path, body string) (int, string) {
	t.Helper()
	code, _, out := rawReq(t, c, "POST", e.ts.URL+path, strings.NewReader(body), "application/json")
	return code, string(out)
}

func TestBCovBadJSON(t *testing.T) {
	e := newEnv(t)
	for _, p := range []string{
		"/api/auth/signup", "/api/auth/login", "/api/auth/recover", "/api/auth/site",
		"/api/account/key", "/api/account/recovery", "/api/hosts", "/api/forwards",
		"/api/groups",
	} {
		if code, out := bcovPost(t, e, e.c, p, "{"); code != 400 || !strings.Contains(out, "invalid JSON") {
			t.Errorf("POST %s: %d %s", p, code, out)
		}
	}
	for _, p := range []string{"/api/settings", "/api/workspace", "/api/hosts/x"} {
		code, _, out := rawReq(t, e.c, "PUT", e.ts.URL+p, strings.NewReader("{"), "application/json")
		if code != 400 {
			t.Errorf("PUT %s: %d %s", p, code, out)
		}
	}
}

func TestBCovAuthStatusLegacyVault(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "vault.json"), []byte(legacyVault), 0o600); err != nil {
		t.Fatal(err)
	}
	e := newTestServerAt(t, root, nil)
	code, body := bcall(t, browser(t), "GET", e.ts.URL+"/api/auth", nil)
	if code != 200 || body["legacyVault"] != true || body["setupRequired"] != true {
		t.Fatalf("status: %d %v", code, body)
	}
}

func TestBCovSignupFailures(t *testing.T) {
	e, fp := bcovServer(t, nil)
	c := browser(t)
	signup := map[string]string{"email": "a@example.com", "key": bcovKey}

	fp.legacyLoad.Store(true)
	if code, body := bcall(t, c, "POST", e.ts.URL+"/api/auth/signup", signup); code != 500 {
		t.Fatalf("legacy load failure: %d %v", code, body)
	}
	fp.legacyLoad.Store(false)

	fp.indexSave.Store(true)
	if code, body := bcall(t, c, "POST", e.ts.URL+"/api/auth/signup", signup); code != 500 {
		t.Fatalf("index save failure: %d %v", code, body)
	}
	fp.indexSave.Store(false)

	// A failing keys.json write rolls the new user back.
	fp.keysSave.Store(true)
	if code, body := bcall(t, c, "POST", e.ts.URL+"/api/auth/signup", signup); code != 500 {
		t.Fatalf("keys save failure: %d %v", code, body)
	}
	fp.keysSave.Store(false)
	if n := e.srv.index.Count(); n != 0 {
		t.Fatalf("user not rolled back: %d", n)
	}

	// A failing vault write: the account cannot be opened.
	fp.vaultSave.Store(true)
	code, body := bcall(t, c, "POST", e.ts.URL+"/api/auth/signup", signup)
	fp.vaultSave.Store(false)
	if code != 500 {
		t.Fatalf("vault save failure: %d %v", code, body)
	}
	// Whatever state it left, a fresh sign-up of another name works.
	if code, body := bcall(t, c, "POST", e.ts.URL+"/api/auth/signup", map[string]string{"email": "b@example.com", "key": bcovKey}); code != 201 {
		t.Fatalf("signup after failures: %d %v", code, body)
	}
}

func TestBCovSignupLegacyMigrationFailure(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "vault.json"), []byte(legacyVault), 0o600); err != nil {
		t.Fatal(err)
	}
	e2 := newTestServerAt(t, root, func(c *Config) {
		c.Provider = &bcovProv{FileProvider: c.Provider.(*store.FileProvider)}
		c.Provider.(*bcovProv).keysSave.Store(true)
	})
	code, body := bcall(t, browser(t), "POST", e2.ts.URL+"/api/auth/signup", map[string]string{"email": "a@example.com", "key": bcovKey})
	if code != 500 {
		t.Fatalf("migration with failing keys save: %d %v", code, body)
	}
	if e2.srv.index.Count() != 0 {
		t.Fatal("user must be rolled back")
	}
}

func TestBCovSignupEncryptedLegacyWrongKey(t *testing.T) {
	root := t.TempDir()
	p, err := store.NewFileProvider(root, "")
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(t.Context(), p.Legacy(), "legacy-secret-key")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Update(func(v *store.Vault) error { v.Hosts = append(v.Hosts, store.Host{Label: "x"}); return nil }); err != nil {
		t.Fatal(err)
	}
	e := newTestServerAt(t, root, nil)
	code, body := bcall(t, browser(t), "POST", e.ts.URL+"/api/auth/signup", map[string]string{"email": "a@example.com", "key": "not the key"})
	if code != 401 || body["code"] != "badkey" {
		t.Fatalf("wrong legacy key: %d %v", code, body)
	}
	code, body = bcall(t, browser(t), "POST", e.ts.URL+"/api/auth/signup", map[string]string{"email": "a@example.com", "key": "legacy-secret-key"})
	if code != 201 || body["migrated"] != true {
		t.Fatalf("legacy key: %d %v", code, body)
	}
}

func TestBCovLoginFailures(t *testing.T) {
	e, fp := bcovServer(t, nil)
	e.c = e.signup("a@example.com", bcovKey)
	login := func(key string) (int, map[string]any) {
		return bcall(t, browser(t), "POST", e.ts.URL+"/api/auth/login", map[string]string{"email": "a@example.com", "key": key})
	}

	fp.keysLoad.Store(true)
	if code, body := login(bcovKey); code != 500 {
		t.Fatalf("keys load failure: %d %v", code, body)
	}
	fp.keysLoad.Store(false)

	// A fresh login must open the vault, which fails.
	e.srv.dropUser(e.account("a@example.com").id)
	fp.vaultLoad.Store(true)
	if code, body := login(bcovKey); code != 500 {
		t.Fatalf("vault load failure: %d %v", code, body)
	}
	fp.vaultLoad.Store(false)

	// keys.json missing: another instance has not written it yet.
	u, _ := e.srv.index.ByEmail("a@example.com")
	kp := filepath.Join(e.root, "users", u.Email, "keys.json")
	data, err := os.ReadFile(kp)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(kp); err != nil {
		t.Fatal(err)
	}
	if code, body := login(bcovKey); code != 401 || body["code"] != "badlogin" {
		t.Fatalf("missing keys: %d %v", code, body)
	}
	if err := os.WriteFile(kp, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _ := login(bcovKey); code != 200 {
		t.Fatalf("login after restore: %d", code)
	}
	// Empty key and unknown user are indistinguishable from a wrong key.
	if code, body := login(""); code != 401 || body["code"] != "badlogin" {
		t.Fatalf("empty key: %d %v", code, body)
	}
	code, body := bcall(t, browser(t), "POST", e.ts.URL+"/api/auth/login", map[string]string{"email": "nobody@example.com", "key": "x"})
	if code != 401 || body["code"] != "badlogin" {
		t.Fatalf("unknown user: %d %v", code, body)
	}
}

func TestBCovLoginLockout(t *testing.T) {
	e := newTestServer(t, nil)
	e.signup("a@example.com", bcovKey)
	e.srv.failLimit = 2
	var last int
	var body map[string]any
	for i := 0; i < 3; i++ {
		_, last, body = e.login("a@example.com", "wrong key here")
	}
	if last != 429 || body["code"] != "throttled" {
		t.Fatalf("expected throttle, got %d %v", last, body)
	}
	// Recovery has its own counters and is throttled the same way.
	e.srv.failLimit = 1
	for i := 0; i < 2; i++ {
		last, body = bcall(t, browser(t), "POST", e.ts.URL+"/api/auth/recover",
			map[string]string{"email": "a@example.com", "recoveryCode": "nope", "newKey": bcovKey + "2"})
	}
	if last != 429 {
		t.Fatalf("recover throttle: %d %v", last, body)
	}
}

func TestBCovStartSessionRaces(t *testing.T) {
	e, fp := bcovServer(t, nil)
	e.signup(adminName, bcovKey)
	e.c = e.signup("a@example.com", bcovKey)
	u, _ := e.srv.index.ByEmail("a@example.com")
	master := e.account("a@example.com").master
	e.srv.dropUser(u.ID)

	// The user is disabled between the key check and the session start.
	if err := e.srv.index.SetDisabled(u.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.srv.startSession(u, master); err != errAccountGone {
		t.Fatalf("disabled user: %v", err)
	}
	if e.srv.runningAccount(u.ID) != nil {
		t.Fatal("runtime left behind")
	}
	if err := e.srv.index.SetDisabled(u.ID, false); err != nil {
		t.Fatal(err)
	}
	// A wrong master secret cannot open the vault.
	if _, _, err := e.srv.startSession(u, "wrong master"); err == nil {
		t.Fatal("wrong master must fail")
	}
	fp.vaultLoad.Store(true)
	if _, _, err := e.srv.startSession(u, master); err == nil {
		t.Fatal("vault load failure must fail")
	}
	fp.vaultLoad.Store(false)
	// An already running account of a disabled user is refused too.
	tok, _, err := e.srv.startSession(u, master)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.srv.index.SetDisabled(u.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.srv.startSession(u, master); err != errAccountGone {
		t.Fatalf("running disabled user: %v", err)
	}
	e.srv.endSession(tok)
	e.srv.endSession("no such token") // no-op
}

func TestBCovSessionForExpiry(t *testing.T) {
	e := newTestServer(t, nil)
	c := e.signup("a@example.com", bcovKey)
	if code := e.doAs(c, "GET", "/api/hosts", nil, nil); code != 200 {
		t.Fatalf("hosts: %d", code)
	}
	e.srv.mu.Lock()
	for _, s := range e.srv.sessions {
		s.last = time.Now().Add(-2 * sessionIdle)
	}
	e.srv.mu.Unlock()
	if code := e.doAs(c, "GET", "/api/hosts", nil, nil); code != 401 {
		t.Fatalf("idle session: %d", code)
	}
	if len(e.srv.sessions) != 0 || len(e.srv.running) != 0 {
		t.Fatal("expired session must be dropped")
	}
	// A cookie for a session whose runtime vanished is refused.
	c = e.signup("b@example.com", bcovKey)
	u, _ := e.srv.index.ByEmail("b@example.com")
	e.srv.mu.Lock()
	delete(e.srv.running, u.ID)
	e.srv.mu.Unlock()
	if code := e.doAs(c, "GET", "/api/hosts", nil, nil); code != 401 {
		t.Fatalf("session without runtime: %d", code)
	}
}

func TestBCovSweepAndDummy(t *testing.T) {
	e := newTestServer(t, nil)
	s := e.srv
	s.initDummy()
	s.dummyKeys = nil
	s.dummyUnlock("") // no dummy keys: returns early
	s.dummyOnce = sync.Once{}
	s.dummyUnlock("") // empty secret falls back to "x"
	if s.dummyKeys == nil {
		t.Fatal("dummy keys not created")
	}
	// failState: the doubling delay is capped at 15 minutes.
	f := &failState{}
	for i := 0; i < 30; i++ {
		f.hit(2, time.Second)
	}
	if d := time.Until(f.until); d > 15*time.Minute || d < 14*time.Minute {
		t.Fatalf("lockout %v", d)
	}
	// A long lockout wins over the shorter one of the other counter.
	s.fails["~x"] = &failState{until: time.Now().Add(time.Hour), last: time.Now()}
	if w := s.admit("x", "1.2.3.4", true); w < 59*time.Minute {
		t.Fatalf("admit wait %v", w)
	}
}

func TestBCovRecoverFailures(t *testing.T) {
	e, fp := bcovServer(t, nil)
	_, rc := e.signupCode("a@example.com", bcovKey)
	rec := func(email, code, key string) (int, map[string]any) {
		return bcall(t, browser(t), "POST", e.ts.URL+"/api/auth/recover",
			map[string]string{"email": email, "recoveryCode": code, "newKey": key})
	}
	if code, body := rec("a@example.com", rc, "short"); code != 400 {
		t.Fatalf("short key: %d %v", code, body)
	}
	if code, body := rec("nobody@example.com", rc, bcovKey+"2"); code != 401 || body["code"] != "badlogin" {
		t.Fatalf("unknown user: %d %v", code, body)
	}
	if code, body := rec("a@example.com", "wrong-code", bcovKey+"2"); code != 401 {
		t.Fatalf("wrong code: %d %v", code, body)
	}
	fp.keysLoad.Store(true)
	if code, body := rec("a@example.com", rc, bcovKey+"2"); code != 500 {
		t.Fatalf("keys load: %d %v", code, body)
	}
	fp.keysLoad.Store(false)
	fp.keysSave.Store(true)
	if code, body := rec("a@example.com", rc, bcovKey+"2"); code != 500 {
		t.Fatalf("keys save: %d %v", code, body)
	}
	fp.keysSave.Store(false)
	// The runtime of the signed-up session cannot be reopened.
	u, _ := e.srv.index.ByEmail("a@example.com")
	e.srv.dropUser(u.ID)
	fp.vaultLoad.Store(true)
	if code, body := rec("a@example.com", rc, bcovKey+"2"); code != 500 {
		t.Fatalf("vault load: %d %v", code, body)
	}
	fp.vaultLoad.Store(false)
}

func TestBCovAccountKeyAndRecoveryFailures(t *testing.T) {
	e, fp := bcovServer(t, nil)
	c := e.signup("a@example.com", bcovKey)
	e.srv.failLimit = 100
	post := func(path string, body any) (int, map[string]any) {
		return bcall(t, c, "POST", e.ts.URL+path, body)
	}
	if code, body := post("/api/account/key", map[string]string{"current": bcovKey, "new": "x"}); code != 400 {
		t.Fatalf("short new key: %d %v", code, body)
	}
	if code, body := post("/api/account/key", map[string]string{"current": "wrong", "new": bcovKey + "2"}); code != 401 || body["code"] != "badkey" {
		t.Fatalf("wrong current: %d %v", code, body)
	}
	if code, body := post("/api/account/recovery", map[string]string{"key": "wrong"}); code != 401 || body["code"] != "badkey" {
		t.Fatalf("wrong key: %d %v", code, body)
	}
	fp.keysLoad.Store(true)
	if code, body := post("/api/account/key", map[string]string{"current": bcovKey, "new": bcovKey + "2"}); code != 500 {
		t.Fatalf("key load: %d %v", code, body)
	}
	if code, body := post("/api/account/recovery", map[string]string{"key": bcovKey}); code != 500 {
		t.Fatalf("recovery load: %d %v", code, body)
	}
	fp.keysLoad.Store(false)
	fp.keysSave.Store(true)
	if code, body := post("/api/account/key", map[string]string{"current": bcovKey, "new": bcovKey + "2"}); code != 500 {
		t.Fatalf("key save: %d %v", code, body)
	}
	if code, body := post("/api/account/recovery", map[string]string{"key": bcovKey}); code != 500 {
		t.Fatalf("recovery save: %d %v", code, body)
	}
	fp.keysSave.Store(false)
	// Throttling of both endpoints.
	e.srv.failLimit = 1
	e.srv.fails = map[string]*failState{}
	post("/api/account/key", map[string]string{"current": "wrong", "new": bcovKey + "2"})
	if code, body := post("/api/account/key", map[string]string{"current": bcovKey, "new": bcovKey + "2"}); code != 429 {
		t.Fatalf("key throttle: %d %v", code, body)
	}
	if code, body := post("/api/account/recovery", map[string]string{"key": bcovKey}); code != 429 {
		t.Fatalf("recovery throttle: %d %v", code, body)
	}
}

func TestBCovAdminDeleteFailures(t *testing.T) {
	e, fp := bcovServer(t, nil)
	e.c = e.signup(adminName, bcovKey)
	e.signup("bob@example.com", bcovKey)
	bob, _ := e.srv.index.ByEmail("bob@example.com")

	if code := e.do("DELETE", "/api/admin/users/nope", nil, nil); code != 404 {
		t.Fatalf("unknown user: %d", code)
	}
	fp.indexSave.Store(true)
	if code := e.do("DELETE", "/api/admin/users/"+bob.ID, nil, nil); code != 400 {
		t.Fatalf("index save: %d", code)
	}
	if code := e.do("POST", "/api/admin/users/"+bob.ID+"/disable", nil, nil); code != 400 {
		t.Fatalf("disable with failing index: %d", code)
	}
	fp.indexSave.Store(false)
	fp.removeUser.Store(true)
	var out map[string]any
	if code := e.do("DELETE", "/api/admin/users/"+bob.ID, nil, &out); code != 500 {
		t.Fatalf("remove failure: %d %v", code, out)
	}
	bcovContains(t, out, "error", "could not be deleted")
	if _, ok := e.srv.index.ByID(bob.ID); ok {
		t.Fatal("user must be gone from the index")
	}
}

func TestBCovAdminDeleteRecordingsDirError(t *testing.T) {
	e := newTestServer(t, nil)
	e.c = e.signup(adminName, bcovKey)
	e.signup("bob@example.com", bcovKey)
	bob, _ := e.srv.index.ByEmail("bob@example.com")
	dir := e.srv.recDir(bob.Email)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "x"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := e.do("DELETE", "/api/admin/users/"+bob.ID, nil, nil); code != 200 {
		t.Fatalf("delete: %d", code)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("recordings must be removed: %v", err)
	}
}
