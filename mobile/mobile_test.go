package mobile

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"
)

func TestStartStop(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(Stop)

	url, err := Start(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(url, "http://127.0.0.1:") && !strings.HasPrefix(url, "http://localhost:") {
		t.Fatalf("launch URL must be on loopback: %s", url)
	}
	again, err := Start(dir)
	if err != nil || again != url {
		t.Fatalf("second Start must return the same URL: %q %v", again, err)
	}

	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	resp, err := c.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(strings.ToLower(string(body)), "<html") {
		t.Fatalf("launch: %d %.80q", resp.StatusCode, body)
	}

	Stop()
	if _, err := c.Get(url); err == nil {
		t.Fatal("server must be down after Stop")
	}
	Stop() // a second Stop is a no-op

	// Start works again after Stop.
	url2, err := Start(dir)
	if err != nil || url2 == "" {
		t.Fatalf("restart: %q %v", url2, err)
	}
}
