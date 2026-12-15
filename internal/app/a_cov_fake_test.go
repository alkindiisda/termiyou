package app

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"termiyou/internal/store"
)

type acovInfo struct {
	name string
	mode os.FileMode
	size int64
}

func (i acovInfo) Name() string       { return i.name }
func (i acovInfo) Size() int64        { return i.size }
func (i acovInfo) Mode() os.FileMode  { return i.mode }
func (i acovInfo) ModTime() time.Time { return time.Time{} }
func (i acovInfo) IsDir() bool        { return i.mode.IsDir() }
func (i acovInfo) Sys() any           { return nil }

func acovFile(name string, size int64) os.FileInfo { return acovInfo{name, 0o644, size} }
func acovDir(name string) os.FileInfo              { return acovInfo{name, os.ModeDir | 0o755, 0} }
func acovLink(name string) os.FileInfo             { return acovInfo{name, os.ModeSymlink | 0o777, 0} }

var errACov = errors.New("acov failure")

type acovErrReader struct{}

func (acovErrReader) Read([]byte) (int, error) { return 0, errACov }
func (acovErrReader) Close() error             { return nil }

type acovFailWriter struct{}

func (acovFailWriter) Write([]byte) (int, error) { return 0, errACov }
func (acovFailWriter) Close() error              { return nil }

// acovFS is a scripted vfs. Paths are keys built with filepath.Join.
type acovFS struct {
	localFS
	dirs   map[string][]os.FileInfo // ReadDir; a missing key is an error
	infos  map[string]os.FileInfo   // Stat and Lstat; a missing key is an error
	open   func(p string) (io.ReadCloser, error)
	create func(p string) (io.WriteCloser, error)
	remove func(p string) error
}

func (f acovFS) Abs(p string) string { return p }
func (f acovFS) ReadDir(p string) ([]os.FileInfo, error) {
	if l, ok := f.dirs[p]; ok {
		return l, nil
	}
	return nil, errACov
}
func (f acovFS) Stat(p string) (os.FileInfo, error) {
	if i, ok := f.infos[p]; ok {
		return i, nil
	}
	return nil, errACov
}
func (f acovFS) Lstat(p string) (os.FileInfo, error) { return f.Stat(p) }
func (f acovFS) Open(p string) (io.ReadCloser, error) {
	if f.open != nil {
		return f.open(p)
	}
	return io.NopCloser(strings.NewReader("data")), nil
}
func (f acovFS) Create(p string) (io.WriteCloser, error) {
	if f.create != nil {
		return f.create(p)
	}
	return nil, errACov
}
func (f acovFS) Remove(p string) error {
	if f.remove != nil {
		return f.remove(p)
	}
	return nil
}

func TestACovZipDirFaults(t *testing.T) {
	j := filepath.Join
	names := func(buf *bytes.Buffer) []string {
		zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
		if err != nil {
			t.Fatal(err)
		}
		var n []string
		for _, f := range zr.File {
			n = append(n, f.Name)
		}
		return n
	}
	// Symbolic links are skipped; an unreadable file stays in the archive empty.
	fs := acovFS{dirs: map[string][]os.FileInfo{"r": {acovLink("ln"), acovFile("ok", 4), acovFile("locked", 4)}},
		open: func(p string) (io.ReadCloser, error) {
			if p == j("r", "locked") {
				return nil, errACov
			}
			return io.NopCloser(strings.NewReader("data")), nil
		}}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	if err := zipDir(fs, "r", "p", zw, 0); err != nil {
		t.Fatal(err)
	}
	zw.Close()
	if got := names(&buf); len(got) != 2 || got[0] != "p/ok" || got[1] != "p/locked" {
		t.Fatalf("entries: %v", got)
	}
	// An unreadable subdirectory ends the walk with its error.
	fs = acovFS{dirs: map[string][]os.FileInfo{"r": {acovDir("sub")}}}
	if err := zipDir(fs, "r", "p", zip.NewWriter(io.Discard), 0); !errors.Is(err, errACov) {
		t.Fatalf("nested failure: %v", err)
	}
	// A failing reader aborts too.
	fs = acovFS{dirs: map[string][]os.FileInfo{"r": {acovFile("f", 1)}},
		open: func(string) (io.ReadCloser, error) { return acovErrReader{}, nil }}
	if err := zipDir(fs, "r", "p", zip.NewWriter(io.Discard), 0); !errors.Is(err, errACov) {
		t.Fatalf("read failure: %v", err)
	}
}

func TestACovRemoveAllFaults(t *testing.T) {
	j := filepath.Join
	fs := acovFS{
		infos: map[string]os.FileInfo{"d": acovDir("d"), j("d", "f"): acovFile("f", 1)},
		dirs:  map[string][]os.FileInfo{"d": {acovFile("f", 1)}},
		remove: func(p string) error {
			if p == j("d", "f") {
				return errACov
			}
			return nil
		},
	}
	if err := removeAll(fs, "d", 0); !errors.Is(err, errACov) {
		t.Fatalf("remove failure: %v", err)
	}
	fs = acovFS{infos: map[string]os.FileInfo{"d": acovDir("d")}}
	if err := removeAll(fs, "d", 0); !errors.Is(err, errACov) {
		t.Fatalf("unreadable directory: %v", err)
	}
	// Below the depth limit a directory is removed without descending.
	if err := removeAll(fs, "d", 64); err != nil {
		t.Fatalf("depth limit: %v", err)
	}
}

func TestACovMeasureAndCopyFaults(t *testing.T) {
	j := filepath.Join
	src := acovFS{
		infos: map[string]os.FileInfo{
			"root": acovDir("root"), j("root", "f"): acovFile("f", 5), j("root", "sub"): acovDir("sub"),
			"bad": acovDir("bad"), "file": acovFile("file", 3),
		},
		dirs: map[string][]os.FileInfo{"root": {acovFile("f", 5), acovLink("ln"), acovDir("sub")}, "sub": {}},
	}
	src.dirs[j("root", "sub")] = []os.FileInfo{}
	if n := measure(src, "missing", 0); n != 0 {
		t.Fatalf("missing: %d", n)
	}
	if n := measure(src, "root", 0); n != 5 {
		t.Fatalf("size without the link: %d", n)
	}
	if n := measure(src, "bad", 0); n != 0 {
		t.Fatalf("unreadable dir: %d", n)
	}
	if n := measure(src, "root", 33); n != 0 {
		t.Fatalf("beyond the depth limit: %d", n)
	}

	dst := t.TempDir()
	xf := &transfer{}
	ctx := context.Background()
	if err := copyAny(ctx, xf, src, "missing", localFS{}, j(dst, "x"), 0); err == nil {
		t.Fatal("missing source must fail")
	}
	if err := copyAny(ctx, xf, src, "root", localFS{}, j(dst, "deep"), 33); err != nil {
		t.Fatalf("beyond the depth limit: %v", err)
	}
	if err := copyAny(ctx, xf, src, "bad", localFS{}, j(dst, "bad"), 0); !errors.Is(err, errACov) {
		t.Fatalf("unreadable source dir: %v", err)
	}
	// Links are skipped, the file is copied, the empty subdirectory created.
	src.open = func(string) (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("12345")), nil }
	if err := copyAny(ctx, xf, src, "root", localFS{}, j(dst, "root"), 0); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(j(dst, "root", "f")); string(b) != "12345" {
		t.Fatalf("copied: %q", b)
	}
	if _, err := os.Stat(j(dst, "root", "sub")); err != nil {
		t.Fatalf("subdirectory: %v", err)
	}
	if _, err := os.Lstat(j(dst, "root", "ln")); err == nil {
		t.Fatal("links must be skipped")
	}
	// An error in a child stops the copy; so does an unreadable file.
	src.open = func(string) (io.ReadCloser, error) { return nil, errACov }
	if err := copyAny(ctx, xf, src, "root", localFS{}, j(dst, "root2"), 0); !errors.Is(err, errACov) {
		t.Fatalf("child failure: %v", err)
	}
	if err := copyAny(ctx, xf, src, "file", localFS{}, j(dst, "file"), 0); !errors.Is(err, errACov) {
		t.Fatalf("open failure: %v", err)
	}
	// A canceled transfer stops before touching anything.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := copyAny(cctx, xf, src, "file", localFS{}, j(dst, "never"), 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: %v", err)
	}
}

func TestACovSFTPHandlersWithFaultyFS(t *testing.T) {
	e := newEnv(t)
	s := acovSFTP{t, e}
	a := e.account(adminName)
	j := filepath.Join
	fs := acovFS{
		infos: map[string]os.FileInfo{
			"L": acovDir("L"), j("L", "ln"): acovDir("ln"), "f": acovFile("f", 4), "big": acovFile("big", 1),
		},
		dirs: map[string][]os.FileInfo{"L": {acovLink("ln"), acovLink("dangling"), acovFile("x", 1)}},
		open: func(p string) (io.ReadCloser, error) {
			if p == "f" {
				return acovErrReader{}, nil
			}
			return nil, errACov
		},
		create: func(string) (io.WriteCloser, error) { return acovFailWriter{}, nil },
	}
	a.sftp.add(&sftpSession{id: "fake", label: "Fake", fs: fs})

	// Symbolic links are marked, and one that points at a directory is a directory.
	c, out := s.get("list", "id", "fake", "path", "L")
	if c != 200 {
		t.Fatalf("list: %d %v", c, out)
	}
	seen := map[string]map[string]any{}
	for _, x := range out["entries"].([]any) {
		m := x.(map[string]any)
		seen[m["name"].(string)] = m
	}
	if seen["ln"]["isLink"] != true || seen["ln"]["isDir"] != true || seen["dangling"]["isLink"] != true || seen["dangling"]["isDir"] != false {
		t.Fatalf("link entries: %v", seen)
	}
	// Open failures.
	if c, _ := s.get("download", "id", "fake", "path", "big"); c != 400 {
		t.Fatalf("download open failure: %d", c)
	}
	if c, _ := s.get("read", "id", "fake", "path", "big"); c != 400 {
		t.Fatalf("read open failure: %d", c)
	}
	// A read that fails midway.
	if c, _ := s.get("read", "id", "fake", "path", "f"); c != 400 {
		t.Fatalf("read failure: %d", c)
	}
	// A write that fails.
	if c, _ := s.post("write", map[string]any{"id": "fake", "path": "f", "content": "x"}); c != 400 {
		t.Fatalf("write failure: %d", c)
	}
}

func TestACovGuestCookieWithoutOwner(t *testing.T) {
	e := newGuestEnv(t)
	u, _ := url.Parse(e.ts.URL)
	g := browser(t)
	g.Jar.SetCookies(u, []*http.Cookie{{Name: guestCookie, Value: "no-dot-in-this-token", Path: "/"}})
	if c, _ := bcall(t, g, "GET", e.ts.URL+"/api/guest/me", nil); c != 401 {
		t.Fatalf("cookie without an owner id: %d", c)
	}
}

func TestACovGuestSFTPRevokedWhileConnecting(t *testing.T) {
	o := &acovOpts{subsysSeen: make(chan struct{}, 1), subsysGate: make(chan struct{})}
	addr := acovStartSSH(t, o)
	e := newGuestEnv(t)
	var h store.Host
	hn, ps, _ := net.SplitHostPort(addr)
	port, _ := strconv.Atoi(ps)
	if c, raw := e.ownerJSON("POST", "/api/hosts", map[string]any{"label": "slow", "address": hn, "port": port, "username": "u", "password": "p"}, &h); c != 201 {
		t.Fatalf("host: %d %s", c, raw)
	}
	e.host = h
	e.trustHost()
	id, token := e.share("g@example.com", false, "ro")
	g := e.redeem(token)

	type res struct {
		code int
		body map[string]any
	}
	done := make(chan res, 1)
	go func() {
		c, b := bcall(t, g, "POST", e.ts.URL+"/api/guest/sftp/open", map[string]string{})
		done <- res{c, b}
	}()
	select {
	case <-o.subsysSeen:
	case <-time.After(10 * time.Second):
		t.Fatal("the sftp request never arrived")
	}
	if c, _ := e.ownerJSON("POST", "/api/shares/"+id+"/revoke", nil, nil); c != 200 {
		t.Fatalf("revoke: %d", c)
	}
	close(o.subsysGate)
	select {
	case r := <-done:
		if r.code != 401 || r.body["code"] != "guest" {
			t.Fatalf("revoked while connecting: %d %v", r.code, r.body)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("open did not return")
	}
	if n := e.owner().sftp.shareCount(id); n != 0 {
		t.Fatalf("%d sessions left for a revoked share", n)
	}
}
