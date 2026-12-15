package embedded

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCCovStartErrors(t *testing.T) {
	if _, err := Start(""); err == nil || !strings.Contains(err.Error(), "data directory is required") {
		t.Errorf("empty dir: %v", err)
	}
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Start(filepath.Join(blocker, "data")); err == nil {
		t.Error("data directory below a file")
	}
	// An account index that cannot be parsed stops the server from starting.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "users.json"), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if in, err := Start(dir); err == nil {
		in.Close()
		t.Error("corrupt users.json")
	}
}

func TestCCovListenIgnoresBadPortFiles(t *testing.T) {
	for name, content := range map[string]string{
		"garbage": "not a port",
		"zero":    "0",
		"huge":    "70000",
		"empty":   "",
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, portFile), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		ln, err := listen(dir)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		saved, _ := os.ReadFile(filepath.Join(dir, portFile))
		if !strings.HasSuffix(ln.Addr().String(), ":"+string(saved)) {
			t.Errorf("%s: saved port %q does not match %s", name, saved, ln.Addr())
		}
		ln.Close()
	}
}

// A saved bucket that answers (here: empty) is used for the data.
func TestCCovStartOnReachableBucket(t *testing.T) {
	s3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer s3.Close()
	dir := t.TempDir()
	settings := `{"bucket":"bkt","region":"us-east-1","endpoint":"` + s3.URL + `","pathStyle":true,"prefix":"termiyou/","accessKey":"ak","secretKey":"sk"}`
	if err := os.WriteFile(filepath.Join(dir, syncFile), []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}
	in, err := Start(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := in.Close(); err != nil {
		t.Errorf("close: %v", err)
	}
	if err := in.Close(); err != nil {
		t.Errorf("second close: %v", err)
	}
}

// Creating the owner account resolves the account's recordings directory.
func TestCCovSignupUsesAccountRecordingsDir(t *testing.T) {
	dir := t.TempDir()
	in, err := Start(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	resp, err := c.Get(in.LaunchURL())
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()

	base := strings.SplitN(in.LaunchURL(), "/__launch", 2)[0] // http://localhost:<port>, where the cookie lives
	body, _ := json.Marshal(map[string]string{"email": "owner@example.com", "key": "a long enough key 123"})
	req, _ := http.NewRequest(http.MethodPost, base+"/api/auth/signup", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", base)
	req.Header.Set("X-Termiyou", "1")
	resp, err = c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("signup: %d %s", resp.StatusCode, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "users", "owner@example.com")); err != nil {
		t.Errorf("account folder missing: %v", err)
	}
}
