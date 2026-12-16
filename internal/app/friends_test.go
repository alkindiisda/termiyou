package app

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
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

const (
	friendsIAMKey    = "AKIAMANAGEFRIENDS"
	friendsIAMSecret = "iam-secret-for-tests"
)

// friendsIAM is an in-memory AWS IAM query API that also tells the fake S3
// which folder each friend key may use (from the user's inline policy).
type friendsIAM struct {
	mu    sync.Mutex
	users map[string]*friendsIAMUser
	fail  map[string]bool
	n     int
}

type friendsIAMUser struct {
	boundary string
	policy   string
	keys     []string
}

func (f *friendsIAM) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	act, name := r.PostForm.Get("Action"), r.PostForm.Get("UserName")
	f.mu.Lock()
	defer f.mu.Unlock()
	fail := func(status int, code string) {
		w.WriteHeader(status)
		fmt.Fprintf(w, "<ErrorResponse><Error><Code>%s</Code><Message>%s</Message></Error></ErrorResponse>", html.EscapeString(code), html.EscapeString(act))
	}
	if !strings.Contains(r.Header.Get("Authorization"), "Credential="+friendsIAMKey+"/") {
		fail(403, "InvalidClientTokenId")
		return
	}
	if f.fail[act] {
		fail(500, "ServiceFailure")
		return
	}
	u := f.users[name]
	if u == nil && act != "ListUsers" && act != "CreateUser" {
		fail(404, "NoSuchEntity")
		return
	}
	switch act {
	case "ListUsers":
		fmt.Fprint(w, "<ListUsersResponse><ListUsersResult><Users/><IsTruncated>false</IsTruncated></ListUsersResult></ListUsersResponse>")
	case "CreateUser":
		f.users[name] = &friendsIAMUser{boundary: r.PostForm.Get("PermissionsBoundary")}
		fmt.Fprint(w, "<CreateUserResponse/>")
	case "PutUserPolicy":
		u.policy = r.PostForm.Get("PolicyDocument")
		fmt.Fprint(w, "<PutUserPolicyResponse/>")
	case "CreateAccessKey":
		f.n++
		k := fmt.Sprintf("AKIAFRIEND%04d", f.n)
		u.keys = append(u.keys, k)
		fmt.Fprintf(w, "<CreateAccessKeyResponse><CreateAccessKeyResult><AccessKey><AccessKeyId>%s</AccessKeyId><SecretAccessKey>sk-%s</SecretAccessKey></AccessKey></CreateAccessKeyResult></CreateAccessKeyResponse>", html.EscapeString(k), html.EscapeString(k))
	case "ListAccessKeys":
		var b strings.Builder
		for _, k := range u.keys {
			b.WriteString("<member><AccessKeyId>" + html.EscapeString(k) + "</AccessKeyId></member>")
		}
		fmt.Fprintf(w, "<ListAccessKeysResponse><ListAccessKeysResult><AccessKeyMetadata>%s</AccessKeyMetadata></ListAccessKeysResult></ListAccessKeysResponse>", b.String())
	case "DeleteAccessKey":
		u.keys = nil
		fmt.Fprint(w, "<DeleteAccessKeyResponse/>")
	case "DeleteUserPolicy":
		u.policy = ""
		fmt.Fprint(w, "<DeleteUserPolicyResponse/>")
	case "DeleteUser":
		delete(f.users, name)
		fmt.Fprint(w, "<DeleteUserResponse/>")
	}
}

var policyFolderRe = regexp.MustCompile(`arn:aws:s3:::bkt/([^"*]+)\*`)

// folderOf returns the folder a friend access key may use, or "" when the key
// does not exist (never created, or revoked).
func (f *friendsIAM) folderOf(key string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, u := range f.users {
		for _, k := range u.keys {
			if k == key {
				if m := policyFolderRe.FindStringSubmatch(u.policy); m != nil {
					return m[1]
				}
			}
		}
	}
	return ""
}

func (f *friendsIAM) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.users)
}

// guardS3 enforces the friend keys' folder policies in front of the fake S3,
// as AWS would: a friend key may only touch objects and listings in its folder.
type guardS3 struct {
	s3     *syncS3
	iam    *friendsIAM
	mu     sync.Mutex
	denied []string
	// fail answers matching requests (method, object key or "?"+list prefix)
	// with the returned status; 0 lets them through.
	fail func(method, target string) int
}

var credRe = regexp.MustCompile(`Credential=([^/]+)/`)

func (g *guardS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	fail := g.fail
	g.mu.Unlock()
	if fail != nil {
		target := strings.TrimPrefix(r.URL.Path, "/bkt/")
		if target == "" {
			target = "?" + r.URL.Query().Get("prefix")
		}
		if code := fail(r.Method, target); code != 0 {
			w.WriteHeader(code)
			return
		}
	}
	m := credRe.FindStringSubmatch(r.Header.Get("Authorization"))
	if m != nil && strings.HasPrefix(m[1], "AKIAFRIEND") {
		folder := g.iam.folderOf(m[1])
		key := strings.TrimPrefix(r.URL.Path, "/bkt/")
		target := key
		if key == "" {
			target = r.URL.Query().Get("prefix")
		}
		if folder == "" || !strings.HasPrefix(target, folder) {
			g.mu.Lock()
			g.denied = append(g.denied, r.Method+" "+target)
			g.mu.Unlock()
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, "<Error><Code>AccessDenied</Code></Error>")
			return
		}
	}
	g.s3.ServeHTTP(w, r)
}

func (g *guardS3) deniedCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.denied)
}

type friendsWorld struct {
	iam    *friendsIAM
	s3     *syncS3
	guard  *guardS3
	url    string // the fake S3
	iamURL string
}

func newFriendsWorld(t *testing.T) *friendsWorld {
	t.Helper()
	w := &friendsWorld{iam: &friendsIAM{users: map[string]*friendsIAMUser{}, fail: map[string]bool{}}, s3: &syncS3{objs: map[string][]byte{}}}
	w.guard = &guardS3{s3: w.s3, iam: w.iam}
	s3srv := httptest.NewServer(w.guard)
	iamsrv := httptest.NewServer(w.iam)
	t.Cleanup(s3srv.Close)
	t.Cleanup(iamsrv.Close)
	w.url, w.iamURL = s3srv.URL, iamsrv.URL
	return w
}

// device starts an app's built-in server; iam is the IAM endpoint or "".
func (w *friendsWorld) device(t *testing.T, iam string) *tenv {
	t.Helper()
	root := t.TempDir()
	e := newTestServerAt(t, root, func(c *Config) {
		local, err := store.NewFileProvider(root, "")
		if err != nil {
			t.Fatal(err)
		}
		sw := store.NewSwitchProvider(local)
		c.Provider = sw
		c.IAMEndpoint = iam
		c.AppSync = &AppSync{Switch: sw, Local: local, File: store.NewSyncFile(filepath.Join(root, "sync.json")), Interval: time.Hour}
	})
	t.Cleanup(e.srv.Close)
	return e
}

func (w *friendsWorld) settings() map[string]any {
	return map[string]any{"bucket": "bkt", "region": "us-east-1", "endpoint": w.url, "pathStyle": true,
		"prefix": "termiyou/", "accessKey": testAccessKey, "secretKey": testSecretKey}
}

func (w *friendsWorld) keysWith(prefix string) []string {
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

func iamCreds() map[string]string {
	return map[string]string{"accessKey": friendsIAMKey, "secretKey": friendsIAMSecret}
}

func (g *guardS3) setFail(f func(method, target string) int) {
	g.mu.Lock()
	g.fail = f
	g.mu.Unlock()
}

func status500(fail bool) int {
	if fail {
		return http.StatusInternalServerError
	}
	return 0
}

// fullProvider is the bucket with the owner's key, as a server would use it.
func (w *friendsWorld) fullProvider() *store.S3Provider {
	return store.S3Settings{Bucket: "bkt", Region: "us-east-1", Endpoint: w.url, PathStyle: true,
		Prefix: "termiyou/", AccessKey: testAccessKey, SecretKey: testSecretKey}.Provider()
}

// owner starts the bucket owner's app with sync on and the IAM key saved.
func (w *friendsWorld) owner(t *testing.T) *tenv {
	t.Helper()
	a := w.device(t, w.iamURL)
	a.c = a.signup(adminName, unlockKey)
	if c := a.do("POST", "/api/hosts", map[string]any{"label": "admin-secret-host", "address": "10.0.0.1", "port": 22, "username": "u"}, nil); c != 201 {
		t.Fatalf("host: %d", c)
	}
	var out map[string]any
	if c := a.do("POST", "/api/sync/enable", w.settings(), &out); c != 200 {
		t.Fatalf("enable: %d %v", c, out)
	}
	a.c, _, _ = a.login(adminName, unlockKey)
	if c := a.do("POST", "/api/sync/friends/iam", iamCreds(), &out); c != 200 {
		t.Fatalf("set IAM: %d %v", c, out)
	}
	return a
}

type invite struct {
	Code, Password string
	Friend         friendView
}

func (w *friendsWorld) invite(t *testing.T, a *tenv, email string) invite {
	t.Helper()
	var inv invite
	if c := a.do("POST", "/api/sync/friends", map[string]string{"email": email}, &inv); c != 201 {
		t.Fatalf("invite %s: %d", email, c)
	}
	return inv
}

func joinWith(t *testing.T, d *tenv, c *http.Client, code, pass string) (int, map[string]any) {
	t.Helper()
	return bcall(t, c, "POST", d.ts.URL+"/api/sync/join", map[string]string{"code": code, "key": pass, "mode": "remote"})
}

func TestFriendsUseBucketLikeServerAccounts(t *testing.T) {
	w := newFriendsWorld(t)
	ctx := context.Background()
	a := w.owner(t)

	var fr map[string]any
	if c := a.do("GET", "/api/sync/friends", nil, &fr); c != 200 || fr["iam"].(map[string]any)["accessKey"] != "****ENDS" {
		t.Fatalf("friends: %d %v", c, fr)
	}
	b, _ := json.Marshal(fr)
	if strings.Contains(string(b), friendsIAMSecret) {
		t.Fatalf("the IAM secret leaks: %s", b)
	}
	// The IAM secret is in no file on disk and not in plain text in the bucket.
	filepath.Walk(a.root, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			if data, _ := os.ReadFile(p); strings.Contains(string(data), friendsIAMSecret) {
				t.Errorf("IAM secret in plain text in %s", p)
			}
		}
		return nil
	})

	inv := w.invite(t, a, "Friend@Example.com")
	folder := "termiyou/users/friend@example.com/"
	if inv.Friend.Email != "friend@example.com" || inv.Friend.Folder != folder || len(inv.Password) != 29 {
		t.Fatalf("invite: %+v", inv)
	}
	// Like a sign-up on a server: the friend is in the shared account list.
	shared, ok := a.srv.index.ByEmail("friend@example.com")
	if !ok || shared.Role != store.RoleUser || shared.ID != inv.Friend.ID {
		t.Fatalf("shared account: %+v %v", shared, ok)
	}

	// The friend's new install opens the invite and signs up with their own key.
	f := w.device(t, "")
	anon := browser(t)
	c, res := bcall(t, anon, "POST", f.ts.URL+"/api/sync/join-preview", map[string]string{"code": inv.Code, "key": inv.Password})
	if c != 200 || res["invite"] != true || res["email"] != "friend@example.com" {
		t.Fatalf("preview: %d %v", c, res)
	}
	if c, res := joinWith(t, f, anon, inv.Code, inv.Password); c != 200 || res["fresh"] != true {
		t.Fatalf("join: %d %v", c, res)
	}
	var st map[string]any
	if code, body := bcall(t, anon, "POST", f.ts.URL+"/api/auth/signup", map[string]string{"email": "other@example.com", "key": bobKey}); code != 403 || body["code"] != "folderaccount" {
		t.Fatalf("sign-up with another email: %d %v", code, body)
	}
	f.c = f.signup("friend@example.com", bobKey)
	if c := f.do("GET", "/api/sync", nil, &st); c != 200 || st["account"] != "friend@example.com" {
		t.Fatalf("friend sync state: %d %v", c, st)
	}
	if c := f.do("POST", "/api/hosts", map[string]any{"label": "friend-secret-host", "address": "10.9.9.9", "port": 22, "username": "u"}, nil); c != 201 {
		t.Fatalf("friend host: %d", c)
	}
	eventually(t, "friend vault in the server folder", func() bool { return w.s3.has(folder + "vault.json") })
	if !w.s3.has(folder+"account.json") || !w.s3.has(folder+"keys.json") {
		t.Fatalf("friend folder: %v", w.keysWith(folder))
	}
	if d := w.guard.deniedCount(); d != 0 {
		t.Fatalf("the friend's app touched something outside its folder: %v", w.guard.denied)
	}
	// The friend's own account list has the id of the shared one.
	fix, err := store.OpenIndex(ctx, store.S3Settings{Bucket: "bkt", Region: "us-east-1", Endpoint: w.url, PathStyle: true,
		Prefix: "termiyou/", AccessKey: testAccessKey, SecretKey: testSecretKey, Account: "friend@example.com"}.Provider().Index())
	if err != nil {
		t.Fatal(err)
	}
	if u, ok := fix.ByEmail("friend@example.com"); !ok || u.ID != shared.ID || fix.Count() != 1 {
		t.Fatalf("friend account list: %+v %v %d", u, ok, fix.Count())
	}

	// A Termiyou server on the same bucket treats the friend as a normal account.
	srv := newSyncInstance(t, w.fullProvider())
	fc, code, _ := srv.login("friend@example.com", bobKey)
	if code != 200 {
		t.Fatalf("friend logs in on a server of the bucket: %d", code)
	}
	var hosts []store.Host
	if c := srv.doAs(fc, "GET", "/api/hosts", nil, &hosts); c != 200 || len(hosts) != 1 || hosts[0].Label != "friend-secret-host" {
		t.Fatalf("friend's hosts on the server: %d %+v", c, hosts)
	}

	// Isolation: the friend's key reaches nothing outside the folder, and the
	// data in the bucket is ciphertext.
	fs, _, _ := store.NewSyncFile(filepath.Join(f.root, "sync.json")).Load()
	for _, key := range []string{"termiyou/users.json", "termiyou/users/" + adminName + "/vault.json"} {
		other := &store.S3Backend{Bucket: "bkt", Region: "us-east-1", Endpoint: w.url, PathStyle: true, AccessKey: fs.AccessKey, SecretKey: fs.SecretKey, Key: key}
		if _, err := other.Load(ctx); err == nil {
			t.Fatalf("the friend's key opened %s", key)
		}
	}
	lister := &store.S3Backend{Bucket: "bkt", Region: "us-east-1", Endpoint: w.url, PathStyle: true, AccessKey: fs.AccessKey, SecretKey: fs.SecretKey}
	if _, err := lister.List(ctx, "termiyou/"); err == nil {
		t.Fatal("the friend's key must not list the bucket")
	}
	w.s3.mu.Lock()
	raw := string(w.s3.objs[folder+"vault.json"])
	w.s3.mu.Unlock()
	if strings.Contains(raw, "friend-secret-host") {
		t.Fatal("the friend's vault is readable in the bucket")
	}

	// The friend adds another device with their own code.
	var jc map[string]string
	if c := f.do("POST", "/api/sync/join-code", map[string]string{"key": bobKey}, &jc); c != 200 {
		t.Fatalf("friend join code: %d", c)
	}
	g := w.device(t, "")
	if c, res := bcall(t, browser(t), "POST", g.ts.URL+"/api/sync/join", map[string]string{"code": jc["code"], "key": bobKey, "mode": "remote"}); c != 200 {
		t.Fatalf("second device: %d %v", c, res)
	}
	if _, code, _ := g.login("friend@example.com", bobKey); code != 200 {
		t.Fatalf("friend on the second device: %d", code)
	}

	// The invite works once for a new account; on another device with an
	// account of another email it is refused.
	o := w.device(t, "")
	o.c = o.signup("someone@example.com", unlockKey)
	if c := o.do("POST", "/api/sync/join", map[string]string{"code": inv.Code, "key": inv.Password, "mode": "remote"}, &res); c != 409 || res["code"] != "otheraccount" {
		t.Fatalf("other account: %d %v", c, res)
	}

	// Disabling the friend in Settings, Users revokes their key at once.
	if c := a.do("POST", "/api/admin/users/"+shared.ID+"/disable", map[string]string{}, nil); c != 200 {
		t.Fatalf("disable: %d", c)
	}
	if w.iam.count() != 0 {
		t.Fatal("disabling must delete the friend's IAM user")
	}
	if _, err := lister.List(ctx, folder); err == nil {
		t.Fatal("a revoked key must stop working")
	}
	if c := a.do("GET", "/api/sync/friends", nil, &fr); c != 200 || len(fr["friends"].([]any)) != 0 {
		t.Fatalf("friend list after disable: %v", fr)
	}

	// A new invite gives the same account a new key and enables it again; on a
	// new install the friend logs in to their existing data.
	inv2 := w.invite(t, a, "friend@example.com")
	if u, _ := a.srv.index.ByEmail("friend@example.com"); u.Disabled || u.ID != shared.ID {
		t.Fatalf("re-invited account: %+v", u)
	}
	h := w.device(t, "")
	if c, res := joinWith(t, h, browser(t), inv2.Code, inv2.Password); c != 200 || res["fresh"] != false {
		t.Fatalf("join again: %d %v", c, res)
	}
	if _, code, _ := h.login("friend@example.com", bobKey); code != 200 {
		t.Fatalf("friend logs in to existing data: %d", code)
	}

	// Remove in the Friends list revokes and disables; delete in Settings,
	// Users removes the folder, as on a server.
	if c := a.do("DELETE", "/api/sync/friends/friend@example.com", nil, &fr); c != 200 {
		t.Fatalf("remove: %d", c)
	}
	if u, _ := a.srv.index.ByEmail("friend@example.com"); !u.Disabled {
		t.Fatal("remove must disable the account")
	}
	if c := a.do("DELETE", "/api/sync/friends/friend@example.com", nil, nil); c != 404 {
		t.Fatalf("remove twice: %d", c)
	}
	if c := a.do("DELETE", "/api/admin/users/"+shared.ID, nil, nil); c != 200 {
		t.Fatalf("delete: %d", c)
	}
	if left := w.keysWith(folder); len(left) != 0 {
		t.Fatalf("friend data left: %v", left)
	}
	if !w.s3.has("termiyou/users/" + adminName + "/vault.json") {
		t.Fatal("the admin's data must stay")
	}
}

func TestAppJoinsBucketWithAccountsLikeServer(t *testing.T) {
	w := newFriendsWorld(t)
	a := w.owner(t)

	// Another app with its own account turns on sync with the same bucket: it
	// joins like a server would, and its account is added as a user.
	b := w.device(t, "")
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
	// The owner can log in on bob's app too, as on a server, and new accounts
	// can sign up: the one-owner limit of the app no longer applies.
	if _, code, _ := b.login(adminName, unlockKey); code != 200 {
		t.Fatalf("owner on bob's app: %d", code)
	}
	b.signup("carol@example.com", unlockKey)
	if u, ok := a.srv.index.ByEmail("carol@example.com"); !ok && func() bool { a.srv.refreshIndex(); u, ok = a.srv.index.ByEmail("carol@example.com"); return !ok }() {
		t.Fatalf("carol in the shared list: %+v", u)
	}

	// An email that already has an account in the bucket must merge instead.
	d := w.device(t, "")
	d.c = d.signup(adminName, bobKey)
	if c := d.do("POST", "/api/sync/enable", w.settings(), &out); c != 409 || out["code"] != "remote-has-data" {
		t.Fatalf("same email: %d %v", c, out)
	}
}

func TestFolderKeyIsDetectedAtSetUp(t *testing.T) {
	w := newFriendsWorld(t)
	a := w.owner(t)
	inv := w.invite(t, a, "dana@example.com")
	p, err := store.DecryptJoin(inv.Code, inv.Password)
	if err != nil {
		t.Fatal(err)
	}
	// Dana types the bucket and her key in Set up sync, without any folder.
	manual := map[string]any{"bucket": "bkt", "region": "us-east-1", "endpoint": w.url, "pathStyle": true,
		"prefix": "termiyou/", "accessKey": p.S3.AccessKey, "secretKey": p.S3.SecretKey}
	d := w.device(t, "")
	d.c = d.signup("dana@example.com", bobKey)
	var out map[string]any
	if c := d.do("POST", "/api/sync/test", manual, &out); c != 200 || out["account"] != "dana@example.com" {
		t.Fatalf("test detects the folder: %d %v", c, out)
	}
	if c := d.do("POST", "/api/sync/enable", manual, &out); c != 200 {
		t.Fatalf("enable with a folder key: %d %v", c, out)
	}
	if !w.s3.has("termiyou/users/dana@example.com/account.json") || w.guard.deniedCount() == 0 {
		t.Fatalf("dana's folder: %v (denied %d)", w.keysWith("termiyou/users/dana@example.com/"), w.guard.deniedCount())
	}
	d.c, _, _ = d.login("dana@example.com", bobKey)
	var st map[string]any
	if c := d.do("GET", "/api/sync", nil, &st); c != 200 || st["account"] != "dana@example.com" {
		t.Fatalf("sync state: %v", st)
	}
	// Her key cannot manage friends, and a second device with data is refused.
	if c := d.do("GET", "/api/sync/friends", nil, &out); c != 409 || out["code"] != "folderkey" {
		t.Fatalf("friends with a folder key: %d %v", c, out)
	}
	e := w.device(t, "")
	e.c = e.signup("dana@example.com", bobKey)
	if c := e.do("POST", "/api/sync/enable", manual, &out); c != 409 || out["code"] != "remote-has-data" {
		t.Fatalf("second device with data: %d %v", c, out)
	}
	// A key that works nowhere is still an error.
	bad := map[string]any{"bucket": "bkt", "region": "us-east-1", "endpoint": w.url, "pathStyle": true,
		"prefix": "termiyou/", "accessKey": "AKIAFRIEND9999", "secretKey": "x"}
	if c := e.do("POST", "/api/sync/test", bad, &out); c != 502 {
		t.Fatalf("unknown key: %d", c)
	}
}

func TestFriendsGuards(t *testing.T) {
	w := newFriendsWorld(t)
	a := w.device(t, w.iamURL)
	a.c = a.signup(adminName, unlockKey)
	var out map[string]any
	for _, rq := range []struct{ m, p string }{
		{"GET", "/api/sync/friends"}, {"POST", "/api/sync/friends/iam"}, {"DELETE", "/api/sync/friends/iam"},
		{"POST", "/api/sync/friends"}, {"DELETE", "/api/sync/friends/x@example.com"},
	} {
		if c := a.do(rq.m, rq.p, map[string]string{}, &out); c != 409 || out["code"] != "disabled" {
			t.Fatalf("%s %s with sync off: %d %v", rq.m, rq.p, c, out)
		}
	}
	plain := newTestServer(t, nil)
	pc := plain.signup(adminName, unlockKey)
	if c := plain.doAs(pc, "GET", "/api/sync/friends", nil, nil); c != 404 {
		t.Fatalf("no app sync: %d", c)
	}
	n := w.device(t, "")
	n.c = n.signup(adminName, unlockKey)
	ns := w.settings()
	ns["prefix"] = "other/"
	n.do("POST", "/api/sync/enable", ns, nil)
	n.c, _, _ = n.login(adminName, unlockKey)
	if c := n.do("GET", "/api/sync/friends", nil, &out); c != 409 || out["code"] != "notaws" {
		t.Fatalf("not AWS: %d %v", c, out)
	}

	a.do("POST", "/api/sync/enable", w.settings(), nil)
	a.c, _, _ = a.login(adminName, unlockKey)
	if c := a.do("POST", "/api/sync/friends", map[string]string{"email": "x@example.com"}, &out); c != 409 || out["code"] != "noiam" {
		t.Fatalf("invite without IAM: %d %v", c, out)
	}
	if c := a.do("POST", "/api/sync/friends/iam", map[string]string{"accessKey": "AKIAWRONG", "secretKey": "x"}, &out); c != 502 {
		t.Fatalf("wrong IAM key: %d", c)
	}
	if c := a.do("POST", "/api/sync/friends/iam", map[string]string{"accessKey": "a", "secretKey": "b", "boundary": "nope"}, nil); c != 400 {
		t.Fatalf("bad boundary: %d", c)
	}
	if c, _, _ := rawReq(t, a.c, "POST", a.ts.URL+"/api/sync/friends/iam", strings.NewReader("{"), "application/json"); c != 400 {
		t.Fatalf("bad JSON: %d", c)
	}
	a.do("POST", "/api/sync/friends/iam", map[string]string{"accessKey": friendsIAMKey, "secretKey": friendsIAMSecret, "boundary": "arn:aws:iam::123456789012:policy/termiyou-friends"}, nil)
	if c, _, _ := rawReq(t, a.c, "POST", a.ts.URL+"/api/sync/friends", strings.NewReader("{"), "application/json"); c != 400 {
		t.Fatalf("bad JSON: %d", c)
	}
	if c := a.do("POST", "/api/sync/friends", map[string]string{"email": "nope"}, &out); c != 400 {
		t.Fatalf("bad email: %d", c)
	}
	if c := a.do("POST", "/api/sync/friends", map[string]string{"email": adminName}, &out); c != 409 || out["code"] != "admin" {
		t.Fatalf("invite the admin: %d %v", c, out)
	}
	if c := a.do("DELETE", "/api/sync/friends/nobody@example.com", nil, nil); c != 404 {
		t.Fatalf("remove unknown: %d", c)
	}

	// IAM failure on invite: no account and no key are left.
	w.iam.mu.Lock()
	w.iam.fail["CreateUser"] = true
	w.iam.mu.Unlock()
	if c := a.do("POST", "/api/sync/friends", map[string]string{"email": "x@example.com"}, &out); c != 502 {
		t.Fatalf("IAM failure: %d %v", c, out)
	}
	if _, ok := a.srv.index.ByEmail("x@example.com"); ok {
		t.Fatal("a failed invite must not leave an account")
	}
	w.iam.mu.Lock()
	w.iam.fail["CreateUser"] = false
	w.iam.mu.Unlock()
	inv := w.invite(t, a, "x@example.com")
	w.iam.mu.Lock()
	for _, u := range w.iam.users {
		if u.boundary != "arn:aws:iam::123456789012:policy/termiyou-friends" {
			t.Errorf("boundary not set: %q", u.boundary)
		}
	}
	w.iam.mu.Unlock()
	if c := a.do("POST", "/api/sync/friends", map[string]string{"email": "x@example.com"}, &out); c != 409 || out["code"] != "exists" {
		t.Fatalf("second invite: %d %v", c, out)
	}
	// Revoking fails at IAM: the account is not disabled or deleted.
	w.iam.mu.Lock()
	w.iam.fail["DeleteUser"] = true
	w.iam.mu.Unlock()
	if c := a.do("DELETE", "/api/sync/friends/x@example.com", nil, &out); c != 502 {
		t.Fatalf("IAM failure on remove: %d %v", c, out)
	}
	if c := a.do("POST", "/api/admin/users/"+inv.Friend.ID+"/disable", map[string]string{}, nil); c != 502 {
		t.Fatalf("IAM failure on disable: %d", c)
	}
	if c := a.do("DELETE", "/api/admin/users/"+inv.Friend.ID, nil, nil); c != 502 {
		t.Fatalf("IAM failure on delete: %d", c)
	}
	if u, _ := a.srv.index.ByEmail("x@example.com"); u.Disabled {
		t.Fatal("the account must stay enabled when the key could not be revoked")
	}
	w.iam.mu.Lock()
	w.iam.fail["DeleteUser"] = false
	w.iam.mu.Unlock()
	// Without the IAM key a friend cannot be revoked.
	a.do("DELETE", "/api/sync/friends/iam", nil, nil)
	if c := a.do("DELETE", "/api/sync/friends/x@example.com", nil, &out); c != 409 {
		t.Fatalf("remove without IAM: %d %v", c, out)
	}
	// Disabling an account that is not a friend works as before.
	other, _ := a.srv.index.Create("plain@example.com", store.RoleUser)
	if c := a.do("POST", "/api/admin/users/"+other.ID+"/disable", map[string]string{}, nil); c != 200 {
		t.Fatalf("disable a plain account: %d", c)
	}
}

func TestFriendsFailures(t *testing.T) {
	w := newFriendsWorld(t)
	a := w.owner(t)
	var out map[string]any
	vault := "termiyou/users/" + adminName + "/vault.json"
	saveFails := func(on bool) {
		w.guard.setFail(func(m, k string) int { return status500(on && m == "PUT" && k == vault) })
	}
	saveFails(true)
	if c := a.do("POST", "/api/sync/friends/iam", iamCreds(), &out); c != 500 {
		t.Fatalf("save IAM with a failing vault: %d", c)
	}
	if c := a.do("DELETE", "/api/sync/friends/iam", nil, &out); c != 500 {
		t.Fatalf("clear IAM with a failing vault: %d", c)
	}
	if c := a.do("POST", "/api/sync/friends", map[string]string{"email": "z@example.com"}, &out); c != 500 {
		t.Fatalf("invite with a failing vault: %d", c)
	}
	if w.iam.count() != 0 {
		t.Fatal("a failed invite must not leave an IAM user")
	}
	if _, ok := a.srv.index.ByEmail("z@example.com"); ok {
		t.Fatal("a failed invite must not leave an account")
	}
	saveFails(false)
	inv := w.invite(t, a, "z@example.com")
	saveFails(true)
	if c := a.do("DELETE", "/api/sync/friends/z@example.com", nil, &out); c != 500 {
		t.Fatalf("remove with a failing vault: %d", c)
	}
	saveFails(false)

	inv = w.invite(t, a, "z2@example.com")
	f2 := "termiyou/users/z2@example.com/"
	// The folder cannot be checked.
	w.guard.setFail(func(m, k string) int { return status500(m == "GET" && k == f2+"account.json") })
	if c, res := joinWith(t, w.device(t, ""), browser(t), inv.Code, inv.Password); c != 502 {
		t.Fatalf("index read failure: %d %v", c, res)
	}
	// The device's account cannot be copied, or another device was faster.
	d := w.device(t, "")
	d.c = d.signup("z2@example.com", bobKey)
	w.guard.setFail(func(m, k string) int {
		return status500(m == "PUT" && strings.HasPrefix(k, f2) && !strings.Contains(k, ".probe-"))
	})
	if c := d.do("POST", "/api/sync/join", map[string]string{"code": inv.Code, "key": inv.Password, "mode": "remote"}, &out); c != 502 || out["code"] != "copy" {
		t.Fatalf("copy failure: %d %v", c, out)
	}
	w.guard.setFail(func(m, k string) int {
		if m == "PUT" && strings.HasPrefix(k, f2+"account") {
			return http.StatusPreconditionFailed
		}
		return 0
	})
	if c := d.do("POST", "/api/sync/join", map[string]string{"code": inv.Code, "key": inv.Password, "mode": "remote"}, &out); c != 409 || out["code"] != "remote-has-data" {
		t.Fatalf("race: %d %v", c, out)
	}
	w.guard.setFail(nil)
	// The settings cannot be saved on the friend's device.
	g := w.device(t, "")
	if err := os.Mkdir(filepath.Join(g.root, "sync.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if c, res := joinWith(t, g, browser(t), inv.Code, inv.Password); c != 500 {
		t.Fatalf("sync file failure: %d %v", c, res)
	}
	// What the interrupted copy left in the folder blocks another device with
	// an account; it must use Connect a device.
	e := w.device(t, "")
	e.c = e.signup("z2@example.com", bobKey)
	if c := e.do("POST", "/api/sync/join", map[string]string{"code": inv.Code, "key": inv.Password, "mode": "remote"}, &out); c != 409 || out["code"] != "remote-has-data" {
		t.Fatalf("second device with data: %d %v", c, out)
	}
	// A revoked key gives a clear error.
	w.iam.mu.Lock()
	for _, u := range w.iam.users {
		u.keys = nil
	}
	w.iam.mu.Unlock()
	if c, res := joinWith(t, w.device(t, ""), browser(t), inv.Code, inv.Password); c != 502 || !strings.Contains(fmt.Sprint(res["error"]), "does not work yet") {
		t.Fatalf("inactive key: %d %v", c, res)
	}
	// Adding accounts to a bucket fails.
	b := w.device(t, "")
	b.c = b.signup("bob@example.com", bobKey)
	w.guard.setFail(func(m, k string) int {
		return status500(m == "PUT" && strings.HasPrefix(k, "termiyou/users/bob@example.com/"))
	})
	if c := b.do("POST", "/api/sync/enable", w.settings(), &out); c != 502 || out["code"] != "copy" {
		t.Fatalf("add accounts failure: %d %v", c, out)
	}
	w.guard.setFail(nil)

	// At most maxFriends friends.
	_ = a.account(adminName).store.Update(func(v *store.Vault) error {
		for len(v.Friends) < maxFriends {
			v.Friends = append(v.Friends, store.Friend{Email: fmt.Sprintf("u%d@example.com", len(v.Friends))})
		}
		return nil
	})
	if c := a.do("POST", "/api/sync/friends", map[string]string{"email": "late@example.com"}, &out); c != 409 || !strings.Contains(fmt.Sprint(out["error"]), "too many") {
		t.Fatalf("limit: %d %v", c, out)
	}
}

func TestInvitePasswordAndMask(t *testing.T) {
	p := newInvitePassword()
	if len(p) != 29 || strings.Count(p, "-") != 5 {
		t.Fatalf("password: %q", p)
	}
	if p == newInvitePassword() {
		t.Fatal("passwords must differ")
	}
	if maskKey("AB") != "****" || maskKey("AKIA1234") != "****1234" {
		t.Fatal("maskKey")
	}
}

func TestMaxUsersFollowsTheStorage(t *testing.T) {
	w := newFriendsWorld(t)
	a := w.device(t, "")
	set := func(n int) {
		a.srv.cfgMu.Lock()
		a.srv.cfg.MaxUsers = n
		a.srv.cfgMu.Unlock()
	}
	set(1)
	if got := a.srv.maxUsers(); got != 1 {
		t.Fatalf("local app: %d", got)
	}
	a.c = a.signup(adminName, unlockKey)
	a.do("POST", "/api/sync/enable", w.settings(), nil)
	// On a whole bucket the app works like a server: the server default
	// applies, and a larger or unlimited setting is kept.
	for in, want := range map[int]int{1: sharedMaxUsers, 0: 0, 500: 500} {
		set(in)
		if got := a.srv.maxUsers(); got != want {
			t.Fatalf("shared bucket with MaxUsers %d: %d, want %d", in, got, want)
		}
	}
	// A server without app sync keeps its own setting.
	plain := newTestServer(t, func(c *Config) { c.MaxUsers = 7 })
	if got := plain.srv.maxUsers(); got != 7 {
		t.Fatalf("server: %d", got)
	}
}
