package app

import (
	"archive/zip"
	"bytes"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"termiyou/internal/store"
)

type acovSFTP struct {
	t *testing.T
	e *tenv
}

func (s acovSFTP) post(op string, body any) (int, map[string]any) {
	return bcall(s.t, s.e.c, "POST", s.e.ts.URL+"/api/sftp/"+op, body)
}

func (s acovSFTP) get(op string, kv ...string) (int, map[string]any) {
	v := url.Values{}
	for i := 0; i+1 < len(kv); i += 2 {
		v.Set(kv[i], kv[i+1])
	}
	return bcall(s.t, s.e.c, "GET", s.e.ts.URL+"/api/sftp/"+op+"?"+v.Encode(), nil)
}

func (s acovSFTP) open(hostID string) string {
	s.t.Helper()
	c, out := acovPost(s.t, s.e, "/api/sftp/open", map[string]any{"hostId": hostID, "password": "p"})
	if c != 200 {
		s.t.Fatalf("open %q: %d %v", hostID, c, out)
	}
	return out["id"].(string)
}

func (s acovSFTP) raw(method, op string, body io.Reader, ctype string, kv ...string) (int, []byte) {
	v := url.Values{}
	for i := 0; i+1 < len(kv); i += 2 {
		v.Set(kv[i], kv[i+1])
	}
	st, _, b := rawReq(s.t, s.e.c, method, s.e.ts.URL+"/api/sftp/"+op+"?"+v.Encode(), body, ctype)
	return st, b
}

func TestACovSFTPBadRequests(t *testing.T) {
	e := newEnv(t)
	s := acovSFTP{t, e}
	id := s.open("local")

	// Unknown sessions answer 410 on every endpoint.
	for _, op := range []string{"list", "download", "read"} {
		if c, _ := s.get(op, "id", "nope", "path", "/"); c != 410 {
			t.Errorf("GET %s: %d", op, c)
		}
	}
	if c, _ := s.raw("POST", "upload", strings.NewReader(""), "multipart/form-data; boundary=x", "id", "nope"); c != 410 {
		t.Errorf("upload: %d", c)
	}
	for _, op := range []string{"write", "mkdir", "rename", "delete", "chmod"} {
		if c, _ := s.post(op, map[string]any{"id": "nope"}); c != 410 {
			t.Errorf("POST %s: %d", op, c)
		}
	}
	if c, _ := s.post("transfer", map[string]any{"srcId": "nope", "dstId": id, "paths": []string{"x"}}); c != 410 {
		t.Errorf("transfer src: %d", c)
	}
	if c, _ := s.post("transfer", map[string]any{"srcId": id, "dstId": "nope", "paths": []string{"x"}}); c != 410 {
		t.Errorf("transfer dst: %d", c)
	}
	if c, _ := s.post("transfer", map[string]any{"srcId": id, "dstId": id}); c != 400 {
		t.Errorf("transfer without paths: %d", c)
	}
	// Malformed JSON.
	for _, op := range []string{"open", "write", "mkdir", "rename", "delete", "chmod", "transfer"} {
		if c, _ := s.raw("POST", op, strings.NewReader("{"), "application/json"); c != 400 {
			t.Errorf("POST %s with bad JSON: %d", op, c)
		}
	}
	// Closing an unknown session is harmless.
	if c, _ := s.post("close", map[string]any{"id": "nope"}); c != 200 {
		t.Errorf("close: %d", c)
	}
	if c, out := s.post("open", map[string]any{"hostId": "ghost"}); c != 404 {
		t.Errorf("open unknown host: %d %v", c, out)
	}
}

func TestACovSFTPLocalOps(t *testing.T) {
	e := newEnv(t)
	s := acovSFTP{t, e}
	id := s.open("local")
	root := t.TempDir()

	// Listing: default path (home), missing dir, and a symlink.
	if c, out := s.get("list", "id", id); c != 200 || out["path"] == "" {
		t.Fatalf("list home: %d %v", c, out)
	}
	if c, _ := s.get("list", "id", id, "path", filepath.Join(root, "missing")); c != 400 {
		t.Fatalf("list missing: %d", c)
	}
	sub := filepath.Join(root, "sub")
	if err := os.MkdirAll(filepath.Join(sub, "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(sub, "a.txt"), []byte("aaa"), 0o644)
	os.WriteFile(filepath.Join(sub, "deep", "b.txt"), []byte("bbb"), 0o644)
	linked := os.Symlink(sub, filepath.Join(root, "link")) == nil
	if linked {
		os.Symlink(filepath.Join(sub, "a.txt"), filepath.Join(sub, "alink"))
		code, out := s.get("list", "id", id, "path", root)
		if code != 200 {
			t.Fatalf("list: %d", code)
		}
		found := false
		for _, x := range out["entries"].([]any) {
			m := x.(map[string]any)
			if m["name"] == "link" {
				found = m["isLink"] == true && m["isDir"] == true
			}
		}
		if !found {
			t.Fatalf("symlink to a directory must be listed as a link and a directory: %v", out["entries"])
		}
	}

	// Download: a directory becomes a zip without symlinks; errors are reported.
	if c, _ := s.get("download", "id", id, "path", filepath.Join(root, "missing")); c != 404 {
		t.Fatalf("download missing: %d", c)
	}
	st, body := s.raw("GET", "download", nil, "", "id", id, "path", sub)
	if st != 200 {
		t.Fatalf("download dir: %d", st)
	}
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	sort.Strings(names)
	if strings.Join(names, ",") != "sub/a.txt,sub/deep/b.txt" {
		t.Fatalf("zip entries: %v", names)
	}
	st, body = s.raw("GET", "download", nil, "", "id", id, "path", filepath.Join(sub, "a.txt"))
	if st != 200 || string(body) != "aaa" {
		t.Fatalf("download file: %d %q", st, body)
	}
	// A directory that cannot be listed ends the zip early.
	if err := zipDir(localFS{}, filepath.Join(root, "missing"), "x", zip.NewWriter(io.Discard), 0); err == nil {
		t.Fatal("zipDir of a missing directory must fail")
	}
	if err := zipDir(localFS{}, sub, "x", zip.NewWriter(io.Discard), 33); err != nil {
		t.Fatalf("zipDir beyond the depth limit: %v", err)
	}

	// Read errors.
	if c, _ := s.get("read", "id", id, "path", filepath.Join(sub, "a.txt")); c != 200 {
		t.Fatalf("read: %d", c)
	}

	// Rename.
	if c, out := s.post("rename", map[string]any{"id": id, "path": filepath.Join(sub, "a.txt"), "name": "c.txt"}); c != 200 {
		t.Fatalf("rename: %d %v", c, out)
	}
	if c, _ := s.post("rename", map[string]any{"id": id, "path": filepath.Join(sub, "a.txt"), "name": "d.txt"}); c != 400 {
		t.Fatalf("rename of a missing file: %d", c)
	}
	if c, _ := s.post("rename", map[string]any{"id": id, "path": filepath.Join(sub, "c.txt"), "name": ".."}); c != 400 {
		t.Fatalf("rename to a bad name: %d", c)
	}

	// Chmod.
	if c, _ := s.post("chmod", map[string]any{"id": id, "path": filepath.Join(root, "missing"), "perm": 0o644}); c != 400 {
		t.Fatalf("chmod missing: %d", c)
	}
	if c, _ := s.post("chmod", map[string]any{"id": id, "path": filepath.Join(sub, "c.txt"), "perm": 0o600}); c != 200 {
		t.Fatalf("chmod: %d", c)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(filepath.Join(sub, "c.txt")); fi.Mode().Perm() != 0o600 {
			t.Fatalf("mode: %v", fi.Mode())
		}
	}

	// Upload errors: truncated part, broken framing, bad names, bad target.
	trunc := "--B\r\nContent-Disposition: form-data; name=\"file\"; filename=\"t.txt\"\r\n\r\ndata"
	if c, _ := s.raw("POST", "upload", strings.NewReader(trunc), "multipart/form-data; boundary=B", "id", id, "dir", root); c != 400 {
		t.Fatalf("truncated upload: %d", c)
	}
	if c, _ := s.raw("POST", "upload", strings.NewReader("garbage without boundary"), "multipart/form-data; boundary=B", "id", id, "dir", root); c != 400 {
		t.Fatalf("garbage upload: %d", c)
	}
	one := "--B\r\nContent-Disposition: form-data; name=\"file\"; filename=\"t.txt\"\r\n\r\ndata\r\n--B--\r\n"
	if c, _ := s.raw("POST", "upload", strings.NewReader(one), "multipart/form-data; boundary=B", "id", id, "dir", filepath.Join(root, "missing")); c != 400 {
		t.Fatalf("upload into a missing dir: %d", c)
	}

	// Delete: roots are refused, missing paths fail, directories go recursively.
	for _, p := range []string{"", "/", filepath.VolumeName(root) + string(filepath.Separator)} {
		if c, _ := s.post("delete", map[string]any{"id": id, "paths": []string{p}}); c != 400 {
			t.Fatalf("delete %q: %d", p, c)
		}
	}
	if c, _ := s.post("delete", map[string]any{"id": id, "paths": []string{filepath.Join(root, "missing")}}); c != 400 {
		t.Fatalf("delete missing: %d", c)
	}
	if c, _ := s.post("delete", map[string]any{"id": id, "paths": []string{sub}}); c != 200 {
		t.Fatalf("delete dir: %d", c)
	}
	if _, err := os.Stat(sub); !os.IsNotExist(err) {
		t.Fatal("directory not deleted")
	}
	// removeAll stops descending below the depth limit and surfaces the error.
	if err := removeAll(localFS{}, root, 0); err != nil {
		t.Fatalf("removeAll: %v", err)
	}
}

func TestACovSFTPRemoteOps(t *testing.T) {
	e := newEnv(t)
	s := acovSFTP{t, e}
	h := acovHost(t, e, e.addr, nil)
	id := s.open(h.ID)
	root := filepath.ToSlash(t.TempDir())

	c, out := s.get("list", "id", id, "path", root)
	if c != 200 || out["sep"] != "/" {
		t.Fatalf("list: %d %v", c, out)
	}
	if c, _ := s.get("list", "id", id, "path", root+"/missing"); c != 400 {
		t.Fatalf("list missing: %d", c)
	}
	if c, out := s.get("list", "id", id); c != 200 || out["path"] == "" {
		t.Fatalf("list home: %d %v", c, out)
	}
	if c, _ := s.post("mkdir", map[string]any{"id": id, "dir": root, "name": "d"}); c != 200 {
		t.Fatalf("mkdir: %d", c)
	}
	if c, _ := s.post("mkdir", map[string]any{"id": id, "dir": root, "name": "d"}); c != 400 {
		t.Fatalf("mkdir twice: %d", c)
	}
	if c, _ := s.post("write", map[string]any{"id": id, "path": root + "/d/f.txt", "content": "remote"}); c != 200 {
		t.Fatalf("write: %d", c)
	}
	if c, out := s.get("read", "id", id, "path", root+"/d/f.txt"); c != 200 || out["content"] != "remote" {
		t.Fatalf("read: %d %v", c, out)
	}
	if c, _ := s.get("read", "id", id, "path", root+"/d/none"); c != 404 {
		t.Fatalf("read missing: %d", c)
	}
	// Symlinks on the remote side.
	symlinked := os.Symlink(filepath.Join(filepath.FromSlash(root), "d"), filepath.Join(filepath.FromSlash(root), "ln")) == nil
	if symlinked {
		c, out := s.get("list", "id", id, "path", root)
		if c != 200 {
			t.Fatalf("list: %d", c)
		}
		ok := false
		for _, x := range out["entries"].([]any) {
			m := x.(map[string]any)
			if m["name"] == "ln" {
				ok = m["isLink"] == true && m["isDir"] == true
			}
		}
		if !ok {
			t.Fatalf("remote symlink: %v", out["entries"])
		}
	}
	st, body := s.raw("GET", "download", nil, "", "id", id, "path", root+"/d")
	if st != 200 {
		t.Fatalf("download: %d", st)
	}
	if zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body))); err != nil || len(zr.File) != 1 || zr.File[0].Name != "d/f.txt" {
		t.Fatalf("remote zip: %v %v", zr, err)
	}
	if c, _ := s.post("chmod", map[string]any{"id": id, "path": root + "/d/f.txt", "perm": 0o640}); c != 200 {
		t.Fatalf("chmod: %d", c)
	}
	if c, _ := s.post("rename", map[string]any{"id": id, "path": root + "/d/f.txt", "name": "g.txt"}); c != 200 {
		t.Fatalf("rename: %d", c)
	}
	// Deleting a non-empty directory removes the content first and then the
	// directory itself (through RemoveDirectory on the remote side).
	delPaths := []string{root + "/d"}
	if symlinked {
		delPaths = append(delPaths, root+"/ln")
	}
	if c, msg := s.post("delete", map[string]any{"id": id, "paths": delPaths}); c != 200 {
		t.Fatalf("delete: %d %v", c, msg)
	}
	if _, err := os.Stat(filepath.FromSlash(root + "/d")); !os.IsNotExist(err) {
		t.Fatal("remote directory not deleted")
	}
	rfs := acovSFTPFS(t, e.account(adminName), id)
	if got := rfs.Abs("a/../b"); got != "/b" {
		t.Fatalf("Abs: %q", got)
	}
	// Remove falls back to RemoveDirectory for directories.
	os.Mkdir(filepath.FromSlash(root+"/empty"), 0o755)
	if err := rfs.Remove(root + "/empty"); err != nil {
		t.Fatalf("remove dir: %v", err)
	}
	if err := rfs.Remove(root + "/empty"); err == nil {
		t.Fatal("removing a missing path must fail")
	}
	// Transfers within the remote side and remote -> local.
	local := s.open("local")
	os.WriteFile(filepath.FromSlash(root+"/up.txt"), []byte("0123456789"), 0o644)
	dst := t.TempDir()
	acovRunTransfer(t, e, id, local, dst, []string{root + "/up.txt"}, "done")
	if b, err := os.ReadFile(filepath.Join(dst, "up.txt")); err != nil || string(b) != "0123456789" {
		t.Fatalf("remote -> local: %q %v", b, err)
	}
}

func acovSFTPFS(t *testing.T, a *account, id string) vfs {
	t.Helper()
	s, err := a.sftp.get(id)
	if err != nil {
		t.Fatal(err)
	}
	return s.fs
}

func TestACovSFTPRemoteUnavailable(t *testing.T) {
	addr := acovStartSSH(t, &acovOpts{noSFTP: true})
	e := newEnv(t)
	h := acovHost(t, e, addr, nil)
	c, out := acovPost(t, e, "/api/sftp/open", map[string]any{"hostId": h.ID, "password": "p"})
	if c != 502 || !strings.Contains(out["error"].(string), "SFTP subsystem unavailable") {
		t.Fatalf("no sftp: %d %v", c, out)
	}
	// Open fails before the connection is made: a wrong password.
	h2 := acovHost(t, e, e.addr, func(x *store.Host) { x.Password = "wrong" })
	if c, _ := acovPost(t, e, "/api/sftp/open", map[string]any{"hostId": h2.ID, "password": "wrong"}); c != 502 {
		t.Fatalf("wrong password: %d", c)
	}
}

func acovRunTransfer(t *testing.T, e *tenv, src, dst, dstDir string, paths []string, want string) transferView {
	t.Helper()
	c, out := bcall(t, e.c, "POST", e.ts.URL+"/api/sftp/transfer", map[string]any{"srcId": src, "dstId": dst, "dstDir": dstDir, "paths": paths})
	if c != 200 {
		t.Fatalf("transfer: %d %v", c, out)
	}
	id := out["id"].(string)
	var tv transferView
	acovWait(t, "transfer", func() bool {
		var xs []transferView
		e.do("GET", "/api/sftp/transfers", nil, &xs)
		for _, x := range xs {
			if x.ID == id && x.State != "running" {
				tv = x
				return true
			}
		}
		return false
	})
	if tv.State != want {
		t.Fatalf("transfer state %q (%s), want %q", tv.State, tv.Error, want)
	}
	return tv
}

func TestACovSFTPTransferVariants(t *testing.T) {
	e := newEnv(t)
	s := acovSFTP{t, e}
	id := s.open("local")
	root := t.TempDir()
	src := filepath.Join(root, "src")
	os.MkdirAll(filepath.Join(src, "inner"), 0o755)
	os.WriteFile(filepath.Join(src, "one.txt"), []byte("1"), 0o644)
	os.WriteFile(filepath.Join(src, "inner", "two.txt"), []byte("22"), 0o644)
	if os.Symlink(filepath.Join(src, "one.txt"), filepath.Join(src, "lnk")) != nil {
		t.Log("symlinks unavailable, skipping the symlink part")
	}
	dst := filepath.Join(root, "dst")
	os.Mkdir(dst, 0o755)

	// Directory copy, twice: the second run finds the directory in place.
	tv := acovRunTransfer(t, e, id, id, dst, []string{src}, "done")
	if tv.Files != 2 || tv.Total != 3 || tv.Done != 3 {
		t.Fatalf("transfer counts: %+v", tv)
	}
	acovRunTransfer(t, e, id, id, dst, []string{src}, "done")
	if b, _ := os.ReadFile(filepath.Join(dst, "src", "inner", "two.txt")); string(b) != "22" {
		t.Fatalf("copied file: %q", b)
	}
	if _, err := os.Lstat(filepath.Join(dst, "src", "lnk")); err == nil {
		t.Fatal("symlinks must not be copied")
	}
	// Several paths give a combined name.
	tv = acovRunTransfer(t, e, id, id, dst, []string{filepath.Join(src, "one.txt"), filepath.Join(src, "inner")}, "done")
	if tv.Name != "one.txt and 1 more" {
		t.Fatalf("name: %q", tv.Name)
	}

	// Failures end in the error state.
	tv = acovRunTransfer(t, e, id, id, dst, []string{filepath.Join(root, "missing")}, "error")
	if tv.Error == "" {
		t.Fatal("error text missing")
	}
	// A file where the destination directory should be.
	os.WriteFile(filepath.Join(dst, "src2"), []byte("file"), 0o644)
	os.Rename(src, filepath.Join(root, "src2"))
	acovRunTransfer(t, e, id, id, dst, []string{filepath.Join(root, "src2")}, "error")
	// Destination directory is missing for a plain file.
	acovRunTransfer(t, e, id, id, filepath.Join(root, "nodir"), []string{filepath.Join(root, "src2", "one.txt")}, "error")

	// Clearing removes finished entries.
	if c, _ := bcall(t, e.c, "POST", e.ts.URL+"/api/sftp/transfers/clear", nil); c != 200 {
		t.Fatalf("clear: %d", c)
	}
	var xs []transferView
	e.do("GET", "/api/sftp/transfers", nil, &xs)
	if len(xs) != 0 {
		t.Fatalf("clear left %d entries", len(xs))
	}
}

// acovGateFS reads files only after gate is closed.
type acovGateFS struct {
	localFS
	gate chan struct{}
}

type acovGateReader struct {
	gate chan struct{}
	done bool
}

func (g acovGateFS) Open(p string) (io.ReadCloser, error) {
	return &acovGateReader{gate: g.gate}, nil
}

func (r *acovGateReader) Read(p []byte) (int, error) {
	<-r.gate
	if r.done {
		return 0, io.EOF
	}
	r.done = true
	p[0] = 'x'
	return 1, nil
}

func (r *acovGateReader) Close() error { return nil }

func TestACovSFTPTransferCancel(t *testing.T) {
	e := newEnv(t)
	s := acovSFTP{t, e}
	a := e.account(adminName)
	local := s.open("local")
	root := t.TempDir()
	file := filepath.Join(root, "f.bin")
	os.WriteFile(file, []byte("x"), 0o644)
	dst := filepath.Join(root, "out")
	os.Mkdir(dst, 0o755)

	gate := make(chan struct{})
	a.sftp.add(&sftpSession{id: "gated", label: "Gated", fs: acovGateFS{gate: gate}})
	start := func() string {
		c, out := bcall(t, e.c, "POST", e.ts.URL+"/api/sftp/transfer", map[string]any{"srcId": "gated", "dstId": local, "dstDir": dst, "paths": []string{file}})
		if c != 200 {
			t.Fatalf("transfer: %d %v", c, out)
		}
		return out["id"].(string)
	}
	state := func(id string) string {
		var xs []transferView
		e.do("GET", "/api/sftp/transfers", nil, &xs)
		for _, x := range xs {
			if x.ID == id {
				return x.State
			}
		}
		return ""
	}

	first := start()
	second := start()
	if st := state(first); st != "running" {
		t.Fatalf("state: %q", st)
	}
	// Clearing keeps running transfers.
	bcall(t, e.c, "POST", e.ts.URL+"/api/sftp/transfers/clear", nil)
	if state(first) != "running" || state(second) != "running" {
		t.Fatal("running transfers must survive a clear")
	}
	if c, _ := bcall(t, e.c, "POST", e.ts.URL+"/api/sftp/transfers/"+first+"/cancel", nil); c != 200 {
		t.Fatalf("cancel: %d", c)
	}
	a.xfer.cancelAll() // also cancels the second one
	close(gate)
	acovWait(t, "canceled transfers", func() bool { return state(first) == "canceled" && state(second) == "canceled" })
}

func TestACovLocalFSAbs(t *testing.T) {
	got := localFS{}.Abs("rel")
	if !filepath.IsAbs(got) {
		t.Fatalf("Abs must return an absolute path: %q", got)
	}
}
