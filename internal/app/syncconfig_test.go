package app

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"termiyou/internal/store"
)

const (
	testAccessKey = "AKIATESTACCESSKEY"
	testSecretKey = "s3cr3t-value-for-tests"
)

func capsOf(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	caps, ok := body["capabilities"].(map[string]any)
	if !ok {
		t.Fatalf("no capabilities in %v", body)
	}
	return caps
}

func stringList(v any) []string {
	var out []string
	if l, ok := v.([]any); ok {
		for _, x := range l {
			out = append(out, x.(string))
		}
	}
	return out
}

func TestCapabilities(t *testing.T) {
	// Nothing configured.
	e := newTestServer(t, nil)
	admin := e.signup(adminName, unlockKey)
	bob := e.signup("bob", bobKey)

	code, body := bcall(t, admin, "GET", e.ts.URL+"/api/auth", nil)
	if code != 200 {
		t.Fatalf("auth: %d", code)
	}
	caps := capsOf(t, body)
	if caps["emailVerification"] != false || caps["guestSharing"] != false {
		t.Fatalf("flags should be off: %v", caps)
	}
	missing := strings.Join(stringList(caps["missing"]), ",")
	if missing != "email,publicUrl,sitePassword" {
		t.Fatalf("admin should see what is missing, got %q in %v", missing, caps)
	}
	if st, _ := caps["storage"].(map[string]any); st["kind"] != "file" {
		t.Fatalf("storage: %v", caps["storage"])
	}

	// A non-admin sees the two flags only.
	code, body = bcall(t, bob, "GET", e.ts.URL+"/api/auth", nil)
	if code != 200 {
		t.Fatalf("auth as bob: %d", code)
	}
	caps = capsOf(t, body)
	if _, ok := caps["missing"]; ok {
		t.Fatalf("non-admin must not see admin fields: %v", caps)
	}
	for _, k := range []string{"storage", "syncTarget", "syncAvailable"} {
		if _, ok := caps[k]; ok {
			t.Fatalf("non-admin must not see %s: %v", k, caps)
		}
	}

	// Not signed in: the flags only.
	anon := browser(t)
	_, body = bcall(t, anon, "GET", e.ts.URL+"/api/auth", nil)
	if _, ok := capsOf(t, body)["missing"]; ok {
		t.Fatal("anonymous visitors must not see admin fields")
	}

	// /api/info carries the same object.
	var info map[string]any
	if c := e.doAs(admin, "GET", "/api/info", nil, &info); c != 200 {
		t.Fatalf("info: %d", c)
	}
	if _, ok := capsOf(t, info)["missing"]; !ok {
		t.Fatalf("admin info should list missing: %v", info)
	}
	if c := e.doAs(bob, "GET", "/api/info", nil, &info); c != 200 {
		t.Fatalf("info as bob: %d", c)
	}
	if _, ok := capsOf(t, info)["missing"]; ok {
		t.Fatal("non-admin info must not list missing")
	}

	// Mailer and public URL set: sharing and email verification on, only the
	// site password is still missing.
	e = newTestServer(t, func(c *Config) { c.Mailer = &fakeMailer{}; c.PublicURL = testPublicURL })
	admin = e.signup(adminName, unlockKey)
	_, body = bcall(t, admin, "GET", e.ts.URL+"/api/auth", nil)
	caps = capsOf(t, body)
	if caps["emailVerification"] != true || caps["guestSharing"] != true {
		t.Fatalf("flags should be on: %v", caps)
	}
	if got := stringList(caps["missing"]); len(got) != 1 || got[0] != "sitePassword" {
		t.Fatalf("missing: %v", caps["missing"])
	}

	// A mailer without a public URL does not enable sharing.
	e = newTestServer(t, func(c *Config) { c.Mailer = &fakeMailer{} })
	admin = e.signup(adminName, unlockKey)
	_, body = bcall(t, admin, "GET", e.ts.URL+"/api/auth", nil)
	caps = capsOf(t, body)
	if caps["emailVerification"] != true || caps["guestSharing"] != false {
		t.Fatalf("flags: %v", caps)
	}
	if got := strings.Join(stringList(caps["missing"]), ","); got != "publicUrl,sitePassword" {
		t.Fatalf("missing: %q", got)
	}
}

// newAppSyncServer starts a server that can switch to a bucket, like the
// built-in server of the apps.
func newAppSyncServer(t *testing.T) *tenv {
	t.Helper()
	root := t.TempDir()
	e := newTestServerAt(t, root, func(c *Config) {
		local, err := store.NewFileProvider(root, "")
		if err != nil {
			t.Fatal(err)
		}
		sw := store.NewSwitchProvider(local)
		c.Provider = sw
		c.AppSync = &AppSync{
			Switch:   sw,
			Local:    local,
			File:     store.NewSyncFile(filepath.Join(root, "sync.json")),
			Interval: 50 * time.Millisecond,
		}
	})
	t.Cleanup(e.srv.Close)
	return e
}

func settingsFor(prov *store.S3Provider) map[string]any {
	return map[string]any{
		"bucket": prov.Base.Bucket, "region": "us-east-1", "endpoint": prov.Base.Endpoint, "pathStyle": true,
		"prefix": "termiyou/", "accessKey": testAccessKey, "secretKey": testSecretKey,
	}
}

func noSecrets(t *testing.T, what string, v any) {
	t.Helper()
	b, _ := json.Marshal(v)
	for _, s := range []string{testSecretKey, testAccessKey, "secretKey", "accessKey"} {
		if strings.Contains(string(b), s) {
			t.Fatalf("%s leaks %q: %s", what, s, b)
		}
	}
}

func TestSyncUnavailableWithoutAppSync(t *testing.T) {
	e := newTestServer(t, nil)
	e.c = e.signup(adminName, unlockKey)
	var v map[string]any
	if c := e.do("GET", "/api/sync", nil, &v); c != 200 || v["available"] != false {
		t.Fatalf("GET /api/sync: %d %v", c, v)
	}
	if c := e.do("POST", "/api/sync/enable", map[string]any{}, nil); c != 404 {
		t.Fatalf("enable without app sync: %d", c)
	}
	_, body := bcall(t, e.c, "GET", e.ts.URL+"/api/auth", nil)
	if capsOf(t, body)["syncAvailable"] != false {
		t.Fatalf("syncAvailable should be false: %v", body)
	}
}

func TestAppSyncEnableJoinStop(t *testing.T) {
	fake, prov := newSyncProvider(t)
	a := newAppSyncServer(t)
	a.c = a.signup(adminName, unlockKey)
	cfgFile := filepath.Join(a.root, "sync.json")

	var st map[string]any
	if c := a.do("GET", "/api/sync", nil, &st); c != 200 || st["available"] != true || st["enabled"] != false {
		t.Fatalf("initial state: %d %v", c, st)
	}
	if c := a.do("POST", "/api/hosts", map[string]any{"label": "from-a", "address": "10.0.0.1", "port": 22, "username": "u"}, nil); c != 201 {
		t.Fatalf("add host: %d", c)
	}

	// Test connection: good settings pass, bad ones are rejected, nothing is left behind.
	var out map[string]any
	if c := a.do("POST", "/api/sync/test", settingsFor(prov), &out); c != 200 {
		t.Fatalf("test: %d %v", c, out)
	}
	if fake.has("termiyou/users.json") {
		t.Fatal("test must not upload accounts")
	}
	bad := settingsFor(prov)
	bad["bucket"] = "x"
	if c := a.do("POST", "/api/sync/test", bad, &out); c != 400 {
		t.Fatalf("invalid bucket: %d", c)
	}

	// Enable: data is uploaded, everyone is signed out, the config is private.
	if c := a.do("POST", "/api/sync/enable", settingsFor(prov), &out); c != 200 || out["relogin"] != true {
		t.Fatalf("enable: %d %v", c, out)
	}
	noSecrets(t, "enable response", out)
	if !fake.has("termiyou/users.json") || !fake.has("termiyou/users/"+adminName+"/vault.json") {
		t.Fatal("accounts were not uploaded")
	}
	if c := a.do("GET", "/api/hosts", nil, nil); c != 401 {
		t.Fatalf("old session should be gone, got %d", c)
	}
	c2, code, _ := a.login(adminName, unlockKey)
	if code != 200 {
		t.Fatalf("login after enable: %d", code)
	}
	a.c = c2
	if !hasHost(a, a.c, "from-a") {
		t.Fatal("host missing after the switch")
	}
	if got, ok, err := store.NewSyncFile(cfgFile).Load(); err != nil || !ok || got.SecretKey != testSecretKey {
		t.Fatalf("settings were not persisted: ok=%v err=%v", ok, err)
	}

	// State never carries the keys.
	if c := a.do("GET", "/api/sync", nil, &st); c != 200 || st["enabled"] != true || st["bucket"] != "bkt" || st["provider"] != "s3" {
		t.Fatalf("state: %d %v", c, st)
	}
	noSecrets(t, "state", st)
	_, body := bcall(t, a.c, "GET", a.ts.URL+"/api/auth", nil)
	caps := capsOf(t, body)
	if caps["syncTarget"] != "s3://bkt/termiyou/" {
		t.Fatalf("syncTarget: %v", caps["syncTarget"])
	}
	noSecrets(t, "capabilities", caps)
	if c := a.do("POST", "/api/sync/enable", settingsFor(prov), nil); c != 409 {
		t.Fatalf("enable twice: %d", c)
	}
	if c := a.do("POST", "/api/sync/now", nil, &out); c != 200 {
		t.Fatalf("sync now: %d %v", c, out)
	}

	// Join code: needs the right key and decrypts only with it.
	if c := a.do("POST", "/api/sync/join-code", map[string]string{"key": "not the right key 1"}, nil); c != 401 {
		t.Fatalf("join code with wrong key: %d", c)
	}
	var jc map[string]string
	if c := a.do("POST", "/api/sync/join-code", map[string]string{"key": unlockKey}, &jc); c != 200 || !strings.HasPrefix(jc["code"], "termiyou-join:1:") {
		t.Fatalf("join code: %d %v", c, jc)
	}
	noSecrets(t, "join code", jc)

	// A second device of the same account, with its own data, joins by merging.
	b := newAppSyncServer(t)
	b.c = b.signup(adminName, unlockKey)
	if c := b.do("POST", "/api/hosts", map[string]any{"label": "from-b", "address": "10.0.0.2", "port": 22, "username": "u"}, nil); c != 201 {
		t.Fatalf("add host on B: %d", c)
	}
	if c := b.do("POST", "/api/sync/join-preview", map[string]string{"code": jc["code"], "key": "not the right key 1"}, nil); c != 401 {
		t.Fatalf("preview with wrong key: %d", c)
	}
	if c := b.do("POST", "/api/sync/join-preview", map[string]string{"code": "nonsense", "key": unlockKey}, nil); c != 400 {
		t.Fatalf("preview with garbage: %d", c)
	}
	var pv map[string]string
	if c := b.do("POST", "/api/sync/join-preview", map[string]string{"code": jc["code"], "key": unlockKey}, &pv); c != 200 ||
		pv["bucket"] != "bkt" || pv["folder"] != "termiyou/" || pv["service"] == "" || len(pv) != 3 {
		t.Fatalf("preview: %d %v", c, pv)
	}
	if c := b.do("POST", "/api/sync/join", map[string]string{"code": jc["code"], "key": unlockKey, "mode": "bogus"}, nil); c != 400 {
		t.Fatalf("bad mode: %d", c)
	}
	var joined map[string]any
	if c := b.do("POST", "/api/sync/join", map[string]string{"code": jc["code"], "key": unlockKey, "mode": "merge"}, &joined); c != 200 {
		t.Fatalf("join: %d %v", c, joined)
	}
	if bk, _ := joined["backup"].(string); !strings.Contains(bk, "termiyou-encrypted-v1") {
		t.Fatalf("join must return an encrypted backup: %v", joined["backup"])
	}
	if joined["email"] != adminName || joined["relogin"] != true {
		t.Fatalf("join result: %v", joined)
	}
	noSecrets(t, "join response", map[string]any{"email": joined["email"], "sync": joined["sync"]})
	bc, code, _ := b.login(adminName, unlockKey)
	if code != 200 {
		t.Fatalf("login on B after join: %d", code)
	}
	b.c = bc
	if !hasHost(b, b.c, "from-a") || !hasHost(b, b.c, "from-b") {
		t.Fatal("merge must keep the hosts of both devices")
	}
	// The merged data reaches the first device.
	a.c, _, _ = a.login(adminName, unlockKey)
	eventually(t, "B's host on A", func() bool { return hasHost(a, a.c, "from-b") })

	// Stop keeps a local copy and returns to local files.
	if c := b.do("POST", "/api/sync/stop", nil, &out); c != 200 {
		t.Fatalf("stop: %d %v", c, out)
	}
	if _, ok, _ := store.NewSyncFile(filepath.Join(b.root, "sync.json")).Load(); ok {
		t.Fatal("settings should be removed on stop")
	}
	bc, code, _ = b.login(adminName, unlockKey)
	if code != 200 {
		t.Fatalf("login on B after stop: %d", code)
	}
	b.c = bc
	if !hasHost(b, b.c, "from-a") || !hasHost(b, b.c, "from-b") {
		t.Fatal("local copy must keep the data")
	}
	var sv map[string]any
	if c := b.do("GET", "/api/sync", nil, &sv); c != 200 || sv["enabled"] != false || sv["provider"] != "local" {
		t.Fatalf("state after stop: %d %v", c, sv)
	}
	if c := b.do("POST", "/api/sync/now", nil, nil); c != 409 {
		t.Fatalf("sync now while off: %d", c)
	}
}

func TestAppSyncRefusesNonEmptyBucketAndNonAdmin(t *testing.T) {
	_, prov := newSyncProvider(t)
	a := newAppSyncServer(t)
	a.c = a.signup(adminName, unlockKey)
	bob := a.signup("bob", bobKey)
	if c := a.doAs(bob, "GET", "/api/sync", nil, nil); c != 403 {
		t.Fatalf("non-admin state: %d", c)
	}
	if c := a.doAs(bob, "POST", "/api/sync/enable", settingsFor(prov), nil); c != 403 {
		t.Fatalf("non-admin enable: %d", c)
	}

	// A bucket that already holds accounts is never overwritten: another app
	// joins it like a server and adds its own account, but an email that is
	// already there must be joined with a code (merge).
	if c := a.do("POST", "/api/sync/enable", settingsFor(prov), nil); c != 200 {
		t.Fatalf("first enable: %d", c)
	}
	other := newAppSyncServer(t)
	other.c = other.signup("someone@example.com", "someone-long-key-1")
	var out map[string]any
	if c := other.do("POST", "/api/sync/enable", settingsFor(prov), &out); c != 200 || out["joined"] != true {
		t.Fatalf("enable on a used bucket: %d %v", c, out)
	}
	same := newAppSyncServer(t)
	same.c = same.signup(adminName, "another-long-key-1")
	if c := same.do("POST", "/api/sync/enable", settingsFor(prov), &out); c != 409 || out["code"] != "remote-has-data" {
		t.Fatalf("enable with an email already in the bucket: %d %v", c, out)
	}
	if c := same.do("POST", "/api/sync/join", map[string]string{"code": "x", "key": "y", "mode": "remote"}, &out); c != 400 {
		t.Fatalf("join with garbage: %d %v", c, out)
	}
}
func TestAppSyncFreshInstallJoin(t *testing.T) {
	_, prov := newSyncProvider(t)
	a := newAppSyncServer(t)
	a.c = a.signup(adminName, unlockKey)
	if c := a.do("POST", "/api/sync/enable", settingsFor(prov), nil); c != 200 {
		t.Fatalf("enable: %d", c)
	}
	a.c, _, _ = a.login(adminName, unlockKey)
	var jc map[string]string
	if c := a.do("POST", "/api/sync/join-code", map[string]string{"key": unlockKey}, &jc); c != 200 {
		t.Fatalf("join code: %d", c)
	}

	// A fresh install: no account, no session.
	f := newAppSyncServer(t)
	anon := &http.Client{}
	var au map[string]any
	if c := f.doAs(anon, "GET", "/api/auth", nil, &au); c != 200 || capsOf(t, au)["joinFresh"] != true {
		t.Fatalf("fresh install must offer join: %d %v", c, au)
	}
	var pv map[string]string
	if c := f.doAs(anon, "POST", "/api/sync/join-preview", map[string]string{"code": jc["code"], "key": "not the right key 1"}, nil); c != 401 {
		t.Fatalf("preview with wrong key: %d", c)
	}
	if c := f.doAs(anon, "POST", "/api/sync/join-preview", map[string]string{"code": jc["code"], "key": unlockKey}, &pv); c != 200 || pv["bucket"] != "bkt" {
		t.Fatalf("preview without sign-in: %d %v", c, pv)
	}
	var joined map[string]any
	if c := f.doAs(anon, "POST", "/api/sync/join", map[string]string{"code": jc["code"], "key": unlockKey}, &joined); c != 200 {
		t.Fatalf("join without sign-in: %d %v", c, joined)
	}
	if bk, _ := joined["backup"].(string); bk != "" || joined["fresh"] != true || joined["relogin"] != true {
		t.Fatalf("fresh join result: %v", joined)
	}
	noSecrets(t, "fresh join response", map[string]any{"email": joined["email"], "sync": joined["sync"]})
	if _, code, _ := f.login(adminName, "not the right key 1"); code == 200 {
		t.Fatal("login with a wrong key must fail")
	}
	if _, code, _ := f.login(adminName, unlockKey); code != 200 {
		t.Fatalf("login after fresh join: %d", code)
	}

	// Once an account exists the same routes need the administrator.
	if c := f.doAs(anon, "POST", "/api/sync/join-preview", map[string]string{"code": jc["code"], "key": unlockKey}, nil); c != 401 {
		t.Fatalf("preview without sign-in after accounts exist: %d", c)
	}
	if c := f.doAs(anon, "POST", "/api/sync/join", map[string]string{"code": jc["code"], "key": unlockKey}, nil); c != 401 {
		t.Fatalf("join without sign-in after accounts exist: %d", c)
	}
	g := newAppSyncServer(t)
	g.c = g.signup("other@example.com", "other-long-key-12")
	if c := g.doAs(anon, "POST", "/api/sync/join", map[string]string{"code": jc["code"], "key": unlockKey, "mode": "remote"}, nil); c != 401 {
		t.Fatalf("join refused once an account exists: %d", c)
	}
	var au2 map[string]any
	if c := g.doAs(anon, "GET", "/api/auth", nil, &au2); c != 200 || capsOf(t, au2)["joinFresh"] != nil {
		t.Fatalf("joinFresh must be off once an account exists: %d %v", c, au2)
	}
}

// A code made for one account must not be applied to a different signed-in one.
func TestAppSyncJoinRefusesOtherAccount(t *testing.T) {
	_, prov := newSyncProvider(t)
	a := newAppSyncServer(t)
	a.c = a.signup(adminName, unlockKey)
	if c := a.do("POST", "/api/sync/enable", settingsFor(prov), nil); c != 200 {
		t.Fatalf("enable: %d", c)
	}
	a.c, _, _ = a.login(adminName, unlockKey)
	var jc map[string]string
	if c := a.do("POST", "/api/sync/join-code", map[string]string{"key": unlockKey}, &jc); c != 200 {
		t.Fatalf("join code: %d", c)
	}
	other := newAppSyncServer(t)
	other.c = other.signup("someone@example.com", "someone-long-key-1")
	var out map[string]any
	c := other.do("POST", "/api/sync/join", map[string]string{"code": jc["code"], "key": unlockKey, "mode": "remote"}, &out)
	if c != 409 || out["code"] != "otheraccount" {
		t.Fatalf("join with another account's code: %d %v", c, out)
	}
}
