package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"termiyou/internal/store"
)

// guardS3 sits in front of the fake S3. Keys in folders may only touch
// objects and listings inside their folder, as an S3 policy limited to one
// prefix would allow; fail can inject errors.
type guardS3 struct {
	s3      *syncS3
	mu      sync.Mutex
	folders map[string]string // access key -> folder it is limited to
	denied  []string
	// fail answers matching requests (method, object key or "?"+list prefix)
	// with the returned status; 0 lets them through.
	fail func(method, target string) int
}

var credRe = regexp.MustCompile(`Credential=([^/]+)/`)

func (g *guardS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimPrefix(r.URL.Path, "/bkt/")
	target := key
	if key == "" {
		target = "?" + r.URL.Query().Get("prefix")
	}
	g.mu.Lock()
	fail := g.fail
	folder := ""
	if m := credRe.FindStringSubmatch(r.Header.Get("Authorization")); m != nil {
		folder = g.folders[m[1]]
	}
	g.mu.Unlock()
	if fail != nil {
		if code := fail(r.Method, target); code != 0 {
			w.WriteHeader(code)
			return
		}
	}
	if folder != "" && !strings.HasPrefix(strings.TrimPrefix(target, "?"), folder) {
		g.mu.Lock()
		g.denied = append(g.denied, r.Method+" "+target)
		g.mu.Unlock()
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, "<Error><Code>AccessDenied</Code></Error>")
		return
	}
	g.s3.ServeHTTP(w, r)
}

func (g *guardS3) setFail(f func(method, target string) int) {
	g.mu.Lock()
	g.fail = f
	g.mu.Unlock()
}

func (g *guardS3) deniedCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.denied)
}

func status500(fail bool) int {
	if fail {
		return http.StatusInternalServerError
	}
	return 0
}

type bucketWorld struct {
	s3    *syncS3
	guard *guardS3
	url   string
}

func newBucketWorld(t *testing.T) *bucketWorld {
	t.Helper()
	w := &bucketWorld{s3: &syncS3{objs: map[string][]byte{}}}
	w.guard = &guardS3{s3: w.s3, folders: map[string]string{}}
	srv := httptest.NewServer(w.guard)
	t.Cleanup(srv.Close)
	w.url = srv.URL
	return w
}

// device starts an app's built-in server.
func (w *bucketWorld) device(t *testing.T) *tenv {
	t.Helper()
	root := t.TempDir()
	e := newTestServerAt(t, root, func(c *Config) {
		local, err := store.NewFileProvider(root, "")
		if err != nil {
			t.Fatal(err)
		}
		sw := store.NewSwitchProvider(local)
		c.Provider = sw
		c.MaxUsers = 1 // like the apps
		c.AppSync = &AppSync{Switch: sw, Local: local, File: store.NewSyncFile(filepath.Join(root, "sync.json")), Interval: time.Hour}
	})
	t.Cleanup(e.srv.Close)
	return e
}

func (w *bucketWorld) settings() map[string]any {
	return map[string]any{"bucket": "bkt", "region": "us-east-1", "endpoint": w.url, "pathStyle": true,
		"prefix": "termiyou/", "accessKey": testAccessKey, "secretKey": testSecretKey}
}

func (w *bucketWorld) fullProvider() *store.S3Provider {
	return store.S3Settings{Bucket: "bkt", Region: "us-east-1", Endpoint: w.url, PathStyle: true,
		Prefix: "termiyou/", AccessKey: testAccessKey, SecretKey: testSecretKey}.Provider()
}

func (w *bucketWorld) keysWith(prefix string) []string {
	w.s3.mu.Lock()
	defer w.s3.mu.Unlock()
	var out []string
	for k := range w.s3.objs {
		if strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	return out
}

// owner starts the bucket owner's app with sync on.
func (w *bucketWorld) owner(t *testing.T) *tenv {
	t.Helper()
	a := w.device(t)
	a.c = a.signup(adminName, unlockKey)
	if c := a.do("POST", "/api/hosts", map[string]any{"label": "admin-secret-host", "address": "10.0.0.1", "port": 22, "username": "u"}, nil); c != 201 {
		t.Fatalf("host: %d", c)
	}
	var out map[string]any
	if c := a.do("POST", "/api/sync/enable", w.settings(), &out); c != 200 {
		t.Fatalf("enable: %d %v", c, out)
	}
	a.c, _, _ = a.login(adminName, unlockKey)
	return a
}

type inviteRes struct{ Code, Password, Email string }

func (w *bucketWorld) invite(t *testing.T, a *tenv, email string) inviteRes {
	t.Helper()
	var inv inviteRes
	if c := a.do("POST", "/api/sync/invite", map[string]string{"email": email, "key": unlockKey}, &inv); c != 201 {
		t.Fatalf("invite %s: %d", email, c)
	}
	return inv
}

func joinWith(t *testing.T, d *tenv, c *http.Client, code, pass string) (int, map[string]any) {
	t.Helper()
	return bcall(t, c, "POST", d.ts.URL+"/api/sync/join", map[string]string{"code": code, "key": pass, "mode": "remote"})
}

func TestInviteJoinsBucketLikeServer(t *testing.T) {
	w := newBucketWorld(t)
	ctx := context.Background()
	a := w.owner(t)

	var out map[string]any
	if c := a.do("POST", "/api/sync/invite", map[string]string{"email": "friend@example.com", "key": "wrong-key-123456"}, &out); c != 401 {
		t.Fatalf("wrong key: %d %v", c, out)
	}
	if c := a.do("POST", "/api/sync/invite", map[string]string{"email": "nope", "key": unlockKey}, &out); c != 400 {
		t.Fatalf("bad email: %d", c)
	}
	if c := a.do("POST", "/api/sync/invite", map[string]string{"email": adminName, "key": unlockKey}, &out); c != 409 || out["code"] != "exists" {
		t.Fatalf("existing account: %d %v", c, out)
	}
	inv := w.invite(t, a, "Friend@Example.com")
	if inv.Email != "friend@example.com" || len(inv.Password) != 29 {
		t.Fatalf("invite: %+v", inv)
	}
	if strings.Contains(inv.Code, testSecretKey) {
		t.Fatal("the bucket key must be encrypted in the invite")
	}

	// A new install opens the invite: it joins the bucket like a server.
	f := w.device(t)
	anon := browser(t)
	if c, res := bcall(t, anon, "POST", f.ts.URL+"/api/sync/join-preview", map[string]string{"code": inv.Code, "key": "wrong"}); c != 401 {
		t.Fatalf("wrong password: %d %v", c, res)
	}
	c, res := bcall(t, anon, "POST", f.ts.URL+"/api/sync/join-preview", map[string]string{"code": inv.Code, "key": inv.Password})
	if c != 200 || res["invite"] != true || res["email"] != "friend@example.com" {
		t.Fatalf("preview: %d %v", c, res)
	}
	if c, res := joinWith(t, f, anon, inv.Code, inv.Password); c != 200 || res["fresh"] != true || res["joined"] != true {
		t.Fatalf("join: %d %v", c, res)
	}
	// Sign-up works as on a server: a new user in the shared account list,
	// although the app alone allows one account.
	f.c = f.signup("friend@example.com", bobKey)
	a.srv.refreshIndex()
	u, ok := a.srv.index.ByEmail("friend@example.com")
	if !ok || u.Role != store.RoleUser {
		t.Fatalf("friend in the shared list: %+v %v", u, ok)
	}
	if c := f.do("POST", "/api/hosts", map[string]any{"label": "friend-secret-host", "address": "10.9.9.9", "port": 22, "username": "u"}, nil); c != 201 {
		t.Fatalf("friend host: %d", c)
	}
	folder := "termiyou/users/friend@example.com/"
	eventually(t, "friend vault in their folder", func() bool { return w.s3.has(folder + "vault.json") })

	// Nobody can read anyone else's data: the vaults are ciphertext, and
	// neither person's key opens the other's vault file.
	w.s3.mu.Lock()
	friendRaw := append([]byte(nil), w.s3.objs[folder+"vault.json"]...)
	adminRaw := append([]byte(nil), w.s3.objs["termiyou/users/"+adminName+"/vault.json"]...)
	w.s3.mu.Unlock()
	if strings.Contains(string(friendRaw), "friend-secret-host") || strings.Contains(string(adminRaw), "admin-secret-host") {
		t.Fatal("a vault is readable in the bucket")
	}
	tmp := filepath.Join(t.TempDir(), "v.json")
	if err := os.WriteFile(tmp, friendRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{unlockKey, bobKey} {
		if _, err := store.Open(ctx, &store.FileBackend{Path: tmp}, k); err == nil {
			t.Fatalf("key %q opened the friend's vault file directly", k)
		}
	}
	// The admin cannot log in as the friend, and the friend's account is
	// managed in Settings, Users like any other.
	if _, code, _ := a.login("friend@example.com", unlockKey); code != 401 {
		t.Fatalf("wrong key for the friend: %d", code)
	}
	var users []adminUserView
	if c := a.do("GET", "/api/admin/users", nil, &users); c != 200 || len(users) != 2 {
		t.Fatalf("users: %d %+v", c, users)
	}

	// A Termiyou server on the same bucket treats the friend as a normal account.
	srv := newSyncInstance(t, w.fullProvider())
	fc, code, _ := srv.login("friend@example.com", bobKey)
	if code != 200 {
		t.Fatalf("friend on a server of the bucket: %d", code)
	}
	var hosts []store.Host
	if c := srv.doAs(fc, "GET", "/api/hosts", nil, &hosts); c != 200 || len(hosts) != 1 || hosts[0].Label != "friend-secret-host" {
		t.Fatalf("friend's hosts on the server: %d %+v", c, hosts)
	}

	// The friend adds another device with their own Add a device code, as a
	// user (not the administrator) of the bucket.
	var info map[string]any
	f.do("GET", "/api/info", nil, &info)
	if info["capabilities"].(map[string]any)["addDevice"] != true {
		t.Fatalf("users of a synced app can add devices: %v", info["capabilities"])
	}
	var jc map[string]string
	if c := f.do("POST", "/api/sync/join-code", map[string]string{"key": bobKey}, &jc); c != 200 {
		t.Fatalf("friend join code: %d", c)
	}
	g := w.device(t)
	if c, res := bcall(t, browser(t), "POST", g.ts.URL+"/api/sync/join", map[string]string{"code": jc["code"], "key": bobKey, "mode": "remote"}); c != 200 {
		t.Fatalf("second device: %d %v", c, res)
	}
	if _, code, _ := g.login("friend@example.com", bobKey); code != 200 {
		t.Fatalf("friend on the second device: %d", code)
	}
	if c := a.do("POST", "/api/sync/invite", map[string]string{"email": "friend@example.com", "key": unlockKey}, &out); c != 409 {
		t.Fatalf("invite an existing account: %d", c)
	}

	// Disabling the friend in Settings, Users stops their logins, as on a server.
	if c := a.do("POST", "/api/admin/users/"+u.ID+"/disable", map[string]string{}, nil); c != 200 {
		t.Fatalf("disable: %d", c)
	}
	f.srv.refreshIndex()
	if _, code, _ := f.login("friend@example.com", bobKey); code != 401 {
		t.Fatalf("disabled friend logs in: %d", code)
	}
}

func TestInviteOnDeviceWithAccount(t *testing.T) {
	w := newBucketWorld(t)
	a := w.owner(t)
	inv := w.invite(t, a, "carol@example.com")
	// Carol already used the app on her own: her account joins the bucket.
	d := w.device(t)
	d.c = d.signup("carol@example.com", bobKey)
	var res map[string]any
	if c := d.do("POST", "/api/sync/join", map[string]string{"code": inv.Code, "key": inv.Password, "mode": "remote"}, &res); c != 200 || res["fresh"] != false || res["joined"] != true {
		t.Fatalf("join with an account: %d %v", c, res)
	}
	if _, code, _ := d.login("carol@example.com", bobKey); code != 200 {
		t.Fatalf("carol logs in: %d", code)
	}
	a.srv.refreshIndex()
	if u, ok := a.srv.index.ByEmail("carol@example.com"); !ok || u.Role != store.RoleUser {
		t.Fatalf("carol in the shared list: %+v %v", u, ok)
	}
	// A device whose email is already in the bucket must merge instead.
	e := w.device(t)
	e.c = e.signup(adminName, bobKey)
	if c := e.do("POST", "/api/sync/join", map[string]string{"code": inv.Code, "key": inv.Password, "mode": "remote"}, &res); c != 409 || res["code"] != "remote-has-data" {
		t.Fatalf("same email: %d %v", c, res)
	}
}

func TestAppJoinsBucketWithAccountsLikeServer(t *testing.T) {
	w := newBucketWorld(t)
	a := w.owner(t)
	b := w.device(t)
	b.c = b.signup("bob@example.com", bobKey)
	b.do("POST", "/api/hosts", map[string]any{"label": "bob-host", "address": "10.1.1.1", "port": 22, "username": "u"}, nil)
	var out map[string]any
	if c := b.do("POST", "/api/sync/enable", w.settings(), &out); c != 200 || out["joined"] != true {
		t.Fatalf("enable on a bucket with accounts: %d %v", c, out)
	}
	a.srv.refreshIndex()
	if u, ok := a.srv.index.ByEmail("bob@example.com"); !ok || u.Role != store.RoleUser {
		t.Fatalf("bob in the shared list: %+v %v", u, ok)
	}
	bc, code, _ := b.login("bob@example.com", bobKey)
	if code != 200 {
		t.Fatalf("bob logs in: %d", code)
	}
	var hosts []store.Host
	if c := b.doAs(bc, "GET", "/api/hosts", nil, &hosts); c != 200 || len(hosts) != 1 {
		t.Fatalf("bob's data came along: %d %+v", c, hosts)
	}
	if _, code, _ := b.login(adminName, unlockKey); code != 200 {
		t.Fatalf("owner on bob's app: %d", code)
	}
	d := w.device(t)
	d.c = d.signup(adminName, bobKey)
	if c := d.do("POST", "/api/sync/enable", w.settings(), &out); c != 409 || out["code"] != "remote-has-data" {
		t.Fatalf("same email: %d %v", c, out)
	}
}

func TestFolderKeyIsDetectedAtSetUp(t *testing.T) {
	w := newBucketWorld(t)
	w.owner(t)
	// A key limited to users/dana@example.com/, made by the bucket owner by hand.
	w.guard.mu.Lock()
	w.guard.folders["AKIAFOLDERKEY"] = "termiyou/users/dana@example.com/"
	w.guard.mu.Unlock()
	manual := map[string]any{"bucket": "bkt", "region": "us-east-1", "endpoint": w.url, "pathStyle": true,
		"prefix": "termiyou/", "accessKey": "AKIAFOLDERKEY", "secretKey": "s"}
	d := w.device(t)
	d.c = d.signup("dana@example.com", bobKey)
	var out map[string]any
	if c := d.do("POST", "/api/sync/test", manual, &out); c != 200 || out["account"] != "dana@example.com" {
		t.Fatalf("test detects the folder: %d %v", c, out)
	}
	if c := d.do("POST", "/api/sync/enable", manual, &out); c != 200 {
		t.Fatalf("enable with a folder key: %d %v", c, out)
	}
	if !w.s3.has("termiyou/users/dana@example.com/account.json") {
		t.Fatalf("dana's folder: %v", w.keysWith("termiyou/users/dana@example.com/"))
	}
	d.c, _, _ = d.login("dana@example.com", bobKey)
	var st map[string]any
	if c := d.do("GET", "/api/sync", nil, &st); c != 200 || st["account"] != "dana@example.com" {
		t.Fatalf("sync state: %v", st)
	}
	if c := d.do("POST", "/api/sync/invite", map[string]string{"email": "x@example.com", "key": bobKey}, &out); c != 409 || out["code"] != "folderkey" {
		t.Fatalf("invite with a folder key: %d %v", c, out)
	}
	// Sign-up on that device is only for the folder's account.
	if code, body := bcall(t, browser(t), "POST", d.ts.URL+"/api/auth/signup", map[string]string{"email": "other@example.com", "key": bobKey}); code != 403 && code != 409 {
		t.Fatalf("sign-up with another email: %d %v", code, body)
	}
	e := w.device(t)
	e.c = e.signup("dana@example.com", bobKey)
	if c := e.do("POST", "/api/sync/enable", manual, &out); c != 409 || out["code"] != "remote-has-data" {
		t.Fatalf("second device with data: %d %v", c, out)
	}
	bad := map[string]any{"bucket": "bkt", "region": "us-east-1", "endpoint": w.url, "pathStyle": true,
		"prefix": "termiyou/", "accessKey": "AKIAFOLDERKEY", "secretKey": "s"}
	// From an account of another email the folder key reaches nothing.
	o := w.device(t)
	o.c = o.signup("someone@example.com", bobKey)
	if c := o.do("POST", "/api/sync/test", bad, &out); c != 502 {
		t.Fatalf("folder key of another account: %d %v", c, out)
	}
}

func TestFolderAccountSignUp(t *testing.T) {
	w := newBucketWorld(t)
	w.guard.mu.Lock()
	w.guard.folders["AKIAFOLDERKEY"] = "termiyou/users/erin@example.com/"
	w.guard.mu.Unlock()
	// A folder key in an invite (the bucket owner made it by hand): a new
	// install joins and only that email can sign up, with the given id.
	st := store.S3Settings{Bucket: "bkt", Region: "us-east-1", Endpoint: w.url, PathStyle: true, Prefix: "termiyou/",
		AccessKey: "AKIAFOLDERKEY", SecretKey: "s", Account: "erin@example.com", AccountID: "erin-id"}
	code, err := store.EncryptJoin(store.JoinPayload{Email: "erin@example.com", S3: st, Invite: true}, "PASS")
	if err != nil {
		t.Fatal(err)
	}
	d := w.device(t)
	if c, res := joinWith(t, d, browser(t), code, "PASS"); c != 200 || res["joined"] != false {
		t.Fatalf("join: %d %v", c, res)
	}
	if c, body := bcall(t, browser(t), "POST", d.ts.URL+"/api/auth/signup", map[string]string{"email": "other@example.com", "key": bobKey}); c != 403 || body["code"] != "folderaccount" {
		t.Fatalf("other email: %d %v", c, body)
	}
	d.c = d.signup("erin@example.com", bobKey)
	if u, ok := d.srv.index.ByEmail("erin@example.com"); !ok || u.ID != "erin-id" {
		t.Fatalf("erin: %+v %v", u, ok)
	}
	if w.guard.deniedCount() != 0 {
		t.Fatalf("outside the folder: %v", w.guard.denied)
	}
	// The folder now has data: a used device must use Connect a device.
	e := w.device(t)
	e.c = e.signup("erin@example.com", bobKey)
	var out map[string]any
	if c := e.do("POST", "/api/sync/join", map[string]string{"code": code, "key": "PASS", "mode": "remote"}, &out); c != 409 || out["code"] != "remote-has-data" {
		t.Fatalf("second device: %d %v", c, out)
	}
}

func TestInviteGuardsAndFailures(t *testing.T) {
	w := newBucketWorld(t)
	a := w.device(t)
	a.c = a.signup(adminName, unlockKey)
	var out map[string]any
	if c := a.do("POST", "/api/sync/invite", map[string]string{"email": "x@example.com", "key": unlockKey}, &out); c != 409 || out["code"] != "disabled" {
		t.Fatalf("sync off: %d %v", c, out)
	}
	plain := newTestServer(t, nil)
	pc := plain.signup(adminName, unlockKey)
	if c := plain.doAs(pc, "POST", "/api/sync/invite", map[string]string{}, nil); c != 404 {
		t.Fatalf("no app sync: %d", c)
	}
	a.do("POST", "/api/sync/enable", w.settings(), nil)
	a.c, _, _ = a.login(adminName, unlockKey)
	if c, _, _ := rawReq(t, a.c, "POST", a.ts.URL+"/api/sync/invite", strings.NewReader("{"), "application/json"); c != 400 {
		t.Fatalf("bad JSON: %d", c)
	}
	inv := w.invite(t, a, "z@example.com")

	// The invite's bucket cannot be reached.
	w.guard.setFail(func(m, k string) int { return status500(strings.Contains(k, ".probe-")) })
	if c, res := joinWith(t, w.device(t), browser(t), inv.Code, inv.Password); c != 502 || !strings.Contains(fmt.Sprint(res["error"]), "cannot reach") {
		t.Fatalf("unreachable: %d %v", c, res)
	}
	// The account list cannot be read.
	w.guard.setFail(func(m, k string) int { return status500(m == "GET" && k == "termiyou/users.json") })
	if c, res := joinWith(t, w.device(t), browser(t), inv.Code, inv.Password); c != 502 {
		t.Fatalf("index failure: %d %v", c, res)
	}
	// The device's account cannot be added.
	d := w.device(t)
	d.c = d.signup("z@example.com", bobKey)
	w.guard.setFail(func(m, k string) int {
		return status500(m == "PUT" && strings.HasPrefix(k, "termiyou/users/z@example.com/"))
	})
	if c := d.do("POST", "/api/sync/join", map[string]string{"code": inv.Code, "key": inv.Password, "mode": "remote"}, &out); c != 502 || out["code"] != "copy" {
		t.Fatalf("add failure: %d %v", c, out)
	}
	w.guard.setFail(nil)
	// The settings cannot be saved on the device.
	g := w.device(t)
	if err := os.Mkdir(filepath.Join(g.root, "sync.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if c, res := joinWith(t, g, browser(t), inv.Code, inv.Password); c != 500 {
		t.Fatalf("sync file failure: %d %v", c, res)
	}
	// An empty folder filled by another device at the same moment.
	w2 := newBucketWorld(t)
	o := w2.owner(t)
	inv2 := w2.invite(t, o, "y@example.com")
	w2.s3.mu.Lock()
	w2.s3.objs = map[string][]byte{}
	w2.s3.mu.Unlock()
	w2.guard.setFail(func(m, k string) int {
		if m == "PUT" && k == "termiyou/users.json" {
			return http.StatusPreconditionFailed
		}
		return 0
	})
	h := w2.device(t)
	h.c = h.signup("y@example.com", bobKey)
	if c := h.do("POST", "/api/sync/join", map[string]string{"code": inv2.Code, "key": inv2.Password, "mode": "remote"}, &out); c != 409 || out["code"] != "remote-has-data" {
		t.Fatalf("race: %d %v", c, out)
	}
}

func TestMaxUsersFollowsTheStorage(t *testing.T) {
	w := newBucketWorld(t)
	a := w.device(t)
	set := func(n int) {
		a.srv.cfgMu.Lock()
		a.srv.cfg.MaxUsers = n
		a.srv.cfgMu.Unlock()
	}
	if got := a.srv.maxUsers(); got != 1 {
		t.Fatalf("local app: %d", got)
	}
	a.c = a.signup(adminName, unlockKey)
	a.do("POST", "/api/sync/enable", w.settings(), nil)
	for in, want := range map[int]int{1: sharedMaxUsers, 0: 0, 500: 500} {
		set(in)
		if got := a.srv.maxUsers(); got != want {
			t.Fatalf("shared bucket with MaxUsers %d: %d, want %d", in, got, want)
		}
	}
	plain := newTestServer(t, func(c *Config) { c.MaxUsers = 7 })
	if got := plain.srv.maxUsers(); got != 7 {
		t.Fatalf("server: %d", got)
	}
}

func TestInvitePassword(t *testing.T) {
	p := newInvitePassword()
	if len(p) != 29 || strings.Count(p, "-") != 5 {
		t.Fatalf("password: %q", p)
	}
	if p == newInvitePassword() {
		t.Fatal("passwords must differ")
	}
}

func TestInviteKeyCheck(t *testing.T) {
	w := newBucketWorld(t)
	a := w.owner(t)
	// Wrong keys count against the lockout, like a login.
	got429 := false
	for i := 0; i < 20 && !got429; i++ {
		c := a.do("POST", "/api/sync/invite", map[string]string{"email": "x@example.com", "key": "wrong-key-123456"}, nil)
		got429 = c == 429
	}
	if !got429 {
		t.Fatal("repeated wrong keys must be throttled")
	}
	// The key file cannot be read.
	w.guard.setFail(func(m, k string) int { return status500(m == "GET" && k == "termiyou/users/"+adminName+"/keys.json") })
	b := w.device(t)
	b.c = b.signup("bob@example.com", bobKey)
	b.do("POST", "/api/sync/enable", w.settings(), nil)
	w.guard.setFail(nil)
	b.c, _, _ = b.login("bob@example.com", bobKey)
	w.guard.setFail(func(m, k string) int { return status500(m == "GET" && k == "termiyou/users/bob@example.com/keys.json") })
	if c := b.do("POST", "/api/sync/join-code", map[string]string{"key": bobKey}, nil); c != 500 {
		t.Fatalf("keys read failure: %d", c)
	}
	w.guard.setFail(nil)
	// No app sync on a server.
	plain := newTestServer(t, nil)
	pc := plain.signup(adminName, unlockKey)
	if c := plain.doAs(pc, "POST", "/api/sync/join-code", map[string]string{"key": unlockKey}, nil); c != 404 {
		t.Fatalf("join code without app sync: %d", c)
	}
}
