package store

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestFolderProvider(t *testing.T) {
	ctx := context.Background()
	fake, p := newCondProvider(t)
	st := S3Settings{Bucket: "bkt", Region: "us-east-1", Endpoint: p.Base.Endpoint, PathStyle: true,
		Prefix: "termiyou/", AccessKey: "ak", SecretKey: "sk", Account: "Friend@Example.com", AccountID: " id1 "}
	if err := st.Normalize(); err != nil || st.Account != "friend@example.com" || st.AccountID != "id1" {
		t.Fatalf("settings: %v %+v", err, st)
	}
	// A key limited to one account keeps its account list in that folder,
	// probes there and has no legacy vault.
	fp := st.Provider()
	fp.Base.Client = p.Base.Client
	if fp.Account != "friend@example.com" || fp.Index().Describe() != "s3://bkt/termiyou/users/friend@example.com/account.json" {
		t.Fatalf("index: %s", fp.Index().Describe())
	}
	if err := fp.Probe(ctx); err != nil {
		t.Fatal(err)
	}
	if state, err := Inspect(ctx, fp.Legacy()); err != nil || state != "new" {
		t.Fatalf("legacy: %q %v", state, err)
	}
	if err := fp.RetireLegacy(ctx); err != nil {
		t.Fatal(err)
	}
	ix, _ := OpenIndex(ctx, fp.Index())
	if _, err := ix.CreateWithID("id1", "friend@example.com", RoleAdmin); err != nil {
		t.Fatal(err)
	}
	for _, k := range fake.keys() {
		if !strings.HasPrefix(k, "termiyou/users/friend@example.com/") {
			t.Fatalf("wrote outside the folder: %s", k)
		}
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

func TestInviteJoinCode(t *testing.T) {
	// An invite carries the bucket settings for the invited email.
	st := S3Settings{Bucket: "bkt", Region: "us-east-1", Prefix: "termiyou/", AccessKey: "a", SecretKey: "s"}
	code, err := EncryptJoin(JoinPayload{Email: "f@example.com", S3: st, Invite: true}, "PASS-WORD")
	if err != nil {
		t.Fatal(err)
	}
	p, err := DecryptJoin(code, "PASS-WORD")
	if err != nil || !p.Invite || p.S3.AccessKey != "a" || p.Email != "f@example.com" {
		t.Fatalf("invite: %+v %v", p, err)
	}
	if _, err := DecryptJoin(code, "wrong"); !errors.Is(err, ErrBadJoinKey) {
		t.Fatalf("wrong password: %v", err)
	}
	// A folder key belongs to its own account only.
	other := st
	other.Account = "g@example.com"
	c, _ := EncryptJoin(JoinPayload{Email: "f@example.com", S3: other}, "k")
	if _, err := DecryptJoin(c, "k"); !errors.Is(err, ErrBadJoinCode) {
		t.Fatalf("folder key of another account: %v", err)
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
