package store

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// ccovRT is a fake HTTP transport: no sockets are involved.
type ccovRT func(r *http.Request) (*http.Response, error)

func (f ccovRT) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type ccovErrBody struct{}

func (ccovErrBody) Read([]byte) (int, error) { return 0, errors.New("ccov: body broke") }
func (ccovErrBody) Close() error             { return nil }

func ccovResp(status int, body string, hdr ...string) *http.Response {
	h := http.Header{}
	for i := 0; i+1 < len(hdr); i += 2 {
		h.Set(hdr[i], hdr[i+1])
	}
	return &http.Response{
		StatusCode: status,
		Status:     http.StatusText(status),
		Header:     h,
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

var errCCovNet = errors.New("ccov: network down")

func ccovNetDown(*http.Request) (*http.Response, error) { return nil, errCCovNet }

func ccovBrokenBody(*http.Request) (*http.Response, error) {
	r := ccovResp(200, "")
	r.Body = ccovErrBody{}
	return r, nil
}

func ccovS3(rt ccovRT) *S3Backend {
	return &S3Backend{
		Bucket: "bkt", Key: "dir/obj.json", Region: "us-east-1",
		Endpoint: "http://s3.test", PathStyle: true,
		AccessKey: "ak", SecretKey: "sk",
		Client: &http.Client{Transport: rt},
		Caps:   &S3Caps{},
	}
}

func ccovStatus(code int, body string) ccovRT {
	return func(*http.Request) (*http.Response, error) { return ccovResp(code, body), nil }
}

func TestCCovS3URLFor(t *testing.T) {
	b := &S3Backend{Bucket: "bkt", Region: "eu-west-1"}
	u, err := b.urlFor("/a b/c", "x=1")
	if err != nil || u.Host != "bkt.s3.eu-west-1.amazonaws.com" || u.RawPath != "/a%20b/c" || u.RawQuery != "x=1" {
		t.Fatalf("virtual hosted: %v %v", u, err)
	}
	b = &S3Backend{Bucket: "bkt", Endpoint: "https://minio.local:9000/base/", PathStyle: true}
	u, err = b.urlFor("k", "")
	if err != nil || u.String() != "https://minio.local:9000/base/bkt/k" {
		t.Fatalf("path style: %v %v", u, err)
	}
	b = &S3Backend{Bucket: "bkt", Endpoint: "http://[::1"}
	if _, err := b.urlFor("k", ""); err == nil {
		t.Fatal("bad endpoint must fail")
	}
	// The failure surfaces from every operation.
	ctx := context.Background()
	if _, err := b.Load(ctx); err == nil {
		t.Error("Load with bad endpoint")
	}
	if _, _, _, err := b.LoadVersion(ctx, ""); err == nil {
		t.Error("LoadVersion with bad endpoint")
	}
	if _, err := b.SaveVersion(ctx, nil, ""); err == nil {
		t.Error("SaveVersion with bad endpoint")
	}
	if err := b.Save(ctx, nil); err == nil {
		t.Error("Save with bad endpoint")
	}
	if err := b.Delete(ctx); err == nil {
		t.Error("Delete with bad endpoint")
	}
	if _, err := b.List(ctx, "p/"); err == nil {
		t.Error("List with bad endpoint")
	}
}

func TestCCovS3BadRequest(t *testing.T) {
	// A method with a space makes http.NewRequest fail.
	b := ccovS3(ccovNetDown)
	u, _ := b.objectURL()
	if _, err := b.doURL(context.Background(), "BAD METHOD", u, nil, nil); err == nil {
		t.Fatal("want a request construction error")
	}
	if got := b.Describe(); got != "s3://bkt/dir/obj.json" {
		t.Errorf("Describe = %q", got)
	}
}

func TestCCovS3Load(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		rt   ccovRT
		want error
		text string
	}{
		"network": {ccovNetDown, errCCovNet, ""},
		"body":    {ccovBrokenBody, nil, "body broke"},
		"404":     {ccovStatus(404, ""), ErrNotFound, ""},
		"500":     {ccovStatus(500, "  server exploded  "), nil, "server exploded"},
	} {
		_, err := ccovS3(c.rt).Load(ctx)
		if err == nil || (c.want != nil && !errors.Is(err, c.want)) || !strings.Contains(err.Error(), c.text) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	data, err := ccovS3(ccovStatus(200, "payload")).Load(ctx)
	if err != nil || string(data) != "payload" {
		t.Fatalf("ok: %q %v", data, err)
	}
}

func TestCCovS3LoadVersion(t *testing.T) {
	ctx := context.Background()
	if _, _, _, err := ccovS3(ccovNetDown).LoadVersion(ctx, ""); !errors.Is(err, errCCovNet) {
		t.Errorf("network: %v", err)
	}
	if _, _, _, err := ccovS3(ccovBrokenBody).LoadVersion(ctx, ""); err == nil {
		t.Error("broken body")
	}
	if _, _, _, err := ccovS3(ccovStatus(404, "")).LoadVersion(ctx, ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("404: %v", err)
	}
	if _, _, _, err := ccovS3(ccovStatus(503, "slow down")).LoadVersion(ctx, ""); err == nil || !strings.Contains(err.Error(), "slow down") {
		t.Errorf("503: %v", err)
	}
	// No ETag: the version is "*".
	data, ver, changed, err := ccovS3(ccovStatus(200, "x")).LoadVersion(ctx, "")
	if err != nil || ver != "*" || !changed || string(data) != "x" {
		t.Errorf("no etag: %q %q %v %v", data, ver, changed, err)
	}
	// 304 for a conditional request.
	var sawINM string
	b := ccovS3(func(r *http.Request) (*http.Response, error) {
		sawINM = r.Header.Get("If-None-Match")
		return ccovResp(304, ""), nil
	})
	if _, ver, changed, err := b.LoadVersion(ctx, `"etag"`); err != nil || changed || ver != `"etag"` || sawINM != `"etag"` {
		t.Errorf("304: %q %v %v (INM %q)", ver, changed, err, sawINM)
	}
	// "*" never sends a conditional header.
	b = ccovS3(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("If-None-Match") != "" {
			t.Error("unexpected If-None-Match for *")
		}
		return ccovResp(200, "y", "ETag", `"e2"`), nil
	})
	if _, ver, _, err := b.LoadVersion(ctx, "*"); err != nil || ver != `"e2"` {
		t.Errorf("star: %q %v", ver, err)
	}
	// A 501 disables conditional requests and retries once.
	var calls int32
	b = ccovS3(func(r *http.Request) (*http.Response, error) {
		if atomic.AddInt32(&calls, 1) == 1 {
			return ccovResp(501, "<Error><Code>NotImplemented</Code></Error>"), nil
		}
		if r.Header.Get("If-None-Match") != "" {
			t.Error("retry must be unconditional")
		}
		return ccovResp(200, "z"), nil
	})
	if data, _, _, err := b.LoadVersion(ctx, `"old"`); err != nil || string(data) != "z" || !b.condDisabled() {
		t.Errorf("501 retry: %q %v disabled=%v", data, err, b.condDisabled())
	}
	// A second 501 is an error.
	b = ccovS3(ccovStatus(501, "NotImplemented"))
	if _, _, _, err := b.LoadVersion(ctx, `"old"`); err == nil {
		t.Error("persistent 501 must fail")
	}
}

func TestCCovS3SaveVersion(t *testing.T) {
	ctx := context.Background()
	if _, err := ccovS3(ccovNetDown).SaveVersion(ctx, []byte("d"), ""); !errors.Is(err, errCCovNet) {
		t.Errorf("network: %v", err)
	}
	for _, code := range []int{412, 409} {
		if _, err := ccovS3(ccovStatus(code, "")).SaveVersion(ctx, []byte("d"), `"e"`); !errors.Is(err, ErrConflict) {
			t.Errorf("%d: %v", code, err)
		}
	}
	if _, err := ccovS3(ccovStatus(404, "")).SaveVersion(ctx, []byte("d"), `"e"`); !errors.Is(err, ErrConflict) {
		t.Errorf("404 with If-Match: %v", err)
	}
	if _, err := ccovS3(ccovStatus(404, "nope")).SaveVersion(ctx, []byte("d"), ""); err == nil || errors.Is(err, ErrConflict) {
		t.Errorf("404 on create: %v", err)
	}
	if _, err := ccovS3(ccovStatus(500, "oops")).SaveVersion(ctx, []byte("d"), ""); err == nil || !strings.Contains(err.Error(), "oops") {
		t.Errorf("500: %v", err)
	}
	var hdrs []string
	b := ccovS3(func(r *http.Request) (*http.Response, error) {
		hdrs = append(hdrs, r.Header.Get("If-Match")+"|"+r.Header.Get("If-None-Match"))
		return ccovResp(200, ""), nil
	})
	if ver, err := b.SaveVersion(ctx, []byte("d"), ""); err != nil || ver != "*" {
		t.Errorf("create: %q %v", ver, err)
	}
	if _, err := b.SaveVersion(ctx, []byte("d"), `"e"`); err != nil {
		t.Error(err)
	}
	if strings.Join(hdrs, ",") != "|*,\"e\"|" {
		t.Errorf("conditional headers = %v", hdrs)
	}
	// 501 on the conditional PUT: retry unconditionally.
	var calls int32
	b = ccovS3(func(r *http.Request) (*http.Response, error) {
		if atomic.AddInt32(&calls, 1) == 1 {
			return ccovResp(501, "NotImplemented"), nil
		}
		if r.Header.Get("If-Match") != "" || r.Header.Get("If-None-Match") != "" {
			t.Error("retry must be unconditional")
		}
		return ccovResp(200, "", "ETag", `"n"`), nil
	})
	if ver, err := b.SaveVersion(ctx, []byte("d"), `"e"`); err != nil || ver != `"n"` {
		t.Errorf("501 retry: %q %v", ver, err)
	}
}

func TestCCovS3SaveDelete(t *testing.T) {
	ctx := context.Background()
	if err := ccovS3(ccovNetDown).Save(ctx, nil); !errors.Is(err, errCCovNet) {
		t.Errorf("save network: %v", err)
	}
	if err := ccovS3(ccovStatus(403, "denied")).Save(ctx, nil); err == nil || !strings.Contains(err.Error(), "denied") {
		t.Errorf("save 403: %v", err)
	}
	if err := ccovS3(ccovStatus(200, "")).Save(ctx, []byte("x")); err != nil {
		t.Errorf("save ok: %v", err)
	}
	if err := ccovS3(ccovNetDown).Delete(ctx); !errors.Is(err, errCCovNet) {
		t.Errorf("delete network: %v", err)
	}
	if err := ccovS3(ccovStatus(500, "bad")).Delete(ctx); err == nil || !strings.Contains(err.Error(), "bad") {
		t.Errorf("delete 500: %v", err)
	}
	if err := ccovS3(ccovStatus(404, "")).Delete(ctx); err != nil {
		t.Errorf("delete 404: %v", err)
	}
	if err := ccovS3(ccovStatus(204, "")).Delete(ctx); err != nil {
		t.Errorf("delete 204: %v", err)
	}
}

func TestCCovS3List(t *testing.T) {
	ctx := context.Background()
	if _, err := ccovS3(ccovNetDown).List(ctx, "p/"); !errors.Is(err, errCCovNet) {
		t.Errorf("network: %v", err)
	}
	if _, err := ccovS3(ccovBrokenBody).List(ctx, "p/"); err == nil {
		t.Error("broken body")
	}
	if _, err := ccovS3(ccovStatus(500, "nope")).List(ctx, "p/"); err == nil || !strings.Contains(err.Error(), "s3 LIST") {
		t.Errorf("500: %v", err)
	}
	if _, err := ccovS3(ccovStatus(200, "<not xml")).List(ctx, "p/"); err == nil || !strings.Contains(err.Error(), "parse") {
		t.Errorf("garbage: %v", err)
	}
	// Two pages, the second request carries the continuation token. A page that
	// says truncated without a token ends the listing.
	var queries []url.Values
	b := ccovS3(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		queries = append(queries, q)
		switch q.Get("continuation-token") {
		case "":
			return ccovResp(200, `<ListBucketResult><Contents><Key>p/a</Key></Contents><IsTruncated>true</IsTruncated><NextContinuationToken>tok/1 2</NextContinuationToken></ListBucketResult>`), nil
		default:
			return ccovResp(200, `<ListBucketResult><Contents><Key>p/b</Key></Contents><IsTruncated>true</IsTruncated></ListBucketResult>`), nil
		}
	})
	keys, err := b.List(ctx, "p/")
	if err != nil || strings.Join(keys, ",") != "p/a,p/b" {
		t.Fatalf("keys %v err %v", keys, err)
	}
	if len(queries) != 2 || queries[1].Get("continuation-token") != "tok/1 2" || queries[0].Get("prefix") != "p/" || queries[0].Get("list-type") != "2" {
		t.Errorf("queries = %v", queries)
	}
}

func TestCCovS3Helpers(t *testing.T) {
	if got := s3QueryEscape("a b/c~d_e-f.g"); got != "a%20b%2Fc~d_e-f.g" {
		t.Errorf("s3QueryEscape = %q", got)
	}
	if got := s3Escape("/a b/ü"); got != "/a%20b/%C3%BC" {
		t.Errorf("s3Escape = %q", got)
	}
	long := strings.Repeat("x", 400)
	if got := snippet([]byte(" " + long + " ")); len(got) != 303 || !strings.HasSuffix(got, "...") {
		t.Errorf("snippet length %d", len(got))
	}
	var nilCaps S3Backend
	nilCaps.disableCond() // must not panic without Caps
	if nilCaps.condDisabled() {
		t.Error("no Caps cannot be disabled")
	}
	if !notImplemented(501, nil) || !notImplemented(400, []byte("<Code>NotImplemented</Code>")) || notImplemented(400, []byte("x")) {
		t.Error("notImplemented")
	}
}

func TestCCovS3SignsWithSessionToken(t *testing.T) {
	var got http.Header
	b := ccovS3(func(r *http.Request) (*http.Response, error) {
		got = r.Header.Clone()
		return ccovResp(200, ""), nil
	})
	b.SessionToken = "tok"
	b.ContentType = "application/octet-stream"
	if err := b.Save(context.Background(), []byte("x")); err != nil {
		t.Fatal(err)
	}
	if got.Get("x-amz-security-token") != "tok" || got.Get("Content-Type") != "application/octet-stream" ||
		!strings.Contains(got.Get("Authorization"), "x-amz-security-token") {
		t.Errorf("headers = %v", got)
	}
}

func TestCCovS3DefaultClient(t *testing.T) {
	// Without a Client the backend builds its own; an unresolvable scheme fails
	// at the transport without touching the network.
	b := &S3Backend{Bucket: "bkt", Key: "k", Region: "us-east-1", Endpoint: "badscheme://host", PathStyle: true}
	if _, err := b.Load(context.Background()); err == nil {
		t.Fatal("want a transport error")
	}
}

func TestCCovFileBackendErrors(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	file := filepath.Join(dir, "plain")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Parent is a regular file: MkdirAll fails.
	if err := (&FileBackend{Path: filepath.Join(file, "sub", "v.json")}).Save(ctx, []byte("x")); err == nil {
		t.Error("save below a file")
	}
	// The temp name is a directory: WriteFile fails.
	b := &FileBackend{Path: filepath.Join(dir, "v.json")}
	if err := os.Mkdir(b.Path+".tmp", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := b.Save(ctx, []byte("x")); err == nil {
		t.Error("save with a directory as temp file")
	}
	// The target is a non-empty directory: Rename fails and the temp is removed.
	b = &FileBackend{Path: filepath.Join(dir, "target")}
	if err := os.MkdirAll(filepath.Join(b.Path, "child"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := b.Save(ctx, []byte("x")); err == nil {
		t.Error("save over a directory")
	}
	if _, err := os.Stat(b.Path + ".tmp"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("temp file left behind: %v", err)
	}
	// Load of a directory is a read error, not ErrNotFound.
	if _, err := b.Load(ctx); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("load of a directory: %v", err)
	}
	if _, _, _, err := b.LoadVersion(ctx, ""); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("LoadVersion of a directory: %v", err)
	}
	// A path that cannot be stat'ed.
	bad := &FileBackend{Path: filepath.Join(dir, "bad\x00name")}
	if _, _, _, err := bad.LoadVersion(ctx, ""); err == nil {
		t.Error("LoadVersion with an invalid path")
	}
	if _, err := bad.SaveVersion(ctx, []byte("x"), ""); err == nil {
		t.Error("SaveVersion with an invalid path")
	}
	// SaveVersion whose write fails.
	wb := &FileBackend{Path: filepath.Join(file, "x.json")}
	if _, err := wb.SaveVersion(ctx, []byte("x"), ""); err == nil {
		t.Error("SaveVersion below a file")
	}
	// "*" matches any existing file.
	ok := &FileBackend{Path: filepath.Join(dir, "star.json")}
	if _, err := ok.SaveVersion(ctx, []byte("1"), "*"); !errors.Is(err, ErrConflict) {
		t.Errorf("* on a missing file: %v", err)
	}
	if _, err := ok.SaveVersion(ctx, []byte("1"), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := ok.SaveVersion(ctx, []byte("22"), "*"); err != nil {
		t.Errorf("* on an existing file: %v", err)
	}
	ok.RemoveStale()
	if got := ok.Describe(); got != "file:"+ok.Path {
		t.Errorf("Describe = %q", got)
	}
}
