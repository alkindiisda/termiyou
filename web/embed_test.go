package web

import (
	"encoding/json"
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

func mustRead(t *testing.T, name string) string {
	t.Helper()
	b, err := fs.ReadFile(FS(), name)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return string(b)
}

func exists(name string) bool {
	st, err := fs.Stat(FS(), strings.TrimPrefix(name, "/"))
	return err == nil && !st.IsDir()
}

func TestRequiredFilesAreEmbedded(t *testing.T) {
	for _, name := range []string{"index.html", "guest.html", "app.css", "manifest.webmanifest", "sw.js", "icons/icon.svg", "vendor/xterm.js", "vendor/xterm.css"} {
		if !exists(name) {
			t.Errorf("%s is not embedded", name)
		}
	}
	if exists("embed.go") || exists("embed_test.go") {
		t.Error("Go sources must not be embedded")
	}
}

var refRe = regexp.MustCompile(`(?:src|href)="([^"]+)"`)

// Every local script, stylesheet and icon a page loads must be embedded.
func TestPageReferencesExist(t *testing.T) {
	for _, page := range []string{"index.html", "guest.html"} {
		html := mustRead(t, page)
		refs := refRe.FindAllStringSubmatch(html, -1)
		if len(refs) == 0 {
			t.Fatalf("%s: no references found", page)
		}
		for _, m := range refs {
			ref := m[1]
			if strings.HasPrefix(ref, "data:") || strings.HasPrefix(ref, "http") || strings.HasPrefix(ref, "#") {
				continue
			}
			ref = strings.SplitN(strings.SplitN(ref, "?", 2)[0], "#", 2)[0]
			if ref == "" || ref == "/" {
				continue
			}
			if !exists(ref) {
				t.Errorf("%s references %s, which is not embedded", page, m[1])
			}
		}
	}
}

var shellRe = regexp.MustCompile(`(?s)const SHELL = \[(.*?)\];`)
var quotedRe = regexp.MustCompile(`'([^']+)'`)

// The service worker install fails if any shell file is missing.
func TestServiceWorkerShellExists(t *testing.T) {
	sw := mustRead(t, "sw.js")
	m := shellRe.FindStringSubmatch(sw)
	if m == nil {
		t.Fatal("SHELL list not found in sw.js")
	}
	entries := quotedRe.FindAllStringSubmatch(m[1], -1)
	if len(entries) == 0 {
		t.Fatal("SHELL list is empty")
	}
	seen := map[string]bool{}
	for _, e := range entries {
		u := e[1]
		if seen[u] {
			t.Errorf("sw.js lists %s twice", u)
		}
		seen[u] = true
		if u == "/" {
			continue
		}
		if !exists(u) {
			t.Errorf("sw.js caches %s, which is not embedded", u)
		}
	}
	// Every script index.html loads should be available offline.
	for _, r := range refRe.FindAllStringSubmatch(mustRead(t, "index.html"), -1) {
		if strings.HasSuffix(r[1], ".js") || strings.HasSuffix(r[1], ".css") {
			if !seen["/"+strings.TrimPrefix(r[1], "/")] {
				t.Errorf("index.html loads %s but sw.js does not cache it", r[1])
			}
		}
	}
	for _, never := range []string{"/api/", "/ws/", "/g/"} {
		if !strings.Contains(sw, "'"+never+"'") {
			t.Errorf("sw.js must never cache %s", never)
		}
	}
}

func TestManifest(t *testing.T) {
	var m struct {
		Name      string `json:"name"`
		ShortName string `json:"short_name"`
		StartURL  string `json:"start_url"`
		Display   string `json:"display"`
		Icons     []struct {
			Src     string `json:"src"`
			Purpose string `json:"purpose"`
		} `json:"icons"`
	}
	if err := json.Unmarshal([]byte(mustRead(t, "manifest.webmanifest")), &m); err != nil {
		t.Fatalf("manifest is not valid JSON: %v", err)
	}
	if m.Name == "" || m.ShortName == "" || m.StartURL == "" || m.Display == "" {
		t.Fatalf("manifest is missing fields: %+v", m)
	}
	if len(m.Icons) == 0 {
		t.Fatal("manifest has no icons")
	}
	for _, ic := range m.Icons {
		if !exists(ic.Src) {
			t.Errorf("manifest icon %s is not embedded", ic.Src)
		}
	}
}
