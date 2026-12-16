package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeIAM is a small in-memory AWS IAM query API.
type fakeIAM struct {
	mu     sync.Mutex
	users  map[string]*fakeIAMUser
	fail   map[string]bool // action -> answer 500
	denied bool            // every call is AccessDenied
	calls  []string
	nextID int
}

type fakeIAMUser struct {
	path, boundary string
	policies       map[string]string
	keys           []string
}

func newFakeIAM(t *testing.T) (*fakeIAM, *IAMClient) {
	t.Helper()
	f := &fakeIAM{users: map[string]*fakeIAMUser{}, fail: map[string]bool{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, &IAMClient{AccessKey: "AKIAADMIN", SecretKey: "adminsecret", Endpoint: srv.URL, Client: srv.Client()}
}

func (f *fakeIAM) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=AKIAADMIN/") || !strings.Contains(auth, "/us-east-1/iam/aws4_request") {
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `<ErrorResponse><Error><Code>SignatureDoesNotMatch</Code><Message>bad signature</Message></Error></ErrorResponse>`)
		return
	}
	_ = r.ParseForm()
	act := r.PostForm.Get("Action")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, act)
	iamErr := func(status int, code, msg string) {
		w.WriteHeader(status)
		fmt.Fprintf(w, `<ErrorResponse><Error><Code>%s</Code><Message>%s</Message></Error></ErrorResponse>`, html.EscapeString(code), html.EscapeString(msg))
	}
	if f.denied {
		iamErr(403, "AccessDenied", "not allowed")
		return
	}
	if f.fail[act] {
		w.WriteHeader(500)
		fmt.Fprint(w, "boom")
		return
	}
	name := r.PostForm.Get("UserName")
	u := f.users[name]
	needUser := func() bool {
		if u == nil {
			iamErr(404, "NoSuchEntity", "The user with name "+name+" cannot be found.")
			return false
		}
		return true
	}
	switch act {
	case "ListUsers":
		var b strings.Builder
		for n, x := range f.users {
			if strings.HasPrefix(x.path, r.PostForm.Get("PathPrefix")) {
				b.WriteString("<member><UserName>" + html.EscapeString(n) + "</UserName></member>")
			}
		}
		fmt.Fprintf(w, `<ListUsersResponse><ListUsersResult><Users>%s</Users><IsTruncated>false</IsTruncated></ListUsersResult></ListUsersResponse>`, b.String())
	case "CreateUser":
		if u != nil {
			iamErr(409, "EntityAlreadyExists", "exists")
			return
		}
		f.users[name] = &fakeIAMUser{path: r.PostForm.Get("Path"), boundary: r.PostForm.Get("PermissionsBoundary"), policies: map[string]string{}}
		fmt.Fprint(w, `<CreateUserResponse><CreateUserResult/></CreateUserResponse>`)
	case "PutUserPolicy":
		if needUser() {
			u.policies[r.PostForm.Get("PolicyName")] = r.PostForm.Get("PolicyDocument")
			fmt.Fprint(w, `<PutUserPolicyResponse/>`)
		}
	case "CreateAccessKey":
		if needUser() {
			f.nextID++
			id := fmt.Sprintf("AKIAFRIEND%04d", f.nextID)
			u.keys = append(u.keys, id)
			fmt.Fprintf(w, `<CreateAccessKeyResponse><CreateAccessKeyResult><AccessKey><AccessKeyId>%s</AccessKeyId><SecretAccessKey>secret-%s</SecretAccessKey></AccessKey></CreateAccessKeyResult></CreateAccessKeyResponse>`, html.EscapeString(id), html.EscapeString(id))
		}
	case "ListAccessKeys":
		if needUser() {
			var b strings.Builder
			for _, k := range u.keys {
				b.WriteString("<member><AccessKeyId>" + html.EscapeString(k) + "</AccessKeyId></member>")
			}
			fmt.Fprintf(w, `<ListAccessKeysResponse><ListAccessKeysResult><AccessKeyMetadata>%s</AccessKeyMetadata></ListAccessKeysResult></ListAccessKeysResponse>`, b.String())
		}
	case "DeleteAccessKey":
		if needUser() {
			id := r.PostForm.Get("AccessKeyId")
			kept := u.keys[:0]
			for _, k := range u.keys {
				if k != id {
					kept = append(kept, k)
				}
			}
			u.keys = kept
			fmt.Fprint(w, `<DeleteAccessKeyResponse/>`)
		}
	case "DeleteUserPolicy":
		if needUser() {
			delete(u.policies, r.PostForm.Get("PolicyName"))
			fmt.Fprint(w, `<DeleteUserPolicyResponse/>`)
		}
	case "DeleteUser":
		if needUser() {
			if len(u.keys) > 0 || len(u.policies) > 0 {
				iamErr(409, "DeleteConflict", "user still has keys or policies")
				return
			}
			delete(f.users, name)
			fmt.Fprint(w, `<DeleteUserResponse/>`)
		}
	default:
		iamErr(400, "InvalidAction", act)
	}
}

func (f *fakeIAM) userCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.users)
}

func TestFriendLifecycle(t *testing.T) {
	ctx := context.Background()
	iam, c := newFakeIAM(t)
	fake, p := newCondProvider(t)
	admin := S3Settings{Bucket: "bkt", Region: "us-east-1", Endpoint: p.Base.Endpoint, PathStyle: true,
		Prefix: "termiyou/", AccessKey: "ak", SecretKey: "sk"}

	f, st, err := ProvisionFriend(ctx, c, admin, "uid-1", " Friend@Example.com ", "arn:aws:iam::123456789012:policy/b")
	if err != nil {
		t.Fatal(err)
	}
	// The folder is where a server keeps the account.
	if f.Email != "friend@example.com" || f.ID != "uid-1" || f.Folder != "termiyou/users/friend@example.com/" ||
		f.IAMUser != friendIAMUser("friend@example.com") || len(f.IAMUser) > 64 {
		t.Fatalf("friend: %+v", f)
	}
	if st.Prefix != "termiyou/" || st.Account != "friend@example.com" || st.AccountID != "uid-1" ||
		st.AccessKey != f.AccessKeyID || st.SecretKey != "secret-"+f.AccessKeyID || st.Endpoint != admin.Endpoint {
		t.Fatalf("friend settings: %+v", st)
	}
	u := iam.users[f.IAMUser]
	if u == nil || u.path != FriendIAMPath || u.boundary != "arn:aws:iam::123456789012:policy/b" {
		t.Fatalf("iam user: %+v", u)
	}
	var doc struct {
		Statement []struct {
			Resource  string
			Condition map[string]map[string][]string
		}
	}
	if err := json.Unmarshal([]byte(u.policies[friendPolicyName]), &doc); err != nil || len(doc.Statement) != 2 {
		t.Fatalf("policy: %v %s", err, u.policies[friendPolicyName])
	}
	if doc.Statement[0].Resource != "arn:aws:s3:::bkt/termiyou/users/friend@example.com/*" ||
		doc.Statement[1].Condition["StringLike"]["s3:prefix"][0] != "termiyou/users/friend@example.com/*" {
		t.Fatalf("policy is not limited to the folder: %s", u.policies[friendPolicyName])
	}

	// A provider limited to the account keeps its account list in the folder,
	// probes there and has no legacy vault.
	fp := st.Provider()
	fp.Base.Client = p.Base.Client
	if fp.Account != "friend@example.com" || fp.Index().Describe() != "s3://bkt/termiyou/users/friend@example.com/account.json" {
		t.Fatalf("index of a folder provider: %s", fp.Index().Describe())
	}
	if err := fp.Probe(ctx); err != nil {
		t.Fatal(err)
	}
	if state, err := Inspect(ctx, fp.Legacy()); err != nil || state != "new" {
		t.Fatalf("legacy of a folder provider: %q %v", state, err)
	}
	if err := fp.RetireLegacy(ctx); err != nil {
		t.Fatalf("RetireLegacy without a legacy key: %v", err)
	}
	ix, err := OpenIndex(ctx, fp.Index())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ix.CreateWithID("uid-1", "friend@example.com", RoleAdmin); err != nil {
		t.Fatal(err)
	}
	for _, k := range fake.keys() {
		if !strings.HasPrefix(k, "termiyou/users/friend@example.com/") {
			t.Fatalf("a folder provider wrote outside its folder: %s", k)
		}
	}

	// Revoke twice: the second run finds nothing and still succeeds.
	if err := RevokeFriend(ctx, c, f); err != nil {
		t.Fatal(err)
	}
	if iam.userCount() != 0 {
		t.Fatalf("users left: %d", iam.userCount())
	}
	if err := RevokeFriend(ctx, c, f); err != nil {
		t.Fatalf("second revoke: %v", err)
	}
}

func TestProvisionFriendRollsBack(t *testing.T) {
	ctx := context.Background()
	admin := S3Settings{Bucket: "bkt", Region: "us-east-1", Prefix: "termiyou/", AccessKey: "ak", SecretKey: "sk"}
	for _, step := range []string{"PutUserPolicy", "CreateAccessKey"} {
		iam, c := newFakeIAM(t)
		iam.fail[step] = true
		if _, _, err := ProvisionFriend(ctx, c, admin, "id", "a@example.com", ""); err == nil {
			t.Fatalf("%s failure must fail the invite", step)
		}
		if iam.userCount() != 0 {
			t.Fatalf("%s failure left a user behind", step)
		}
	}
	iam, c := newFakeIAM(t)
	iam.fail["CreateUser"] = true
	if _, _, err := ProvisionFriend(ctx, c, admin, "id", "a@example.com", ""); err == nil {
		t.Fatal("CreateUser failure")
	}
	if _, _, err := ProvisionFriend(ctx, c, admin, "id", "not an email", ""); err == nil {
		t.Fatal("a bad email must be refused")
	}
	bad := admin
	bad.Bucket = "x"
	iam.fail["CreateUser"] = false
	if _, _, err := ProvisionFriend(ctx, c, bad, "id", "a@example.com", ""); err == nil {
		t.Fatal("invalid friend settings must fail")
	}
	if iam.userCount() != 0 {
		t.Fatal("invalid settings left a user behind")
	}
}

func TestRevokeFriendErrors(t *testing.T) {
	ctx := context.Background()
	f := Friend{IAMUser: "termiyou-friend-x"}
	for _, act := range []string{"ListAccessKeys", "DeleteAccessKey", "DeleteUserPolicy", "DeleteUser"} {
		iam, c := newFakeIAM(t)
		iam.users[f.IAMUser] = &fakeIAMUser{policies: map[string]string{friendPolicyName: "{}"}, keys: []string{"K1"}}
		iam.fail[act] = true
		if err := RevokeFriend(ctx, c, f); err == nil {
			t.Fatalf("%s failure must be reported", act)
		}
	}
}

func TestIAMClientErrors(t *testing.T) {
	ctx := context.Background()
	iam, c := newFakeIAM(t)
	if _, err := c.ListUserNames(ctx, FriendIAMPath); err != nil {
		t.Fatal(err)
	}
	iam.denied = true
	_, err := c.ListUserNames(ctx, FriendIAMPath)
	var ie *IAMError
	if !errors.As(err, &ie) || ie.Code != "AccessDenied" || ie.Status != 403 || !strings.Contains(err.Error(), "not allowed") {
		t.Fatalf("denied: %v", err)
	}
	iam.denied = false
	iam.fail["ListUsers"] = true
	if _, err := c.ListUserNames(ctx, FriendIAMPath); !errors.As(err, &ie) || ie.Status != 500 {
		t.Fatalf("plain 500: %v", err)
	}
	if (&IAMError{Code: "X", Status: 400}).Error() != "iam X (400)" {
		t.Fatal("IAMError without a message")
	}
	wrong := *c
	wrong.AccessKey = "AKIAOTHER"
	if err := wrong.CreateUser(ctx, "u", FriendIAMPath, ""); err == nil || !strings.Contains(err.Error(), "SignatureDoesNotMatch") {
		t.Fatalf("wrong key: %v", err)
	}
	if err := c.CreateUser(ctx, "u", FriendIAMPath, ""); err != nil {
		t.Fatal(err)
	}
	if err := c.CreateUser(ctx, "u", FriendIAMPath, ""); err == nil {
		t.Fatal("duplicate user")
	}
	if _, _, err := c.CreateAccessKey(ctx, "nobody"); !iamNotFound(err) {
		t.Fatalf("missing user: %v", err)
	}
	if _, err := c.ListAccessKeys(ctx, "nobody"); !iamNotFound(err) {
		t.Fatalf("missing user keys: %v", err)
	}
	if err := c.DeleteUser(ctx, "nobody"); !iamNotFound(err) {
		t.Fatalf("delete missing user: %v", err)
	}

	// Unreachable endpoint, garbage answers and an empty key.
	dead := &IAMClient{AccessKey: "a", SecretKey: "b", Endpoint: "http://127.0.0.1:1"}
	if _, err := dead.ListUserNames(ctx, "/"); err == nil {
		t.Fatal("unreachable endpoint")
	}
	garbage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.RawQuery, "empty") {
			fmt.Fprint(w, `<CreateAccessKeyResponse><CreateAccessKeyResult><AccessKey/></CreateAccessKeyResult></CreateAccessKeyResponse>`)
			return
		}
		fmt.Fprint(w, "not xml <")
	}))
	defer garbage.Close()
	g := &IAMClient{AccessKey: "a", SecretKey: "b", Endpoint: garbage.URL}
	if _, err := g.ListUserNames(ctx, "/"); err == nil {
		t.Fatal("garbage answer")
	}
	g.Endpoint = garbage.URL + "/?empty=1"
	if _, _, err := g.CreateAccessKey(ctx, "u"); err == nil {
		t.Fatal("empty key in the answer")
	}
	if _, err := (&IAMClient{Endpoint: "://bad"}).ListUserNames(ctx, "/"); err == nil {
		t.Fatal("bad endpoint URL")
	}
}

func TestIAMListPagination(t *testing.T) {
	page := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		page++
		if r.PostForm.Get("Marker") == "" {
			fmt.Fprint(w, `<ListUsersResponse><ListUsersResult><Users><member><UserName>a</UserName></member></Users><IsTruncated>true</IsTruncated><Marker>m1</Marker></ListUsersResult></ListUsersResponse>`)
			return
		}
		fmt.Fprint(w, `<ListUsersResponse><ListUsersResult><Users><member><UserName>b</UserName></member></Users><IsTruncated>false</IsTruncated></ListUsersResult></ListUsersResponse>`)
	}))
	defer srv.Close()
	c := &IAMClient{AccessKey: "a", SecretKey: "b", Endpoint: srv.URL}
	names, err := c.ListUserNames(context.Background(), "/")
	if err != nil || strings.Join(names, ",") != "a,b" || page != 2 {
		t.Fatalf("pagination: %v %v %d", names, err, page)
	}
}

func TestFriendAdminNormalize(t *testing.T) {
	a := FriendAdmin{AccessKey: " AK ", SecretKey: " SK ", Boundary: " arn:aws:iam::123456789012:policy/termiyou-friends "}
	if err := a.Normalize(); err != nil || a.AccessKey != "AK" || a.Boundary != "arn:aws:iam::123456789012:policy/termiyou-friends" {
		t.Fatalf("normalize: %v %+v", err, a)
	}
	if c := a.Client(); c.AccessKey != "AK" || c.SecretKey != "SK" {
		t.Fatalf("client: %+v", c)
	}
	for _, bad := range []FriendAdmin{
		{SecretKey: "s"},
		{AccessKey: "a"},
		{AccessKey: strings.Repeat("a", 300), SecretKey: "s"},
		{AccessKey: "a", SecretKey: "s", Boundary: "not-an-arn"},
	} {
		if err := bad.Normalize(); err == nil {
			t.Errorf("%+v must be refused", bad)
		}
	}
	if FriendFolder("", "A@x.io") != "users/a@x.io/" || FriendFolder("/x", "a@x.io") != "x/users/a@x.io/" {
		t.Fatal("FriendFolder")
	}

	// Folder account settings.
	st := S3Settings{Bucket: "bkt", AccessKey: "a", SecretKey: "s", Account: " Me@Example.com ", AccountID: " id "}
	if err := st.Normalize(); err != nil || st.Account != "me@example.com" || st.AccountID != "id" {
		t.Fatalf("account settings: %v %+v", err, st)
	}
	if p := st.Provider(); p.Account != "me@example.com" {
		t.Fatalf("provider account: %q", p.Account)
	}
	for _, bad := range []S3Settings{
		{Bucket: "bkt", AccessKey: "a", SecretKey: "s", Account: "nope"},
		{Bucket: "bkt", AccessKey: "a", SecretKey: "s", AccountID: "a/b"},
	} {
		if err := bad.Normalize(); err == nil {
			t.Errorf("%+v must be refused", bad)
		}
	}
}

func TestMergeKeepsFriends(t *testing.T) {
	local := NewVault()
	local.Friends = []Friend{{ID: "1", Email: "a@example.com", Folder: "local"}}
	remote := NewVault()
	remote.Friends = []Friend{{ID: "1", Email: "a@example.com", Folder: "remote"}, {Email: "b@example.com"}}
	remote.FriendAdmin = &FriendAdmin{AccessKey: "remote"}
	m := Merge(local, remote)
	if len(m.Friends) != 2 || m.Friends[0].Folder != "local" || m.FriendAdmin == nil || m.FriendAdmin.AccessKey != "remote" {
		t.Fatalf("merge: %+v %+v", m.Friends, m.FriendAdmin)
	}
	local.FriendAdmin = &FriendAdmin{AccessKey: "local"}
	if m := Merge(local, remote); m.FriendAdmin.AccessKey != "local" {
		t.Fatal("this device's IAM key wins")
	}
}

func TestInviteJoinCode(t *testing.T) {
	st := S3Settings{Bucket: "bkt", Region: "us-east-1", Prefix: "termiyou/", AccessKey: "a", SecretKey: "s", Account: "f@example.com", AccountID: "id1"}
	code, err := EncryptJoin(JoinPayload{Email: "f@example.com", S3: st, Invite: true}, "PASS-WORD")
	if err != nil {
		t.Fatal(err)
	}
	p, err := DecryptJoin(code, "PASS-WORD")
	if err != nil || !p.Invite || p.S3.Account != "f@example.com" || p.S3.AccountID != "id1" || p.Email != "f@example.com" {
		t.Fatalf("invite: %+v %v", p, err)
	}
	if _, err := DecryptJoin(code, "wrong"); !errors.Is(err, ErrBadJoinKey) {
		t.Fatalf("wrong password: %v", err)
	}
	// A folder key belongs to its own account only, and an invite needs one.
	other := st
	other.Account = "g@example.com"
	for _, bad := range []JoinPayload{{Email: "f@example.com", S3: other}, {Email: "f@example.com", S3: S3Settings{Bucket: "bkt", AccessKey: "a", SecretKey: "s"}, Invite: true}} {
		c, err := EncryptJoin(bad, "k")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := DecryptJoin(c, "k"); !errors.Is(err, ErrBadJoinCode) {
			t.Fatalf("%+v: %v", bad, err)
		}
	}
}

func TestAddAccounts(t *testing.T) {
	ctx := context.Background()
	_, p := newCondProvider(t)
	// The bucket already has an administrator.
	bix, err := OpenIndex(ctx, p.Index())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bix.Create("owner@example.com", RoleAdmin); err != nil {
		t.Fatal(err)
	}
	local, err := NewFileProvider(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	lix, _ := OpenIndex(ctx, local.Index())
	me, _ := lix.Create("me@example.com", RoleAdmin)
	if err := local.Vault("me@example.com").Save(ctx, []byte("vault")); err != nil {
		t.Fatal(err)
	}
	if err := local.Keys("me@example.com").Save(ctx, []byte("keys")); err != nil {
		t.Fatal(err)
	}
	if err := AddAccounts(ctx, local, p); err != nil {
		t.Fatal(err)
	}
	ix, _ := OpenIndex(ctx, p.Index())
	u, ok := ix.ByEmail("me@example.com")
	if !ok || u.Role != RoleUser || u.ID != me.ID || ix.Count() != 2 {
		t.Fatalf("added account: %+v %v %d", u, ok, ix.Count())
	}
	if got, _ := p.Vault("me@example.com").Load(ctx); string(got) != "vault" {
		t.Fatalf("vault: %q", got)
	}
	// The same email again is refused, and nothing is changed.
	if err := AddAccounts(ctx, local, p); !errors.Is(err, ErrAccountInBucket) {
		t.Fatalf("second add: %v", err)
	}
	// Index errors.
	broken := &S3Provider{Base: S3Backend{Bucket: "bkt", Region: "us-east-1", Endpoint: "http://127.0.0.1:1", PathStyle: true, AccessKey: "a", SecretKey: "s"}, Prefix: "x/"}
	if err := AddAccounts(ctx, local, broken); err == nil {
		t.Fatal("unreachable target")
	}
	if err := AddAccounts(ctx, broken, p); err == nil {
		t.Fatal("unreachable source")
	}
}

func TestCreateWithID(t *testing.T) {
	ctx := context.Background()
	_, p := newCondProvider(t)
	ix, _ := OpenIndex(ctx, p.Index())
	u, err := ix.CreateWithID("fixed", "a@example.com", RoleUser)
	if err != nil || u.ID != "fixed" {
		t.Fatalf("create: %+v %v", u, err)
	}
	if _, err := ix.CreateWithID("fixed", "b@example.com", RoleUser); !errors.Is(err, ErrUserExists) {
		t.Fatalf("duplicate id: %v", err)
	}
}

// rtFunc is an http.RoundTripper made of a function.
type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// errReader fails every read.
type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("connection reset") }
func (errReader) Close() error             { return nil }

func TestIAMClientDefaultsAndReadErrors(t *testing.T) {
	ctx := context.Background()
	var got *http.Request
	c := &IAMClient{AccessKey: "a", SecretKey: "s", Client: &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
		got = r
		return &http.Response{StatusCode: 200, Body: errReader{}, Header: http.Header{}}, nil
	})}}
	if _, err := c.ListUserNames(ctx, "/"); err == nil || !strings.Contains(err.Error(), "connection reset") {
		t.Fatalf("body read error: %v", err)
	}
	if got == nil || got.URL.String() != "https://iam.amazonaws.com/" || !strings.Contains(got.Header.Get("Authorization"), "/us-east-1/iam/aws4_request") {
		t.Fatalf("default endpoint and signing: %v", got)
	}
}

func TestSignV4EmptyPath(t *testing.T) {
	req, _ := http.NewRequest(http.MethodGet, "https://example.com", nil)
	req.URL.Path = ""
	signV4(req, nil, sigCreds{"AK", "SK", "tok"}, "eu-west-1", "s3")
	a := req.Header.Get("Authorization")
	if !strings.HasPrefix(a, "AWS4-HMAC-SHA256 Credential=AK/") || !strings.Contains(a, "/eu-west-1/s3/aws4_request") ||
		!strings.Contains(a, "x-amz-security-token") || req.Header.Get("x-amz-security-token") != "tok" {
		t.Fatalf("signature: %s", a)
	}
	// The empty path is signed as "/", like any other root request.
	root, _ := http.NewRequest(http.MethodGet, "https://example.com/", nil)
	root.Header.Set("x-amz-date", req.Header.Get("x-amz-date"))
	signV4(root, nil, sigCreds{"AK", "SK", "tok"}, "eu-west-1", "s3")
	if root.Header.Get("x-amz-date") == req.Header.Get("x-amz-date") && root.Header.Get("Authorization") != a {
		t.Fatal("an empty path must be signed as /")
	}
}

func TestNoLegacyBackend(t *testing.T) {
	ctx := context.Background()
	b := (&S3Provider{Prefix: "x/"}).Legacy()
	if _, err := b.Load(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("load: %v", err)
	}
	if err := b.Save(ctx, []byte("x")); err == nil {
		t.Fatal("save must be refused")
	}
	if err := b.(interface{ Delete(context.Context) error }).Delete(ctx); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if b.Describe() != "none" {
		t.Fatalf("describe: %s", b.Describe())
	}
}

// plainProv serves backends without versions for vaults and keys.
type plainProv struct {
	Provider
	vault, keys Backend
}

func (p plainProv) Vault(string) Backend { return p.vault }
func (p plainProv) Keys(string) Backend  { return p.keys }

func TestAddAccountsErrors(t *testing.T) {
	ctx := context.Background()
	newLocal := func(t *testing.T, email, id string) *FileProvider {
		t.Helper()
		l, err := NewFileProvider(t.TempDir(), "")
		if err != nil {
			t.Fatal(err)
		}
		ix, _ := OpenIndex(ctx, l.Index())
		if _, err := ix.CreateWithID(id, email, RoleAdmin); err != nil {
			t.Fatal(err)
		}
		_ = l.Vault(email).Save(ctx, []byte("v"))
		_ = l.Keys(email).Save(ctx, []byte("k"))
		return l
	}
	local := newLocal(t, "me@example.com", "id-me")

	// A target without versions is written with plain saves.
	_, p := newCondProvider(t)
	vb, kb := &plainBackend{}, &plainBackend{}
	if err := AddAccounts(ctx, local, plainProv{p, vb, kb}); err != nil {
		t.Fatal(err)
	}
	if string(vb.data) != "v" || string(kb.data) != "k" {
		t.Fatalf("plain copy: %q %q", vb.data, kb.data)
	}
	// A failing save is reported.
	_, p2 := newCondProvider(t)
	if err := AddAccounts(ctx, local, plainProv{p2, &plainBackend{saveErr: errors.New("disk full")}, &plainBackend{}}); err == nil {
		t.Fatal("save failure")
	}
	// A failing source read is reported.
	_, p3 := newCondProvider(t)
	if err := AddAccounts(ctx, plainProv{local, badBackend{}, badBackend{}}, p3); err == nil {
		t.Fatal("read failure")
	}
	// The id is already used by another account in the target.
	_, p4 := newCondProvider(t)
	ix, _ := OpenIndex(ctx, p4.Index())
	if _, err := ix.CreateWithID("id-me", "other@example.com", RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if err := AddAccounts(ctx, local, p4); err == nil || !strings.Contains(err.Error(), "add me@example.com") {
		t.Fatalf("id clash: %v", err)
	}
	// A source without a vault or keys yet adds just the account.
	_, p5 := newCondProvider(t)
	empty, _ := NewFileProvider(t.TempDir(), "")
	eix, _ := OpenIndex(ctx, empty.Index())
	_, _ = eix.Create("new@example.com", RoleAdmin)
	if err := AddAccounts(ctx, empty, p5); err != nil {
		t.Fatal(err)
	}
}
