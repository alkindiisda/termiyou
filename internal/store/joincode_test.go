package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func testSettings() S3Settings {
	return S3Settings{Bucket: "my-bucket", Region: "eu-west-1", Endpoint: "https://minio.example.com", PathStyle: true,
		Prefix: "team", AccessKey: "AKIAEXAMPLE", SecretKey: "super-secret-value"}
}

func TestJoinCodeRoundTrip(t *testing.T) {
	code, err := EncryptJoin(JoinPayload{Email: "Me@Example.com", S3: testSettings()}, "right key 123")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(code, "termiyou-join:1:") {
		t.Fatalf("bad prefix: %.20s", code)
	}
	for _, secret := range []string{"super-secret-value", "AKIAEXAMPLE", "my-bucket"} {
		if strings.Contains(code, secret) {
			t.Fatalf("code leaks %q", secret)
		}
	}
	p, err := DecryptJoin("  "+code+"\n", "right key 123")
	if err != nil {
		t.Fatal(err)
	}
	if p.Email != "me@example.com" || p.S3.Bucket != "my-bucket" || p.S3.SecretKey != "super-secret-value" || p.S3.Prefix != "team/" {
		t.Fatalf("round trip lost data: %+v", p)
	}
	if p.S3.Service() != "minio.example.com" {
		t.Fatalf("service %q", p.S3.Service())
	}
}

func TestJoinCodeWrongKeyAndGarbage(t *testing.T) {
	code, err := EncryptJoin(JoinPayload{Email: "me@example.com", S3: testSettings()}, "right key 123")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecryptJoin(code, "wrong key 123"); !errors.Is(err, ErrBadJoinKey) {
		t.Fatalf("wrong key: got %v", err)
	}
	if _, err := DecryptJoin(code, ""); !errors.Is(err, ErrBadJoinKey) {
		t.Fatalf("empty key: got %v", err)
	}
	for _, bad := range []string{"", "hello", "termiyou-join:1:", "termiyou-join:1:!!!", "termiyou-join:2:AAAA", code[:len(code)-4] + "AAAA"} {
		if _, err := DecryptJoin(bad, "right key 123"); err == nil {
			t.Fatalf("%q should fail", bad)
		}
	}
	// Two codes for the same payload differ (random salt and nonce).
	again, _ := EncryptJoin(JoinPayload{Email: "me@example.com", S3: testSettings()}, "right key 123")
	if again == code {
		t.Fatal("codes must not repeat")
	}
}

func TestS3SettingsNormalize(t *testing.T) {
	ok := S3Settings{Bucket: " bkt ", AccessKey: "a", SecretKey: "s"}
	if err := ok.Normalize(); err != nil {
		t.Fatal(err)
	}
	if ok.Region != "us-east-1" || ok.Prefix != "termiyou/" || ok.Bucket != "bkt" {
		t.Fatalf("defaults: %+v", ok)
	}
	if ok.Service() != "Amazon S3" {
		t.Fatalf("service %q", ok.Service())
	}
	bad := []S3Settings{
		{Bucket: "x", AccessKey: "a", SecretKey: "s"},
		{Bucket: "bkt", AccessKey: "", SecretKey: "s"},
		{Bucket: "bkt", AccessKey: "a", SecretKey: "s", Endpoint: "ftp://x"},
		{Bucket: "bkt", AccessKey: "a", SecretKey: "s", Endpoint: "https://u:p@x"},
		{Bucket: "bkt", AccessKey: "a", SecretKey: "s", Prefix: "../x"},
		{Bucket: "bkt", AccessKey: "a", SecretKey: "s", Region: "BAD REGION"},
	}
	for i, b := range bad {
		if err := b.Normalize(); err == nil {
			t.Fatalf("case %d should fail", i)
		}
	}
}

func TestSyncFilePrivateRoundTrip(t *testing.T) {
	f := NewSyncFile(filepath.Join(t.TempDir(), "sync.json"))
	if _, ok, err := f.Load(); ok || err != nil {
		t.Fatalf("empty: ok=%v err=%v", ok, err)
	}
	s := testSettings()
	if err := f.Save(s); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(f.Path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm()&0o077 != 0 {
		t.Fatalf("file must be private, mode %v", fi.Mode())
	}
	got, ok, err := f.Load()
	if err != nil || !ok || got.SecretKey != s.SecretKey || got.Bucket != s.Bucket {
		t.Fatalf("load: %+v ok=%v err=%v", got, ok, err)
	}
	if err := f.Clear(); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := f.Load(); ok {
		t.Fatal("cleared file still loads")
	}
	if err := f.Clear(); err != nil {
		t.Fatal("clearing twice must not fail")
	}
}

func TestProbeAndCopyProvider(t *testing.T) {
	fake, s3 := newCondProvider(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := s3.Probe(ctx); err != nil {
		t.Fatal(err)
	}
	if left := fake.keys(); len(left) != 0 {
		t.Fatalf("probe must clean up, left %v", left)
	}
	if has, err := HasData(ctx, s3); err != nil || has {
		t.Fatalf("empty bucket: has=%v err=%v", has, err)
	}

	local, err := NewFileProvider(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	ix, err := OpenIndex(ctx, local.Index())
	if err != nil {
		t.Fatal(err)
	}
	u, err := ix.Create("me@example.com", RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	keys, _, _, err := CreateKeys("a long enough key")
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveKeys(ctx, local.Keys(u.Email), keys); err != nil {
		t.Fatal(err)
	}
	st, err := Open(ctx, local.Vault(u.Email), "master")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Update(addHost("h1", "web")); err != nil {
		t.Fatal(err)
	}

	if err := CopyProvider(ctx, local, s3); err != nil {
		t.Fatal(err)
	}
	if has, err := HasData(ctx, s3); err != nil || !has {
		t.Fatalf("after copy: has=%v err=%v", has, err)
	}
	remote, err := Open(ctx, s3.Vault(u.Email), "master")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	remote.Read(func(v *Vault) { n = len(v.Hosts) })
	if n != 1 {
		t.Fatalf("remote vault should have the host, has %d", n)
	}
	if _, err := LoadKeys(ctx, s3.Keys(u.Email)); err != nil {
		t.Fatal(err)
	}
}

func TestCopyProviderKeepAndNew(t *testing.T) {
	ctx := context.Background()
	mk := func() *FileProvider {
		p, err := NewFileProvider(t.TempDir(), "")
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	add := func(p *FileProvider, email string) {
		ix, err := OpenIndex(ctx, p.Index())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ix.Create(email, "admin"); err != nil {
			t.Fatal(err)
		}
	}
	emails := func(p *FileProvider) map[string]bool {
		ix, err := OpenIndex(ctx, p.Index())
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]bool{}
		for _, u := range ix.List() {
			m[u.Email] = true
		}
		return m
	}
	src, dst := mk(), mk()
	add(src, "a@example.com")
	add(dst, "b@example.com")
	if err := CopyProviderKeep(ctx, src, dst); err != nil {
		t.Fatal(err)
	}
	if m := emails(dst); !m["a@example.com"] || !m["b@example.com"] {
		t.Fatalf("keep should list both accounts, got %v", m)
	}
	if err := CopyProviderNew(ctx, src, dst); !errors.Is(err, ErrConflict) {
		t.Fatalf("copy to a filled target: %v, want ErrConflict", err)
	}
	if err := CopyProviderNew(ctx, src, mk()); err != nil {
		t.Fatalf("copy to an empty target: %v", err)
	}
}

func TestCopyProviderNewKeepsExistingDataFiles(t *testing.T) {
	ctx := context.Background()
	fake, s3 := newCondProvider(t)
	local, err := NewFileProvider(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	ix, err := OpenIndex(ctx, local.Index())
	if err != nil {
		t.Fatal(err)
	}
	u, err := ix.Create("me@example.com", RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	keys, _, _, err := CreateKeys("a long enough key")
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveKeys(ctx, local.Keys(u.Email), keys); err != nil {
		t.Fatal(err)
	}
	// Another device already wrote this account's keys but not the index yet.
	if err := s3.Keys(u.Email).Save(ctx, []byte("other device keys")); err != nil {
		t.Fatal(err)
	}
	if err := CopyProviderNew(ctx, local, s3); !errors.Is(err, ErrConflict) {
		t.Fatalf("got %v, want ErrConflict", err)
	}
	got, err := s3.Keys(u.Email).Load(ctx)
	if err != nil || string(got) != "other device keys" {
		t.Fatalf("existing keys were overwritten: %q %v", got, err)
	}
	_ = fake
}
