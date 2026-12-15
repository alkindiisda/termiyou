package app

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"termiyou/internal/recording"
	"termiyou/internal/store"
)

const unlockKey = "a-long-unlock-key"

// laxJar stores Secure cookies like any other. The test server speaks plain
// HTTP, but guest cookies are Secure when the public URL is https.
type laxJar struct{ *cookiejar.Jar }

func (j laxJar) SetCookies(u *url.URL, cs []*http.Cookie) {
	for _, c := range cs {
		c.Secure = false
	}
	j.Jar.SetCookies(u, cs)
}

// browser is a minimal client with its own cookie jar.
func browser(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Jar: laxJar{jar}}
}

func bcall(t *testing.T, c *http.Client, method, url string, body any) (int, map[string]any) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, url, rd)
	req.Header.Set("X-Termiyou", "1")
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return res.StatusCode, out
}

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestSignupLoginFlow(t *testing.T) {
	e := newTestServer(t, nil)
	c := browser(t)

	// Before any account exists the API is closed and the status asks for setup.
	if code, body := bcall(t, c, "GET", e.ts.URL+"/api/hosts", nil); code != 401 || body["code"] != "login" {
		t.Fatalf("hosts without session: %d %v", code, body)
	}
	code, body := bcall(t, c, "GET", e.ts.URL+"/api/auth", nil)
	if code != 200 || body["setupRequired"] != true || body["user"] != nil {
		t.Fatalf("auth status: %d %v", code, body)
	}
	if res, err := http.Get(e.ts.URL + "/"); err != nil || res.StatusCode != 200 {
		t.Fatalf("static must stay available without a session: %v", err)
	}

	// Missing CSRF header.
	res, err := http.Post(e.ts.URL+"/api/auth/signup", "application/json", strings.NewReader(`{"email": "alice@example.com","key":"`+unlockKey+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Fatalf("signup without header: %d", res.StatusCode)
	}

	// Validation.
	for name, req := range map[string]map[string]string{
		"short key":    {"email": "alice@example.com", "key": "short"},
		"empty key":    {"email": "alice@example.com", "key": ""},
		"no at sign":   {"email": "alice.example.com", "key": unlockKey},
		"bad chars":    {"email": "ali ce@example.com", "key": unlockKey},
		"empty email":  {"email": "", "key": unlockKey},
		"path in name": {"email": "../x@example.com", "key": unlockKey},
	} {
		if code, _ := bcall(t, c, "POST", e.ts.URL+"/api/auth/signup", req); code != 400 {
			t.Fatalf("%s: expected 400, got %d", name, code)
		}
	}
	if e.srv.UserCount() != 0 {
		t.Fatal("rejected sign-ups must not create accounts")
	}

	// A valid sign-up logs in and returns the recovery code once.
	code, body = bcall(t, c, "POST", e.ts.URL+"/api/auth/signup", map[string]string{"email": "Alice@example.com", "key": unlockKey})
	if code != 201 || body["recoveryCode"] == "" || body["recoveryCode"] == nil {
		t.Fatalf("signup: %d %v", code, body)
	}
	user, _ := body["user"].(map[string]any)
	if user["email"] != "alice@example.com" || user["role"] != "admin" {
		t.Fatalf("first account must be the admin: %v", body)
	}
	recovery, _ := body["recoveryCode"].(string)
	if code, _ = bcall(t, c, "GET", e.ts.URL+"/api/hosts", nil); code != 200 {
		t.Fatalf("hosts after signup: %d", code)
	}
	if code, body = bcall(t, c, "POST", e.ts.URL+"/api/hosts", map[string]any{"label": "unlock-host-label", "address": "10.1.2.3", "port": 22}); code != 201 {
		t.Fatalf("create host: %d %v", code, body)
	}
	u, _ := e.srv.index.ByEmail("alice@example.com")
	raw, err := os.ReadFile(filepath.Join(e.root, "users", u.Email, "vault.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte("termiyou-encrypted-v1")) || bytes.Contains(raw, []byte("unlock-host-label")) {
		t.Fatal("vault on disk is not encrypted")
	}
	keysRaw, err := os.ReadFile(filepath.Join(e.root, "users", u.Email, "keys.json"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(keysRaw, []byte(unlockKey)) || bytes.Contains(keysRaw, []byte(recovery)) {
		t.Fatal("keys.json holds a secret in plaintext")
	}

	// The same name again is refused, in any case.
	if code, _ = bcall(t, browser(t), "POST", e.ts.URL+"/api/auth/signup", map[string]string{"email": "ALICE@example.com", "key": unlockKey}); code != 409 {
		t.Fatalf("duplicate name: %d", code)
	}

	// A fresh browser logs in with the key; a wrong key is rejected without a session.
	b := browser(t)
	if code, body = bcall(t, b, "POST", e.ts.URL+"/api/auth/login", map[string]string{"email": "alice@example.com", "key": "the-wrong-key-123"}); code != 401 || body["code"] != "badlogin" {
		t.Fatalf("wrong key: %d %v", code, body)
	}
	if code, _ = bcall(t, b, "GET", e.ts.URL+"/api/hosts", nil); code != 401 {
		t.Fatalf("no session after wrong key: %d", code)
	}
	if code, _ = bcall(t, b, "POST", e.ts.URL+"/api/auth/login", map[string]string{"email": "Alice@example.com", "key": unlockKey}); code != 200 {
		t.Fatalf("login: %d", code)
	}
	res, err = b.Get(e.ts.URL + "/api/hosts")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(data), "unlock-host-label") {
		t.Fatalf("host missing after login: %s", data)
	}
	// The login error text is the same for an unknown user and a wrong key.
	_, unknown := bcall(t, browser(t), "POST", e.ts.URL+"/api/auth/login", map[string]string{"email": "nobody@example.com", "key": unlockKey})
	_, wrong := bcall(t, browser(t), "POST", e.ts.URL+"/api/auth/login", map[string]string{"email": "alice@example.com", "key": "the-wrong-key-123"})
	if unknown["error"] != wrong["error"] || unknown["code"] != wrong["code"] {
		t.Fatalf("login errors differ: %v vs %v", unknown, wrong)
	}
}

func TestLogoutInvalidatesSession(t *testing.T) {
	e := newTestServer(t, nil)
	a := e.signup("alice", unlockKey)
	b, code, _ := e.login("alice", unlockKey)
	if code != 200 {
		t.Fatalf("second login: %d", code)
	}
	u, _ := e.srv.index.ByEmail("alice@example.com")
	cookie := ""
	for _, ck := range a.Jar.Cookies(mustURL(t, e.ts.URL)) {
		if ck.Name == sessionCookie {
			cookie = ck.Value
		}
	}
	if cookie == "" {
		t.Fatal("no session cookie")
	}

	// Logout of one browser leaves the other; the cookie value stops working.
	if code, _ := bcall(t, a, "POST", e.ts.URL+"/api/auth/logout", map[string]string{}); code != 200 {
		t.Fatalf("logout: %d", code)
	}
	if code, body := bcall(t, a, "GET", e.ts.URL+"/api/hosts", nil); code != 401 || body["code"] != "login" {
		t.Fatalf("a after logout: %d %v", code, body)
	}
	replay := &http.Client{}
	req, _ := http.NewRequest("GET", e.ts.URL+"/api/hosts", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: cookie})
	res, err := replay.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Fatalf("old cookie must be invalid: %d", res.StatusCode)
	}
	if code, _ := bcall(t, b, "GET", e.ts.URL+"/api/hosts", nil); code != 200 {
		t.Fatalf("b unaffected by a's logout: %d", code)
	}
	if e.srv.runningAccount(u.ID) == nil {
		t.Fatal("runtime must stay while a session is open")
	}

	// The last logout closes the runtime and the master secret leaves memory.
	if code, _ := bcall(t, b, "POST", e.ts.URL+"/api/auth/logout", map[string]string{}); code != 200 {
		t.Fatalf("logout b: %d", code)
	}
	if e.srv.runningAccount(u.ID) != nil {
		t.Fatal("runtime must close after the last session ends")
	}
	if code, _ := bcall(t, b, "GET", e.ts.URL+"/api/hosts", nil); code != 401 {
		t.Fatalf("b after logout: %d", code)
	}
	// Signing in again works.
	if _, code, _ := e.login("alice", unlockKey); code != 200 {
		t.Fatalf("re-login: %d", code)
	}
}

func TestSitePasswordGatesAuth(t *testing.T) {
	e := newTestServer(t, func(c *Config) { c.Password = "sitepw" })
	c := browser(t)
	// Without the site password even sign-up and login are closed.
	code, body := bcall(t, c, "POST", e.ts.URL+"/api/auth/signup", map[string]string{"email": "alice@example.com", "key": unlockKey})
	if code != 401 || body["code"] != "auth" {
		t.Fatalf("signup before site login: %d %v", code, body)
	}
	if _, body = bcall(t, c, "GET", e.ts.URL+"/api/auth", nil); body["required"] != true || body["authenticated"] != false {
		t.Fatalf("auth status: %v", body)
	}
	if _, ok := body["setupRequired"]; ok {
		t.Fatal("setup state must not be revealed before the site login")
	}
	if code, _ = bcall(t, c, "POST", e.ts.URL+"/api/auth/site", map[string]string{"password": "wrong"}); code != 401 {
		t.Fatalf("wrong site password: %d", code)
	}
	if code, _ = bcall(t, c, "POST", e.ts.URL+"/api/auth/site", map[string]string{"password": "sitepw"}); code != 200 {
		t.Fatalf("site login: %d", code)
	}
	if code, body = bcall(t, c, "POST", e.ts.URL+"/api/auth/signup", map[string]string{"email": "alice@example.com", "key": unlockKey}); code != 201 {
		t.Fatalf("signup after site login: %d %v", code, body)
	}
}

func TestLoginEncryptsRecordings(t *testing.T) {
	// A first sign-up migrates the legacy vault, and its legacy plaintext
	// recordings are moved into the user's directory and encrypted at login.
	root := t.TempDir()
	id := "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	st, err := store.Open(t.Context(), &store.FileBackend{Path: filepath.Join(root, "vault.json")}, unlockKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Update(func(v *store.Vault) error {
		v.History = append(v.History, store.HistoryEntry{Meta: store.Meta{ID: id}, Recorded: true})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	legacyRec := filepath.Join(root, "recordings")
	if err := os.MkdirAll(legacyRec, 0o700); err != nil {
		t.Fatal(err)
	}
	cast := "{\"version\":2,\"width\":80,\"height\":24}\n[0.1,\"o\",\"unlock-plain-output\"]\n"
	if err := os.WriteFile(filepath.Join(legacyRec, id+".cast"), []byte(cast), 0o600); err != nil {
		t.Fatal(err)
	}

	e := newTestServerAt(t, root, nil)
	e.c = e.signup(adminName, unlockKey)
	u, _ := e.srv.index.ByEmail(adminName)
	userRec := filepath.Join(root, "users", u.Email, "recordings")
	if _, err := os.Stat(filepath.Join(legacyRec, id+".cast")); !os.IsNotExist(err) {
		t.Fatal("legacy recording must move out of the legacy directory")
	}
	assertNoPlaintext(t, userRec, "unlock-plain-output")
	got, err := recording.ReadFile(filepath.Join(userRec, id+".cast"), unlockKey)
	if err != nil || string(got) != cast {
		t.Fatalf("recording after migration: %v %q", err, got)
	}
}

func TestInspect(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.json")
	b := &store.FileBackend{Path: path}
	ctx := t.Context()
	state, err := store.Inspect(ctx, b)
	if err != nil || state != "new" {
		t.Fatalf("new: %q %v", state, err)
	}
	if err := os.WriteFile(path, []byte(legacyVault), 0o600); err != nil {
		t.Fatal(err)
	}
	if state, err = store.Inspect(ctx, b); err != nil || state != "plaintext" {
		t.Fatalf("plaintext: %q %v", state, err)
	}
	if _, err = store.Open(ctx, b, unlockKey); err != nil {
		t.Fatal(err)
	}
	if state, err = store.Inspect(ctx, b); err != nil || state != "encrypted" {
		t.Fatalf("encrypted: %q %v", state, err)
	}
}
