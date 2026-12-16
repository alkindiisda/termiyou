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

func TestFriendsShareBucketWithOwnFolders(t *testing.T) {
	w := newFriendsWorld(t)
	ctx := context.Background()

	// The administrator syncs with the bucket.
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

	// No IAM key yet.
	var fr map[string]any
	if c := a.do("GET", "/api/sync/friends", nil, &fr); c != 200 || fr["iam"].(map[string]any)["configured"] != false {
		t.Fatalf("friends: %d %v", c, fr)
	}
	if c := a.do("POST", "/api/sync/friends", map[string]string{"email": "friend@example.com"}, &out); c != 409 || out["code"] != "noiam" {
		t.Fatalf("invite without IAM: %d %v", c, out)
	}
	if c := a.do("POST", "/api/sync/friends/iam", map[string]string{"accessKey": "AKIAWRONG", "secretKey": "x"}, &out); c != 502 {
		t.Fatalf("wrong IAM key: %d %v", c, out)
	}
	if c := a.do("POST", "/api/sync/friends/iam", map[string]string{"accessKey": "", "secretKey": ""}, &out); c != 400 {
		t.Fatalf("empty IAM key: %d", c)
	}
	if c := a.do("POST", "/api/sync/friends/iam", iamCreds(), &fr); c != 200 {
		t.Fatalf("set IAM: %d %v", c, fr)
	}
	b, _ := json.Marshal(fr)
	if strings.Contains(string(b), friendsIAMSecret) || strings.Contains(string(b), friendsIAMKey) {
		t.Fatalf("the IAM key leaks: %s", b)
	}
	if fr["iam"].(map[string]any)["accessKey"] != "****ENDS" {
		t.Fatalf("masked key: %v", fr["iam"])
	}
	// The IAM credentials are not in any file on disk, only in the encrypted vault.
	filepath.Walk(a.root, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			if data, _ := os.ReadFile(p); strings.Contains(string(data), friendsIAMSecret) {
				t.Errorf("IAM secret in plain text in %s", p)
			}
		}
		return nil
	})
	for _, k := range w.keysWith("") {
		w.s3.mu.Lock()
		leak := strings.Contains(string(w.s3.objs[k]), friendsIAMSecret)
		w.s3.mu.Unlock()
		if leak {
			t.Fatalf("IAM secret in plain text in the bucket: %s", k)
		}
	}

	// Invite.
	if c := a.do("POST", "/api/sync/friends", map[string]string{"email": "nope"}, &out); c != 400 {
		t.Fatalf("bad email: %d", c)
	}
	var inv struct {
		Code, Password string
		Friend         friendView
	}
	if c := a.do("POST", "/api/sync/friends", map[string]string{"email": "Friend@Example.com"}, &inv); c != 201 {
		t.Fatalf("invite: %d %+v", c, inv)
	}
	if inv.Friend.Email != "friend@example.com" || !strings.HasPrefix(inv.Friend.Folder, "termiyou/people/") || len(inv.Password) < 20 {
		t.Fatalf("invite: %+v", inv)
	}
	if c := a.do("POST", "/api/sync/friends", map[string]string{"email": "friend@example.com"}, &out); c != 409 || out["code"] != "exists" {
		t.Fatalf("second invite: %d %v", c, out)
	}

	// The friend's new install opens the invite.
	f := w.device(t, "")
	anon := browser(t)
	if c, res := bcall(t, anon, "POST", f.ts.URL+"/api/sync/join-preview", map[string]string{"code": inv.Code, "key": "wrong"}); c != 401 {
		t.Fatalf("wrong password: %d %v", c, res)
	}
	c, res := bcall(t, anon, "POST", f.ts.URL+"/api/sync/join-preview", map[string]string{"code": inv.Code, "key": inv.Password})
	if c != 200 || res["invite"] != true || res["email"] != "friend@example.com" || res["folder"] != inv.Friend.Folder {
		t.Fatalf("preview: %d %v", c, res)
	}
	c, res = bcall(t, anon, "POST", f.ts.URL+"/api/sync/join", map[string]string{"code": inv.Code, "key": inv.Password, "mode": "remote"})
	if c != 200 || res["invite"] != true || res["fresh"] != true {
		t.Fatalf("join: %d %v", c, res)
	}
	// The friend signs up in their folder with their own key, as on a server.
	f.c = f.signup("friend@example.com", bobKey)
	if c := f.do("POST", "/api/hosts", map[string]any{"label": "friend-secret-host", "address": "10.9.9.9", "port": 22, "username": "u"}, nil); c != 201 {
		t.Fatalf("friend host: %d", c)
	}
	vaultKey := inv.Friend.Folder + "users/friend@example.com/vault.json"
	eventually(t, "friend vault in the folder", func() bool { return w.s3.has(vaultKey) })
	if d := w.guard.deniedCount(); d != 0 {
		t.Fatalf("the friend's app touched something outside its folder: %v", w.guard.denied)
	}

	// The friend's key cannot read anything outside the folder.
	fs, ok, err := store.NewSyncFile(filepath.Join(f.root, "sync.json")).Load()
	if err != nil || !ok || fs.Prefix != inv.Friend.Folder || !strings.HasPrefix(fs.AccessKey, "AKIAFRIEND") {
		t.Fatalf("friend sync file: %+v %v %v", fs, ok, err)
	}
	other := &store.S3Backend{Bucket: "bkt", Region: "us-east-1", Endpoint: w.url, PathStyle: true,
		AccessKey: fs.AccessKey, SecretKey: fs.SecretKey, Key: "termiyou/users/" + adminName + "/vault.json"}
	if _, err := other.Load(ctx); err == nil {
		t.Fatal("the friend's key must not open the admin's vault")
	}
	if _, err := other.List(ctx, "termiyou/"); err == nil {
		t.Fatal("the friend's key must not list the bucket")
	}

	// Full bucket access does not reveal the friend's data: it is ciphertext
	// that neither the admin's key nor the friend's own key (only their master) opens.
	w.s3.mu.Lock()
	raw := append([]byte(nil), w.s3.objs[vaultKey]...)
	adminRaw := append([]byte(nil), w.s3.objs["termiyou/users/"+adminName+"/vault.json"]...)
	w.s3.mu.Unlock()
	if strings.Contains(string(raw), "friend-secret-host") || strings.Contains(string(adminRaw), "admin-secret-host") {
		t.Fatal("a vault is readable in the bucket")
	}
	tmp := filepath.Join(t.TempDir(), "v.json")
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{unlockKey, bobKey} {
		if _, err := store.Open(ctx, &store.FileBackend{Path: tmp}, k); err == nil {
			t.Fatalf("key %q opened the friend's vault file directly", k)
		}
	}

	// The invite works once: another device gets a clear answer.
	g := w.device(t, "")
	if c, res := bcall(t, browser(t), "POST", g.ts.URL+"/api/sync/join", map[string]string{"code": inv.Code, "key": inv.Password, "mode": "remote"}); c != 409 || res["code"] != "remote-has-data" {
		t.Fatalf("second use: %d %v", c, res)
	}

	// The administrator sees the friend and removes them with their data.
	if c := a.do("GET", "/api/sync/friends", nil, &fr); c != 200 || len(fr["friends"].([]any)) != 1 {
		t.Fatalf("list: %d %v", c, fr)
	}
	if c := a.do("DELETE", "/api/sync/friends/"+inv.Friend.ID+"?data=1", nil, &fr); c != 200 || len(fr["friends"].([]any)) != 0 {
		t.Fatalf("remove: %d %v", c, fr)
	}
	if w.iam.count() != 0 {
		t.Fatal("the friend's IAM user must be deleted")
	}
	if left := w.keysWith(inv.Friend.Folder); len(left) != 0 {
		t.Fatalf("friend data left: %v", left)
	}
	if !w.s3.has("termiyou/users/" + adminName + "/vault.json") {
		t.Fatal("the admin's data must stay")
	}
	if _, err := other.List(ctx, inv.Friend.Folder); err == nil {
		t.Fatal("a revoked key must stop working")
	}
	if c := a.do("DELETE", "/api/sync/friends/"+inv.Friend.ID, nil, nil); c != 404 {
		t.Fatalf("remove twice: %d", c)
	}
	if c := a.do("DELETE", "/api/sync/friends/iam", nil, &fr); c != 200 || fr["iam"].(map[string]any)["configured"] != false {
		t.Fatalf("clear IAM: %d %v", c, fr)
	}
}

func TestFriendsInviteOnDeviceWithAccount(t *testing.T) {
	w := newFriendsWorld(t)
	a := w.device(t, w.iamURL)
	a.c = a.signup(adminName, unlockKey)
	a.do("POST", "/api/sync/enable", w.settings(), nil)
	a.c, _, _ = a.login(adminName, unlockKey)
	a.do("POST", "/api/sync/friends/iam", iamCreds(), nil)
	var inv struct{ Code, Password string }
	if c := a.do("POST", "/api/sync/friends", map[string]string{"email": "carol@example.com"}, &inv); c != 201 {
		t.Fatalf("invite: %d", c)
	}
	// Carol already used the app on her own: her account moves into the folder.
	d := w.device(t, "")
	d.c = d.signup("carol@example.com", bobKey)
	var res map[string]any
	if c := d.do("POST", "/api/sync/join", map[string]string{"code": inv.Code, "key": inv.Password, "mode": "remote"}, &res); c != 200 || res["fresh"] != false {
		t.Fatalf("join with an account: %d %v", c, res)
	}
	d.c, _, _ = d.login("carol@example.com", bobKey)
	var hosts []any
	if c := d.do("GET", "/api/hosts", nil, &hosts); c != 200 {
		t.Fatalf("carol logs in on her folder: %d", c)
	}
	if w.guard.deniedCount() != 0 {
		t.Fatalf("outside the folder: %v", w.guard.denied)
	}
}

func TestFriendsGuards(t *testing.T) {
	w := newFriendsWorld(t)

	// Sync off.
	a := w.device(t, w.iamURL)
	a.c = a.signup(adminName, unlockKey)
	var out map[string]any
	if c := a.do("GET", "/api/sync/friends", nil, &out); c != 409 || out["code"] != "disabled" {
		t.Fatalf("sync off: %d %v", c, out)
	}

	// A server without app sync.
	plain := newTestServer(t, nil)
	pc := plain.signup(adminName, unlockKey)
	if c := plain.doAs(pc, "GET", "/api/sync/friends", nil, nil); c != 404 {
		t.Fatalf("no app sync: %d", c)
	}

	// Another S3 endpoint and no IAM endpoint: friends need Amazon S3.
	n := w.device(t, "")
	n.c = n.signup(adminName, unlockKey)
	ns := w.settings()
	ns["prefix"] = "other/"
	n.do("POST", "/api/sync/enable", ns, nil)
	n.c, _, _ = n.login(adminName, unlockKey)
	if c := n.do("GET", "/api/sync/friends", nil, &out); c != 409 || out["code"] != "notaws" {
		t.Fatalf("not AWS: %d %v", c, out)
	}

	// IAM failures.
	a.do("POST", "/api/sync/enable", w.settings(), nil)
	a.c, _, _ = a.login(adminName, unlockKey)
	if c := a.do("DELETE", "/api/sync/friends/0123456789abcdef", nil, nil); c != 404 {
		t.Fatalf("remove unknown: %d", c)
	}
	if c := a.do("POST", "/api/sync/friends/iam", map[string]string{"accessKey": "a", "secretKey": "b", "boundary": "nope"}, nil); c != 400 {
		t.Fatalf("bad boundary: %d", c)
	}
	a.do("POST", "/api/sync/friends/iam", map[string]string{"accessKey": friendsIAMKey, "secretKey": friendsIAMSecret, "boundary": "arn:aws:iam::123456789012:policy/termiyou-friends"}, nil)
	w.iam.mu.Lock()
	w.iam.fail["CreateUser"] = true
	w.iam.mu.Unlock()
	if c := a.do("POST", "/api/sync/friends", map[string]string{"email": "x@example.com"}, &out); c != 502 {
		t.Fatalf("IAM failure on invite: %d %v", c, out)
	}
	w.iam.mu.Lock()
	w.iam.fail["CreateUser"] = false
	w.iam.mu.Unlock()
	var inv struct{ Friend friendView }
	if c := a.do("POST", "/api/sync/friends", map[string]string{"email": "x@example.com"}, &inv); c != 201 {
		t.Fatalf("invite: %d", c)
	}
	w.iam.mu.Lock()
	for _, u := range w.iam.users {
		if u.boundary != "arn:aws:iam::123456789012:policy/termiyou-friends" {
			t.Errorf("boundary not set on the friend user: %q", u.boundary)
		}
	}
	w.iam.fail["DeleteUser"] = true
	w.iam.mu.Unlock()
	if c := a.do("DELETE", "/api/sync/friends/"+inv.Friend.ID, nil, &out); c != 502 {
		t.Fatalf("IAM failure on remove: %d %v", c, out)
	}
	w.iam.mu.Lock()
	w.iam.fail["DeleteUser"] = false
	w.iam.mu.Unlock()
	// Without the IAM key the friend cannot be revoked.
	a.do("DELETE", "/api/sync/friends/iam", nil, nil)
	if c := a.do("DELETE", "/api/sync/friends/"+inv.Friend.ID, nil, &out); c != 409 || out["code"] != "noiam" {
		t.Fatalf("remove without IAM: %d %v", c, out)
	}
	// Bad JSON.
	if c, _, _ := rawReq(t, a.c, "POST", a.ts.URL+"/api/sync/friends/iam", strings.NewReader("{"), "application/json"); c != 400 {
		t.Fatalf("bad JSON: %d", c)
	}
	if c, _, _ := rawReq(t, a.c, "POST", a.ts.URL+"/api/sync/friends", strings.NewReader("{"), "application/json"); c != 400 {
		t.Fatalf("bad JSON: %d", c)
	}

	// A revoked or not yet active invite key gives a clear error.
	a.do("POST", "/api/sync/friends/iam", iamCreds(), nil)
	var inv2 struct{ Code, Password string }
	a.do("POST", "/api/sync/friends", map[string]string{"email": "y@example.com"}, &inv2)
	w.iam.mu.Lock()
	for _, u := range w.iam.users {
		u.keys = nil
	}
	w.iam.mu.Unlock()
	g := w.device(t, "")
	if c, res := bcall(t, browser(t), "POST", g.ts.URL+"/api/sync/join", map[string]string{"code": inv2.Code, "key": inv2.Password, "mode": "remote"}); c != 502 || !strings.Contains(fmt.Sprint(res["error"]), "does not work yet") {
		t.Fatalf("inactive key: %d %v", c, res)
	}
}

func TestInvitePasswordAndMask(t *testing.T) {
	p := newInvitePassword()
	if len(p) != 29 || strings.Count(p, "-") != 5 {
		t.Fatalf("password: %q", p)
	}
	q := newInvitePassword()
	if p == q {
		t.Fatal("passwords must differ")
	}
	if maskKey("AB") != "****" || maskKey("AKIA1234") != "****1234" {
		t.Fatal("maskKey")
	}
}

func (g *guardS3) setFail(f func(method, target string) int) {
	g.mu.Lock()
	g.fail = f
	g.mu.Unlock()
}

func TestFriendsStorageFailures(t *testing.T) {
	w := newFriendsWorld(t)
	a := w.device(t, w.iamURL)
	a.c = a.signup(adminName, unlockKey)
	var out map[string]any
	if c := a.do("DELETE", "/api/sync/friends/iam", nil, &out); c != 409 {
		t.Fatalf("clear IAM with sync off: %d", c)
	}
	a.do("POST", "/api/sync/enable", w.settings(), nil)
	a.c, _, _ = a.login(adminName, unlockKey)
	a.do("POST", "/api/sync/friends/iam", iamCreds(), nil)
	invite := func(email string) (code, pass, folder, id string) {
		var inv struct {
			Code, Password string
			Friend         friendView
		}
		if c := a.do("POST", "/api/sync/friends", map[string]string{"email": email}, &inv); c != 201 {
			t.Fatalf("invite %s: %d", email, c)
		}
		return inv.Code, inv.Password, inv.Friend.Folder, inv.Friend.ID
	}
	join := func(code, pass string) (int, map[string]any) {
		g := w.device(t, "")
		return bcall(t, browser(t), "POST", g.ts.URL+"/api/sync/join", map[string]string{"code": code, "key": pass, "mode": "remote"})
	}

	// The folder cannot be checked for existing data.
	code, pass, folder, _ := invite("f1@example.com")
	w.guard.setFail(func(m, k string) int { return status500(m == "GET" && k == folder+"users.json") })
	if c, res := join(code, pass); c != 502 {
		t.Fatalf("index read failure: %d %v", c, res)
	}
	// The accounts of a used device cannot be copied into the folder.
	w.guard.setFail(func(m, k string) int { return status500(m == "PUT" && strings.HasPrefix(k, folder+"users")) })
	d := w.device(t, "")
	d.c = d.signup("f1@example.com", bobKey)
	if c := d.do("POST", "/api/sync/join", map[string]string{"code": code, "key": pass, "mode": "remote"}, &out); c != 502 || out["code"] != "copy" {
		t.Fatalf("copy failure: %d %v", c, out)
	}
	w.guard.setFail(nil)

	// Removing with data: the key is revoked even when the folder cannot be listed.
	_, _, folder2, id2 := invite("f2@example.com")
	w.guard.setFail(func(m, k string) int { return status500(k == "?"+folder2) })
	if c := a.do("DELETE", "/api/sync/friends/"+id2+"?data=1", nil, &out); c != 502 || !strings.Contains(fmt.Sprint(out["error"]), "key is revoked") {
		t.Fatalf("data delete failure: %d %v", c, out)
	}
	w.guard.setFail(nil)
}

func status500(fail bool) int {
	if fail {
		return http.StatusInternalServerError
	}
	return 0
}

func TestFriendsMoreFailures(t *testing.T) {
	w := newFriendsWorld(t)
	a := w.device(t, w.iamURL)
	a.c = a.signup(adminName, unlockKey)
	var out map[string]any

	// Every friends route needs sync on.
	for _, rq := range []struct{ m, p string }{
		{"POST", "/api/sync/friends/iam"}, {"POST", "/api/sync/friends"}, {"DELETE", "/api/sync/friends/abcdefghijklmnop"},
	} {
		if c := a.do(rq.m, rq.p, map[string]string{}, &out); c != 409 || out["code"] != "disabled" {
			t.Fatalf("%s %s with sync off: %d %v", rq.m, rq.p, c, out)
		}
	}
	a.do("POST", "/api/sync/enable", w.settings(), nil)
	a.c, _, _ = a.login(adminName, unlockKey)
	vault := "termiyou/users/" + adminName + "/vault.json"
	saveFails := func(on bool) {
		w.guard.setFail(func(m, k string) int { return status500(on && m == "PUT" && k == vault) })
	}

	// The vault cannot be saved: nothing is kept and no key is left behind.
	saveFails(true)
	if c := a.do("POST", "/api/sync/friends/iam", iamCreds(), &out); c != 500 {
		t.Fatalf("save IAM with a failing vault: %d %v", c, out)
	}
	saveFails(false)
	a.do("POST", "/api/sync/friends/iam", iamCreds(), nil)
	saveFails(true)
	if c := a.do("POST", "/api/sync/friends", map[string]string{"email": "z@example.com"}, &out); c != 500 {
		t.Fatalf("invite with a failing vault: %d %v", c, out)
	}
	if w.iam.count() != 0 {
		t.Fatal("a failed invite must not leave an IAM user")
	}
	if c := a.do("DELETE", "/api/sync/friends/iam", nil, &out); c != 500 {
		t.Fatalf("clear IAM with a failing vault: %d", c)
	}
	saveFails(false)
	var inv struct {
		Code, Password string
		Friend         friendView
	}
	if c := a.do("POST", "/api/sync/friends", map[string]string{"email": "z@example.com"}, &inv); c != 201 {
		t.Fatalf("invite: %d", c)
	}
	saveFails(true)
	if c := a.do("DELETE", "/api/sync/friends/"+inv.Friend.ID, nil, &out); c != 500 {
		t.Fatalf("remove with a failing vault: %d", c)
	}
	saveFails(false)
	// That friend's key is revoked now; the next steps use a new invite.
	if c := a.do("POST", "/api/sync/friends", map[string]string{"email": "z2@example.com"}, &inv); c != 201 {
		t.Fatalf("second invite: %d", c)
	}

	// The folder was filled by another device between the check and the copy.
	w.guard.setFail(func(m, k string) int {
		if m == "PUT" && strings.HasPrefix(k, inv.Friend.Folder+"users") {
			return http.StatusPreconditionFailed
		}
		return 0
	})
	d := w.device(t, "")
	d.c = d.signup("z2@example.com", bobKey)
	if c := d.do("POST", "/api/sync/join", map[string]string{"code": inv.Code, "key": inv.Password, "mode": "remote"}, &out); c != 409 || out["code"] != "remote-has-data" {
		t.Fatalf("race: %d %v", c, out)
	}
	w.guard.setFail(nil)

	// The sync settings cannot be saved on the friend's device.
	g := w.device(t, "")
	if err := os.Mkdir(filepath.Join(g.root, "sync.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if c, res := bcall(t, browser(t), "POST", g.ts.URL+"/api/sync/join", map[string]string{"code": inv.Code, "key": inv.Password, "mode": "remote"}); c != 500 {
		t.Fatalf("sync file failure: %d %v", c, res)
	}

	// At most maxFriends friends.
	acct := a.account(adminName)
	_ = acct.store.Update(func(v *store.Vault) error {
		for len(v.Friends) < maxFriends {
			v.Friends = append(v.Friends, store.Friend{ID: fmt.Sprintf("f%d", len(v.Friends)), Email: fmt.Sprintf("u%d@example.com", len(v.Friends))})
		}
		return nil
	})
	if c := a.do("POST", "/api/sync/friends", map[string]string{"email": "late@example.com"}, &out); c != 409 || !strings.Contains(fmt.Sprint(out["error"]), "too many") {
		t.Fatalf("limit: %d %v", c, out)
	}
	// Removing one friend keeps the others.
	var left map[string]any
	if c := a.do("DELETE", "/api/sync/friends/"+inv.Friend.ID, nil, &left); c != 200 || len(left["friends"].([]any)) != maxFriends-1 {
		t.Fatalf("remove one of many: %d", c)
	}
	for _, x := range left["friends"].([]any) {
		if x.(map[string]any)["id"] == inv.Friend.ID {
			t.Fatal("the removed friend is still listed")
		}
	}
}
