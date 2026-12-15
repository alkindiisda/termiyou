package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"termiyou/internal/store"
)

// bcovFaultS3 puts failure rules in front of the fake S3 server.
type bcovFaultS3 struct {
	inner http.Handler
	mu    sync.Mutex
	rules []bcovRule
}

type bcovRule struct {
	method, substr string
	status         int
}

func (f *bcovFaultS3) fail(method, substr string, status int) {
	f.mu.Lock()
	f.rules = append(f.rules, bcovRule{method, substr, status})
	f.mu.Unlock()
}

func (f *bcovFaultS3) clear() {
	f.mu.Lock()
	f.rules = nil
	f.mu.Unlock()
}

func (f *bcovFaultS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	for _, ru := range f.rules {
		if (ru.method == "" || ru.method == r.Method) && strings.Contains(r.URL.String(), ru.substr) {
			f.mu.Unlock()
			w.WriteHeader(ru.status)
			return
		}
	}
	f.mu.Unlock()
	f.inner.ServeHTTP(w, r)
}

func bcovFaultProvider(t *testing.T) (*syncS3, *bcovFaultS3, *store.S3Provider) {
	t.Helper()
	fake := &syncS3{objs: map[string][]byte{}}
	fault := &bcovFaultS3{inner: fake}
	srv := httptest.NewServer(fault)
	t.Cleanup(srv.Close)
	return fake, fault, &store.S3Provider{
		Base: store.S3Backend{
			Bucket: "bkt", Region: "us-east-1", Endpoint: srv.URL, PathStyle: true,
			AccessKey: "ak", SecretKey: "sk", Client: srv.Client(),
		},
		Prefix:    "termiyou/",
		LegacyKey: "termiyou/vault.json",
	}
}

func bcovS3Settings(t *testing.T, prov *store.S3Provider) store.S3Settings {
	t.Helper()
	b, _ := json.Marshal(settingsFor(prov))
	var st store.S3Settings
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatal(err)
	}
	if err := st.Normalize(); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestBCovSyncEnableFailures(t *testing.T) {
	fake, fault, prov := bcovFaultProvider(t)
	a := newAppSyncServer(t)
	a.c = a.signup(adminName, unlockKey)
	var out map[string]any

	for _, p := range []string{"/api/sync/test", "/api/sync/enable", "/api/sync/join-code", "/api/sync/join-preview", "/api/sync/join"} {
		if code, _ := bcovPost(t, a, a.c, p, "{"); code != 400 {
			t.Errorf("bad JSON on %s: %d", p, code)
		}
	}
	if c := a.do("POST", "/api/sync/join-code", map[string]string{"key": unlockKey}, &out); c != 409 || out["code"] != "disabled" {
		t.Fatalf("join code while off: %d %v", c, out)
	}
	if c := a.do("POST", "/api/sync/stop", nil, &out); c != 409 {
		t.Fatalf("stop while off: %d", c)
	}

	// The bucket is unreachable.
	fault.fail("", "termiyou/", 500)
	if c := a.do("POST", "/api/sync/test", settingsFor(prov), &out); c != 502 || out["code"] != "unreachable" {
		t.Fatalf("test unreachable: %d %v", c, out)
	}
	if c := a.do("POST", "/api/sync/enable", settingsFor(prov), &out); c != 502 {
		t.Fatalf("enable unreachable: %d %v", c, out)
	}
	fault.clear()

	// The probe works but the account index cannot be read.
	fault.fail("GET", "users.json", 500)
	if c := a.do("POST", "/api/sync/enable", settingsFor(prov), &out); c != 502 {
		t.Fatalf("enable with unreadable index: %d %v", c, out)
	}
	fault.clear()

	// Someone else creates the index first.
	fault.fail("PUT", "users.json", http.StatusPreconditionFailed)
	if c := a.do("POST", "/api/sync/enable", settingsFor(prov), &out); c != 409 || out["code"] != "remote-has-data" {
		t.Fatalf("enable race: %d %v", c, out)
	}
	fault.clear()

	// Upload failure.
	fault.fail("PUT", "vault.json", 500)
	if c := a.do("POST", "/api/sync/enable", settingsFor(prov), &out); c != 502 || out["code"] != "copy" {
		t.Fatalf("enable with failing upload: %d %v", c, out)
	}
	fault.clear()
	for k := range fake.objs {
		delete(fake.objs, k)
	}

	// The settings file cannot be written.
	cfgFile := filepath.Join(a.root, "sync.json")
	if err := os.MkdirAll(filepath.Join(cfgFile, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if c := a.do("POST", "/api/sync/enable", settingsFor(prov), &out); c != 500 {
		t.Fatalf("enable with unwritable settings: %d %v", c, out)
	}
	if err := os.RemoveAll(cfgFile); err != nil {
		t.Fatal(err)
	}
	for k := range fake.objs {
		delete(fake.objs, k)
	}

	// Now it works, and starting the loop again replaces the old one.
	if c := a.do("POST", "/api/sync/enable", settingsFor(prov), &out); c != 200 {
		t.Fatalf("enable: %d %v", c, out)
	}
	a.srv.startAppSyncLoop()
	a.srv.startAppSyncLoop()
	a.c, _, _ = a.login(adminName, unlockKey)

	// Test with the saved settings (empty body).
	if c := a.do("POST", "/api/sync/test", nil, &out); c != 200 {
		t.Fatalf("test with saved settings: %d %v", c, out)
	}

	// Sync now and the background check record an unreachable bucket.
	fault.fail("", "termiyou/", 500)
	if c := a.do("POST", "/api/sync/now", nil, &out); c != 502 {
		t.Fatalf("sync now unreachable: %d %v", c, out)
	}
	var st map[string]any
	a.do("GET", "/api/sync", nil, &st)
	if s, _ := st["error"].(string); s == "" {
		t.Fatalf("the error must show in the state: %v", st)
	}
	// Stop cannot copy the data back.
	if c := a.do("POST", "/api/sync/stop", nil, &out); c != 502 || out["code"] != "copy" {
		t.Fatalf("stop unreachable: %d %v", c, out)
	}
	fault.clear()
	if c := a.do("POST", "/api/sync/now", nil, nil); c != 200 {
		t.Fatalf("sync now: %d", c)
	}

	// Join code: throttled after wrong keys.
	a.srv.failLimit = 1
	a.srv.fails = map[string]*failState{}
	a.do("POST", "/api/sync/join-code", map[string]string{"key": "wrong wrong wrong"}, nil)
	if c := a.do("POST", "/api/sync/join-code", map[string]string{"key": unlockKey}, nil); c != 429 {
		t.Fatalf("join code throttle: %d", c)
	}
	a.srv.failLimit = 100
	a.srv.fails = map[string]*failState{}

	// Joining while sync is on.
	if c := a.do("POST", "/api/sync/join", map[string]string{"code": "x", "key": "y", "mode": "remote"}, &out); c != 409 || out["code"] != "enabled" {
		t.Fatalf("join while on: %d %v", c, out)
	}

	// Stop: the settings file cannot be removed.
	if err := os.Remove(cfgFile); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(cfgFile, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if c := a.do("POST", "/api/sync/stop", nil, &out); c != 500 {
		t.Fatalf("stop with unremovable settings: %d %v", c, out)
	}
	_ = os.RemoveAll(cfgFile)
}

func TestBCovSyncJoinFailures(t *testing.T) {
	fake, fault, prov := bcovFaultProvider(t)
	a := newAppSyncServer(t)
	a.c = a.signup(adminName, unlockKey)
	if c := a.do("POST", "/api/sync/enable", settingsFor(prov), nil); c != 200 {
		t.Fatalf("enable: %d", c)
	}
	st := bcovS3Settings(t, prov)
	code := func(email, key string) string {
		c, err := store.EncryptJoin(store.JoinPayload{Email: email, S3: st}, key)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	var out map[string]any
	fresh := func() *tenv { return newAppSyncServer(t) }
	join := func(e *tenv, body map[string]string) (int, map[string]any) {
		return bcall(t, &http.Client{}, "POST", e.ts.URL+"/api/sync/join", body)
	}

	// Bad key and bad code answer differently from a missing account.
	f := fresh()
	if c, o := join(f, map[string]string{"code": code(adminName, unlockKey), "key": "nope nope nope"}); c != 401 || o["code"] != "badkey" {
		t.Fatalf("wrong key: %d %v", c, o)
	}
	// A code of an account that is not in the bucket.
	if c, o := join(f, map[string]string{"code": code("ghost@example.com", unlockKey), "key": unlockKey}); c != 404 || o["code"] != "noaccount" {
		t.Fatalf("unknown account: %d %v", c, o)
	}
	// The key of the code is not the account key.
	if c, o := join(f, map[string]string{"code": code(adminName, "some other long key"), "key": "some other long key"}); c != 401 || o["code"] != "badkey" {
		t.Fatalf("code key is not the account key: %d %v", c, o)
	}
	// The bucket cannot be reached.
	fault.fail("", "termiyou/", 500)
	if c, o := join(f, map[string]string{"code": code(adminName, unlockKey), "key": unlockKey}); c != 502 {
		t.Fatalf("unreachable: %d %v", c, o)
	}
	fault.clear()
	// keys.json of the account is missing in the bucket.
	fault.fail("GET", "keys.json", 404)
	if c, o := join(f, map[string]string{"code": code(adminName, unlockKey), "key": unlockKey}); c != 502 {
		t.Fatalf("missing keys: %d %v", c, o)
	}
	fault.clear()
	// The settings file of the joining server cannot be written.
	if err := os.MkdirAll(filepath.Join(f.root, "sync.json", "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if c, o := join(f, map[string]string{"code": code(adminName, unlockKey), "key": unlockKey}); c != 500 {
		t.Fatalf("unwritable settings: %d %v", c, o)
	}

	// Disabled accounts in the bucket cannot be joined.
	bob := a.signup("bob", bobKey)
	_ = bob
	a.c, _, _ = a.login(adminName, unlockKey)
	u, _ := a.srv.index.ByEmail(em("bob"))
	if c := a.do("POST", "/api/admin/users/"+u.ID+"/disable", nil, &out); c != 200 {
		t.Fatalf("disable: %d %v", c, out)
	}
	g := fresh()
	if c, o := join(g, map[string]string{"code": code(em("bob"), bobKey), "key": bobKey}); c != 404 {
		t.Fatalf("disabled account: %d %v", c, o)
	}

	// Merge into the remote copy; a failing merge write is reported.
	h := fresh()
	h.c = h.signup(adminName, unlockKey)
	h.do("POST", "/api/hosts", map[string]any{"label": "h-local", "address": "10.1.1.1"}, nil)
	fault.fail("PUT", "vault.json", 500)
	if c := h.do("POST", "/api/sync/join", map[string]string{"code": code(adminName, unlockKey), "key": unlockKey, "mode": "merge"}, &out); c != 500 {
		t.Fatalf("merge with failing write: %d %v", c, out)
	}
	fault.clear()
	// Joining with the settings file blocked fails after the merge.
	if err := os.MkdirAll(filepath.Join(h.root, "sync.json", "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if c := h.do("POST", "/api/sync/join", map[string]string{"code": code(adminName, unlockKey), "key": unlockKey, "mode": "remote"}, &out); c != 500 {
		t.Fatalf("join with unwritable settings: %d %v", c, out)
	}
	_ = fake
}

func TestBCovSyncPreviewAndActor(t *testing.T) {
	_, _, prov := bcovFaultProvider(t)
	a := newAppSyncServer(t)
	a.c = a.signup(adminName, unlockKey)
	bob := a.signup("bob", bobKey)
	if c := a.doAs(bob, "POST", "/api/sync/join", map[string]string{"code": "x", "key": "y", "mode": "remote"}, nil); c != 403 {
		t.Fatalf("non-admin join: %d", c)
	}
	if c := a.doAs(bob, "POST", "/api/sync/join-preview", map[string]string{"code": "x", "key": "y"}, nil); c != 403 {
		t.Fatalf("non-admin preview: %d", c)
	}
	a.srv.failLimit = 1
	a.do("POST", "/api/sync/join-preview", map[string]string{"code": "nonsense", "key": "y"}, nil)
	if c := a.do("POST", "/api/sync/join-preview", map[string]string{"code": "nonsense", "key": "y"}, nil); c != 429 {
		t.Fatalf("preview throttle: %d", c)
	}
	_ = prov

	// Without app sync the join routes do not exist.
	e := newTestServer(t, nil)
	if c := e.doAs(&http.Client{}, "POST", "/api/sync/join", map[string]string{"code": "x"}, nil); c != 404 {
		t.Fatalf("join without app sync: %d", c)
	}
}

func TestBCovAppSyncStartsOnBucket(t *testing.T) {
	_, _, prov := bcovFaultProvider(t)
	st := bcovS3Settings(t, prov)
	seed := newAppSyncServer(t)
	seed.c = seed.signup(adminName, unlockKey)
	if c := seed.do("POST", "/api/sync/enable", settingsFor(prov), nil); c != 200 {
		t.Fatalf("seed enable: %d", c)
	}
	root := t.TempDir()
	local, err := store.NewFileProvider(root, "")
	if err != nil {
		t.Fatal(err)
	}
	sw := store.NewSwitchProvider(local)
	sw.Set(st.Provider())
	e := newTestServerAt(t, root, func(c *Config) {
		c.Provider = sw
		c.AppSync = &AppSync{
			Switch: sw, Local: local, File: store.NewSyncFile(filepath.Join(root, "sync.json")),
			Initial: &st, StartupError: "bucket was down at start",
		}
	})
	t.Cleanup(e.srv.Close)
	var code int
	e.c, code, _ = e.login(adminName, unlockKey)
	if code != 200 {
		t.Fatalf("login: %d", code)
	}
	var v map[string]any
	if c := e.do("GET", "/api/sync", nil, &v); c != 200 || v["enabled"] != true || v["error"] != "bucket was down at start" {
		t.Fatalf("state: %d %v", c, v)
	}
	// The default interval is used when none is set; a manual round clears the error.
	if err := e.srv.appSyncOnce(); err != nil {
		t.Fatal(err)
	}
	v = nil
	e.do("GET", "/api/sync", nil, &v)
	if s, _ := v["error"].(string); s != "" {
		t.Fatalf("error not cleared: %v", v)
	}
	// Remote recordings come from the bucket provider.
	if e.srv.remoteRec() == nil {
		t.Fatal("recordings must be remote while on the bucket")
	}
}
