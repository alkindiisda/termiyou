package app

import (
	"strings"
	"testing"
)

func TestPWAFilesHeaders(t *testing.T) {
	srv := newTestServer(t, nil).srv
	for path, want := range map[string]string{
		"/sw.js":                "text/javascript",
		"/manifest.webmanifest": "application/manifest+json",
	} {
		rec := do(srv, "GET", "127.0.0.1:8000", "127.0.0.1:5555", path, "", nil)
		if rec.Code != 200 {
			t.Fatalf("%s: %d", path, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, want) {
			t.Errorf("%s content type %q, want %q", path, ct, want)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Errorf("%s cache control %q", path, cc)
		}
	}
	// API responses on guest routes stay uncacheable.
	rec := do(srv, "GET", "127.0.0.1:8000", "127.0.0.1:5555", "/api/guest/me", "", nil)
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("guest api cache control %q", cc)
	}
}
