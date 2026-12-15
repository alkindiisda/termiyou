package app

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// rawReq sends a request with the CSRF header and returns status, headers and body.
func rawReq(t *testing.T, c *http.Client, method, u string, body io.Reader, ctype string) (int, http.Header, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, u, body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Termiyou", "1")
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, res.Header, b
}

func TestLocalSFTPFlow(t *testing.T) {
	e := newTestServer(t, nil)
	c, _ := e.signupCode("admin", unlockKey)
	base := e.ts.URL + "/api/sftp/"
	post := func(op string, body any) (int, map[string]any) {
		return bcall(t, c, "POST", base+op, body)
	}
	q := func(id string, kv ...string) string {
		v := url.Values{"id": {id}}
		for i := 0; i+1 < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		return v.Encode()
	}

	code, open := post("open", map[string]any{"hostId": "local"})
	if code != 200 {
		t.Fatalf("open: %d %v", code, open)
	}
	id := open["id"].(string)
	if open["sep"] != string(filepath.Separator) {
		t.Fatalf("sep: %v", open["sep"])
	}

	root := t.TempDir()
	dir := filepath.Join(root, "docs")
	if code, b := post("mkdir", map[string]any{"id": id, "dir": root, "name": "docs"}); code != 200 {
		t.Fatalf("mkdir: %d %v", code, b)
	}
	if code, _ := post("mkdir", map[string]any{"id": id, "dir": root, "name": "docs"}); code != 400 {
		t.Fatalf("mkdir twice must fail: %d", code)
	}
	if code, _ := post("mkdir", map[string]any{"id": id, "dir": root, "name": ".."}); code != 400 {
		t.Fatalf("mkdir with bad name must fail: %d", code)
	}

	// write and read back
	file := filepath.Join(dir, "a.txt")
	if code, b := post("write", map[string]any{"id": id, "path": file, "content": "héllo"}); code != 200 {
		t.Fatalf("write: %d %v", code, b)
	}
	if code, _ := post("write", map[string]any{"id": id, "path": filepath.Join(root, "nope", "x"), "content": "x"}); code != 400 {
		t.Fatalf("write into a missing directory must fail: %d", code)
	}
	code, b := bcall(t, c, "GET", base+"read?"+q(id, "path", file), nil)
	if code != 200 || b["content"] != "héllo" {
		t.Fatalf("read: %d %v", code, b)
	}
	if code, _ := bcall(t, c, "GET", base+"read?"+q(id, "path", dir), nil); code != 400 {
		t.Fatalf("reading a directory must fail: %d", code)
	}
	if code, _ := bcall(t, c, "GET", base+"read?"+q(id, "path", filepath.Join(root, "missing")), nil); code != 404 {
		t.Fatalf("reading a missing file must 404: %d", code)
	}
	big := filepath.Join(root, "big.bin")
	if err := os.WriteFile(big, make([]byte, maxEditSize+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _ := bcall(t, c, "GET", base+"read?"+q(id, "path", big), nil); code != 400 {
		t.Fatalf("reading a file over the edit limit must fail: %d", code)
	}

	// multipart upload
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "up\\load.txt")
	fw.Write([]byte("uploaded"))
	mw.WriteField("note", "ignored")
	mw.Close()
	st, _, body := rawReq(t, c, "POST", base+"upload?"+q(id, "dir", dir), &buf, mw.FormDataContentType())
	if st != 200 || !strings.Contains(string(body), `"uploaded":1`) {
		t.Fatalf("upload: %d %s", st, body)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "load.txt")); err != nil || string(got) != "uploaded" {
		t.Fatalf("uploaded file: %q %v", got, err)
	}
	if st, _, _ := rawReq(t, c, "POST", base+"upload?"+q(id, "dir", dir), strings.NewReader("not multipart"), "text/plain"); st != 400 {
		t.Fatalf("upload without multipart must fail: %d", st)
	}
	buf.Reset()
	mw = multipart.NewWriter(&buf)
	fw, _ = mw.CreateFormFile("file", "..")
	fw.Write([]byte("x"))
	mw.Close()
	if st, _, _ := rawReq(t, c, "POST", base+"upload?"+q(id, "dir", dir), &buf, mw.FormDataContentType()); st != 400 {
		t.Fatalf("upload with a bad name must fail: %d", st)
	}
	buf.Reset()
	mw = multipart.NewWriter(&buf)
	fw, _ = mw.CreateFormFile("file", "x.txt")
	fw.Write([]byte("x"))
	mw.Close()
	if st, _, _ := rawReq(t, c, "POST", base+"upload?"+q(id, "dir", filepath.Join(root, "missing")), &buf, mw.FormDataContentType()); st != 400 {
		t.Fatalf("upload into a missing directory must fail: %d", st)
	}

	// list: directories first, then names case-insensitively
	os.WriteFile(filepath.Join(root, "Zed.txt"), []byte("z"), 0o600)
	os.Mkdir(filepath.Join(root, "alpha"), 0o755)
	code, b = bcall(t, c, "GET", base+"list?"+q(id, "path", root), nil)
	if code != 200 {
		t.Fatalf("list: %d %v", code, b)
	}
	entries := b["entries"].([]any)
	var names []string
	for _, en := range entries {
		names = append(names, en.(map[string]any)["name"].(string))
	}
	if len(names) < 4 || names[0] != "alpha" || names[1] != "docs" || names[len(names)-1] != "Zed.txt" {
		t.Fatalf("list order: %v", names)
	}
	if code, _ := bcall(t, c, "GET", base+"list?"+q(id, "path", file), nil); code != 400 {
		t.Fatalf("listing a file must fail: %d", code)
	}
	if code, b := bcall(t, c, "GET", base+"list?id="+id, nil); code != 200 || b["path"] == "" {
		t.Fatalf("list of the home directory: %d %v", code, b)
	}

	// symlink entries are flagged (skipped where symlinks are not allowed)
	if err := os.Symlink(dir, filepath.Join(root, "link")); err == nil {
		_, b = bcall(t, c, "GET", base+"list?"+q(id, "path", root), nil)
		found := false
		for _, en := range b["entries"].([]any) {
			m := en.(map[string]any)
			if m["name"] == "link" && m["isLink"] == true && m["isDir"] == true {
				found = true
			}
		}
		if !found {
			t.Fatalf("symlink to a directory must be flagged: %v", b["entries"])
		}
	}

	// download a file and a directory (zip)
	st, hdr, body := rawReq(t, c, "GET", base+"download?"+q(id, "path", file), nil, "")
	if st != 200 || string(body) != "héllo" || !strings.Contains(hdr.Get("Content-Disposition"), "a.txt") {
		t.Fatalf("download file: %d %q %v", st, body, hdr)
	}
	st, hdr, body = rawReq(t, c, "GET", base+"download?"+q(id, "path", dir), nil, "")
	if st != 200 || hdr.Get("Content-Type") != "application/zip" {
		t.Fatalf("download dir: %d %v", st, hdr)
	}
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	var zipped []string
	for _, f := range zr.File {
		zipped = append(zipped, f.Name)
	}
	if len(zipped) != 2 || !strings.HasPrefix(zipped[0], "docs/") {
		t.Fatalf("zip entries: %v", zipped)
	}
	if st, _, _ := rawReq(t, c, "GET", base+"download?"+q(id, "path", filepath.Join(root, "missing")), nil, ""); st != 404 {
		t.Fatalf("download of a missing file must 404: %d", st)
	}

	// rename and chmod
	if code, b := post("rename", map[string]any{"id": id, "path": file, "name": "b.txt"}); code != 200 {
		t.Fatalf("rename: %d %v", code, b)
	}
	renamed := filepath.Join(dir, "b.txt")
	if _, err := os.Stat(renamed); err != nil {
		t.Fatalf("renamed file missing: %v", err)
	}
	if code, _ := post("rename", map[string]any{"id": id, "path": renamed, "name": "/"}); code != 400 {
		t.Fatalf("rename to an invalid name must fail: %d", code)
	}
	if code, _ := post("rename", map[string]any{"id": id, "path": filepath.Join(dir, "gone"), "name": "x"}); code != 400 {
		t.Fatalf("rename of a missing file must fail: %d", code)
	}
	if code, b := post("chmod", map[string]any{"id": id, "path": renamed, "perm": 0o600}); code != 200 {
		t.Fatalf("chmod: %d %v", code, b)
	}
	if code, _ := post("chmod", map[string]any{"id": id, "path": filepath.Join(dir, "gone"), "perm": 0o600}); code != 400 {
		t.Fatalf("chmod of a missing file must fail: %d", code)
	}

	// transfer a directory to another directory, then watch it finish
	dest := filepath.Join(root, "alpha")
	code, b = post("transfer", map[string]any{"srcId": id, "paths": []string{dir, big}, "dstId": id, "dstDir": dest})
	if code != 200 {
		t.Fatalf("transfer: %d %v", code, b)
	}
	waitTransfers(t, c, base, "done")
	if got, err := os.ReadFile(filepath.Join(dest, "docs", "b.txt")); err != nil || string(got) != "héllo" {
		t.Fatalf("transferred file: %q %v", got, err)
	}
	if code, _ := post("transfer", map[string]any{"srcId": id, "paths": []string{}, "dstId": id, "dstDir": dest}); code != 400 {
		t.Fatalf("empty transfer must fail: %d", code)
	}
	if code, _ := post("transfer", map[string]any{"srcId": "nope", "paths": []string{dir}, "dstId": id, "dstDir": dest}); code != 410 {
		t.Fatalf("transfer from an unknown session must 410: %d", code)
	}
	// a failing transfer ends in the error state
	post("transfer", map[string]any{"srcId": id, "paths": []string{filepath.Join(root, "missing")}, "dstId": id, "dstDir": dest})
	waitTransfers(t, c, base, "error")
	// cancel a transfer by id and clear finished ones
	var views []map[string]any
	_, _, raw := rawReq(t, c, "GET", base+"transfers", nil, "")
	json.Unmarshal(raw, &views)
	if len(views) < 2 {
		t.Fatalf("transfer list: %s", raw)
	}
	if st, _, _ := rawReq(t, c, "POST", base+"transfers/"+views[0]["id"].(string)+"/cancel", nil, ""); st != 200 {
		t.Fatalf("cancel: %d", st)
	}
	st, _, raw = rawReq(t, c, "POST", base+"transfers/clear", nil, "")
	if st != 200 || strings.TrimSpace(string(raw)) != "[]" {
		t.Fatalf("clear: %d %s", st, raw)
	}

	// delete: refuses a root, removes a tree
	if code, _ := post("delete", map[string]any{"id": id, "paths": []string{string(filepath.Separator)}}); code != 400 {
		t.Fatalf("deleting a root must fail: %d", code)
	}
	if code, _ := post("delete", map[string]any{"id": id, "paths": []string{""}}); code != 400 {
		t.Fatalf("deleting an empty path must fail: %d", code)
	}
	if code, _ := post("delete", map[string]any{"id": id, "paths": []string{filepath.Join(root, "missing")}}); code != 400 {
		t.Fatalf("deleting a missing path must fail: %d", code)
	}
	if code, b := post("delete", map[string]any{"id": id, "paths": []string{dir, dest}}); code != 200 {
		t.Fatalf("delete: %d %v", code, b)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("directory not removed: %v", err)
	}

	// close, then the session is gone
	if code, _ := post("close", map[string]any{"id": id}); code != 200 {
		t.Fatalf("close: %d", code)
	}
	if code, _ := bcall(t, c, "GET", base+"list?"+q(id), nil); code != 410 {
		t.Fatalf("closed session must 410: %d", code)
	}
	if code, _ := post("close", map[string]any{"id": "unknown"}); code != 200 {
		t.Fatalf("closing an unknown session is a no-op: %d", code)
	}
	if code, _ := post("open", map[string]any{"hostId": "no-such-host"}); code != 404 {
		t.Fatalf("opening an unknown host must 404: %d", code)
	}
}

func waitTransfers(t *testing.T, c *http.Client, base, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		_, _, raw := rawReq(t, c, "GET", base+"transfers", nil, "")
		var views []struct {
			State string `json:"state"`
		}
		json.Unmarshal(raw, &views)
		running, seen := false, false
		for _, v := range views {
			if v.State == "running" {
				running = true
			}
			if v.State == want {
				seen = true
			}
		}
		if !running && seen {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no transfer reached state %q", want)
}

func TestSFTPHelpers(t *testing.T) {
	for in, want := range map[string]string{"a.txt": "a.txt", `C:\x\y.txt`: "y.txt", "/a/b/": "b"} {
		if got, err := safeName(in); err != nil || got != want {
			t.Errorf("safeName(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", ".", "..", "/", `\`} {
		if _, err := safeName(in); err == nil {
			t.Errorf("safeName(%q) must fail", in)
		}
	}
	if got := urlPathEscape("a b/é~-_."); got != "a%20b%2F%C3%A9~-_." {
		t.Errorf("urlPathEscape: %s", got)
	}
	cd := contentDisposition("é\"x\\.txt")
	if !strings.Contains(cd, `filename="__x_.txt"`) || !strings.Contains(cd, "filename*=UTF-8''%C3%A9%22x%5C.txt") {
		t.Errorf("contentDisposition: %s", cd)
	}

	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "a", "b"), 0o755)
	os.WriteFile(filepath.Join(root, "a", "b", "f"), []byte("12345"), 0o600)
	os.WriteFile(filepath.Join(root, "a", "g"), []byte("123"), 0o600)
	var fs localFS
	if n := measure(fs, filepath.Join(root, "a"), 0); n != 8 {
		t.Errorf("measure = %d", n)
	}
	if n := measure(fs, filepath.Join(root, "missing"), 0); n != 0 {
		t.Errorf("measure of a missing path = %d", n)
	}
	if n := measure(fs, filepath.Join(root, "a"), 33); n != 0 {
		t.Errorf("measure past the depth limit = %d", n)
	}
	var zb bytes.Buffer
	zw := zip.NewWriter(&zb)
	if err := zipDir(fs, filepath.Join(root, "a"), "a", zw, 33); err != nil {
		t.Errorf("zipDir past the depth limit: %v", err)
	}
	if err := zipDir(fs, filepath.Join(root, "missing"), "m", zw, 0); err == nil {
		t.Errorf("zipDir of a missing directory must fail")
	}
	// removeAll refuses nothing but reports a missing path
	if err := removeAll(fs, filepath.Join(root, "missing"), 0); err == nil {
		t.Errorf("removeAll of a missing path must fail")
	}
	if err := removeAll(fs, filepath.Join(root, "a"), 0); err != nil {
		t.Errorf("removeAll: %v", err)
	}
}
