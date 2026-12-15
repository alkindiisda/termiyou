package embedded

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGateAndLaunch(t *testing.T) {
	dir := t.TempDir()
	in, err := Start(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()

	if !strings.HasPrefix(in.Addr(), "127.0.0.1:") {
		t.Fatalf("must listen on loopback, got %s", in.Addr())
	}
	base := "http://" + in.Addr()

	// No cookie: forbidden.
	resp, err := http.Get(base + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("no cookie: got %d, want 403", resp.StatusCode)
	}
	// Wrong token: forbidden.
	resp, _ = http.Get(base + launchPath + "?t=nope")
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("bad token: got %d, want 403", resp.StatusCode)
	}

	// Launch URL sets the cookie and the UI is then served.
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	resp, err = c.Get(in.LaunchURL())
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(strings.ToLower(string(body)), "<html") {
		t.Fatalf("launch: status %d, body %.80q", resp.StatusCode, body)
	}
}

func TestPortIsReused(t *testing.T) {
	dir := t.TempDir()
	a, err := Start(dir)
	if err != nil {
		t.Fatal(err)
	}
	addr := a.Addr()
	a.Close()
	b, err := Start(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if b.Addr() != addr {
		t.Fatalf("port changed: %s -> %s", addr, b.Addr())
	}
}

// A saved bucket that cannot be read, or that cannot be reached, must not stop
// the app from opening on its local copy.
func TestStartSurvivesBrokenSyncSettings(t *testing.T) {
	for name, content := range map[string]string{
		"corrupt":     "{not json",
		"unreachable": `{"bucket":"bkt","region":"us-east-1","endpoint":"http://127.0.0.1:1","pathStyle":true,"prefix":"termiyou/","accessKey":"ak","secretKey":"sk"}`,
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, syncFile), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		in, err := Start(dir)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		in.Close()
	}
}
