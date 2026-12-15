package app

import (
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"termiyou/internal/store"
)

func TestBCovNewErrors(t *testing.T) {
	static := fstest.MapFS{"index.html": {Data: []byte("ok")}}
	if _, err := New(Config{}, static); err == nil || !strings.Contains(err.Error(), "no storage provider") {
		t.Fatalf("nil provider: %v", err)
	}
	fp, err := store.NewFileProvider(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	bp := &bcovProv{FileProvider: fp}
	bp.indexLoad.Store(true)
	if _, err := New(Config{Provider: bp}, static); err == nil {
		t.Fatal("a failing index load must fail New")
	}
	// App sync needs the switchable provider it is configured with.
	_, err = New(Config{Provider: fp, AppSync: &AppSync{}}, static)
	if err == nil || !strings.Contains(err.Error(), "switchable") {
		t.Fatalf("app sync misconfigured: %v", err)
	}
}

func TestBCovFailStateCap(t *testing.T) {
	f := &failState{}
	f.hit(1, time.Minute)
	f.hit(1, time.Minute)
	f.hit(1, time.Minute)
	if d := time.Until(f.until); d < 3*time.Minute || d > 5*time.Minute {
		t.Fatalf("doubled lockout %v", d)
	}
}

func TestBCovSiteAndOrigin(t *testing.T) {
	e := newTestServer(t, func(c *Config) { c.Password = "sitepw" })
	c := browser(t)
	if code, _ := bcall(t, c, "POST", e.ts.URL+"/api/auth/site", map[string]string{"password": "bad"}); code != 401 {
		t.Fatalf("bad site password: %d", code)
	}
	if code, body := bcall(t, c, "GET", e.ts.URL+"/api/hosts", nil); code != 401 || body["code"] != "auth" {
		t.Fatalf("no site cookie: %d %v", code, body)
	}
	if code, _ := bcall(t, c, "POST", e.ts.URL+"/api/auth/site", map[string]string{"password": "sitepw"}); code != 200 {
		t.Fatalf("site password: %d", code)
	}
	if code, body := bcall(t, c, "GET", e.ts.URL+"/api/auth", nil); code != 200 || body["authenticated"] != true {
		t.Fatalf("auth: %d %v", code, body)
	}
	// An expired site token is refused and forgotten.
	e.srv.authMu.Lock()
	for k := range e.srv.tokens {
		e.srv.tokens[k] = time.Now().Add(-time.Minute)
	}
	e.srv.authMu.Unlock()
	if code, body := bcall(t, c, "GET", e.ts.URL+"/api/hosts", nil); code != 401 || body["code"] != "auth" {
		t.Fatalf("expired site token: %d %v", code, body)
	}
	if len(e.srv.tokens) != 0 {
		t.Fatal("expired token must be dropped")
	}
	if code, body := bcall(t, browser(t), "GET", e.ts.URL+"/api/auth", nil); code != 200 || body["authenticated"] != false {
		t.Fatalf("auth without cookie: %d %v", code, body)
	}
}

func TestBCovCrossOriginAndHeaders(t *testing.T) {
	e := newEnv(t)
	do := func(method, path, origin string, hdr bool) int {
		req, _ := http.NewRequest(method, e.ts.URL+path, nil)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if hdr {
			req.Header.Set("X-Termiyou", "1")
		}
		res, err := e.c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if code := do("GET", "/ws/terminal", "http://evil.example", false); code != 403 {
		t.Fatalf("cross-origin ws: %d", code)
	}
	if code := do("GET", "/ws/guest/terminal", "http://evil.example", false); code != 403 {
		t.Fatalf("cross-origin guest ws: %d", code)
	}
	if code := do("POST", "/api/guest/start", "", false); code != 403 {
		t.Fatalf("guest POST without header: %d", code)
	}
	if !sameOrigin(&http.Request{Host: "a.example", Header: http.Header{"Origin": {"https://a.example"}}}) {
		t.Fatal("same host must pass")
	}
	if sameOrigin(&http.Request{Host: "a.example", Header: http.Header{"Origin": {"https://b.example"}}}) {
		t.Fatal("other host must fail")
	}
	if sameOrigin(&http.Request{Host: "a.example", Header: http.Header{"Origin": {"://bad"}}}) {
		t.Fatal("unparsable origin must fail")
	}
}

func TestBCovVaultWriteFailures(t *testing.T) {
	e, fp := bcovServer(t, nil)
	e.c = e.signup(adminName, bcovKey)
	var h store.Host
	if code := e.do("POST", "/api/hosts", map[string]any{"address": "h1.example"}, &h); code != 201 {
		t.Fatalf("create host: %d", code)
	}
	var h2 store.Host
	e.do("POST", "/api/hosts", map[string]any{"address": "h2.example"}, &h2)

	fp.vaultSave.Store(true)
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/api/hosts", map[string]any{"address": "x"}},
		{"PUT", "/api/hosts/" + h.ID, map[string]any{"address": "y"}},
		{"DELETE", "/api/hosts/" + h.ID, nil},
		{"DELETE", "/api/history", nil},
		{"PUT", "/api/settings", map[string]any{}},
		{"PUT", "/api/workspace", map[string]any{}},
		{"DELETE", "/api/commands", nil},
	} {
		if code := e.do(tc.method, tc.path, tc.body, nil); code != 500 {
			t.Errorf("%s %s with failing storage: %d", tc.method, tc.path, code)
		}
	}
	fp.vaultSave.Store(false)

	fp.vaultLoad.Store(true)
	if code := e.do("POST", "/api/vault/reload", nil, nil); code != 500 {
		t.Errorf("reload with failing storage: %d", code)
	}
	// The version probe only logs a refresh failure.
	e.account(adminName).store.Version()
	if code := e.do("GET", "/api/vault/version", nil, nil); code != 200 {
		t.Errorf("version: %d", code)
	}
	fp.vaultLoad.Store(false)
	if code := e.do("POST", "/api/vault/reload", nil, nil); code != 200 {
		t.Errorf("reload: %d", code)
	}

	// Validation failures from prep functions on update, and unknown ids.
	if code := e.do("PUT", "/api/hosts/"+h2.ID, map[string]any{"address": " "}, nil); code != 400 {
		t.Errorf("update with empty address: %d", code)
	}
	if code := e.do("PUT", "/api/hosts/"+h2.ID, map[string]any{"address": "z.example", "label": "z"}, nil); code != 200 {
		t.Errorf("update second host: %d", code)
	}
	if code := e.do("PUT", "/api/hosts/nope", map[string]any{"address": "z"}, nil); code != 404 {
		t.Errorf("update unknown: %d", code)
	}
	if code := e.do("DELETE", "/api/hosts/nope", nil, nil); code != 404 {
		t.Errorf("delete unknown: %d", code)
	}
	if code := e.do("POST", "/api/vault/import", "garbage", nil); code != 400 {
		t.Errorf("import garbage: %d", code)
	}
	var idn store.Identity
	if code := e.do("POST", "/api/identities", map[string]any{"label": "id", "username": "u"}, &idn); code != 201 {
		t.Errorf("create identity: %d", code)
	}
	var fl map[string]any
	if code := e.do("POST", "/api/forwards/nope/stop", nil, &fl); code != 200 {
		t.Errorf("stop forward: %d", code)
	}
	if code := e.do("DELETE", "/api/forwards/nope", nil, nil); code != 404 {
		t.Errorf("delete unknown forward: %d", code)
	}
}

func TestBCovCleanupRefs(t *testing.T) {
	v := &store.Vault{
		Hosts: []store.Host{
			{Meta: store.Meta{ID: "h1"}, StartupSnippetID: "s1", JumpHostID: "h2"},
			{Meta: store.Meta{ID: "h2"}},
		},
		Forwards: []store.Forward{{HostID: "h2"}, {HostID: "h1"}},
	}
	cleanupRefs(v, "snippets", "s1")
	if v.Hosts[0].StartupSnippetID != "" {
		t.Fatal("snippet reference must be cleared")
	}
	cleanupRefs(v, "hosts", "h2")
	if v.Hosts[0].JumpHostID != "" {
		t.Fatal("jump host reference must be cleared")
	}
	if len(v.Forwards) != 1 || v.Forwards[0].HostID != "h1" {
		t.Fatalf("forwards of the removed host must go: %+v", v.Forwards)
	}
	cleanupRefs(v, "unknown-kind", "x")
}

func TestBCovValidateWorkspace(t *testing.T) {
	ws := store.Workspace{Active: 5}
	if err := validateWorkspace(&ws); err != nil || ws.Tabs == nil || ws.SFTP == nil || ws.Active != 0 {
		t.Fatalf("defaults: %+v %v", ws, err)
	}
	long := strings.Repeat("x", store.MaxWorkspaceStr+1)
	for name, w := range map[string]store.Workspace{
		"tabs":     {Tabs: make([]store.WorkspaceTab, store.MaxWorkspaceTabs+1)},
		"panes":    {SFTP: make([]store.WorkspaceSFTPPane, 3)},
		"tab str":  {Tabs: []store.WorkspaceTab{{Label: long}}},
		"sftp str": {SFTP: []store.WorkspaceSFTPPane{{Path: long}}},
	} {
		w := w
		if err := validateWorkspace(&w); err == nil {
			t.Errorf("%s: must be refused", name)
		}
	}
}

func TestBCovPrepFunctions(t *testing.T) {
	v := &store.Vault{}
	for name, h := range map[string]store.Host{
		"no address": {},
		"bad port":   {Address: "a", Port: 70000},
		"self jump":  {Meta: store.Meta{ID: "x"}, Address: "a", JumpHostID: "x"},
	} {
		h := h
		if err := prepHost(v, &h); err == nil {
			t.Errorf("host %s: must be refused", name)
		}
	}
	h := store.Host{Address: " a "}
	if err := prepHost(v, &h); err != nil || h.Label != "a" || h.Address != "a" {
		t.Fatalf("label default: %+v %v", h, err)
	}
	for name, f := range map[string]store.Forward{
		"type":      {Type: "x"},
		"host":      {Type: "local"},
		"bind port": {Type: "local", HostID: "h"},
		"dest":      {Type: "local", HostID: "h", BindPort: 80},
	} {
		f := f
		if err := prepForward(v, &f); err == nil {
			t.Errorf("forward %s: must be refused", name)
		}
	}
	f := store.Forward{Type: "dynamic", HostID: "h", BindPort: 1080}
	if err := prepForward(v, &f); err != nil || f.Label != "dynamic 1080" {
		t.Fatalf("dynamic forward: %+v %v", f, err)
	}
}
