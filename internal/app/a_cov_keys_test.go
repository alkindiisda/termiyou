package app

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"termiyou/internal/store"
)

func TestACovKeyCreateValidation(t *testing.T) {
	e := newEnv(t)
	for name, body := range map[string]map[string]any{
		"empty":      {},
		"garbage":    {"privateKey": "not a key"},
		"needs pass": {},
	} {
		if name == "needs pass" {
			pemStr, err := generateKey("ed25519", 0, "c", "secret")
			if err != nil {
				t.Fatal(err)
			}
			body = map[string]any{"privateKey": pemStr}
		}
		var out map[string]any
		if c := e.do("POST", "/api/keys", body, &out); c != 400 {
			t.Fatalf("%s: expected 400, got %d %v", name, c, out)
		}
		if name == "needs pass" && !strings.Contains(out["error"].(string), "passphrase") {
			t.Fatalf("passphrase hint: %v", out)
		}
		if name == "garbage" && !strings.Contains(out["error"].(string), "invalid private key") {
			t.Fatalf("garbage: %v", out)
		}
	}
}

func TestACovKeyGenerateErrors(t *testing.T) {
	e := newEnv(t)
	st, _, _ := rawReq(t, e.c, "POST", e.ts.URL+"/api/keys/generate", strings.NewReader("{"), "application/json")
	if st != 400 {
		t.Fatalf("bad JSON: %d", st)
	}
	var out map[string]any
	if c := e.do("POST", "/api/keys/generate", map[string]any{"type": "dsa"}, &out); c != 400 {
		t.Fatalf("unsupported type: %d %v", c, out)
	}
	var k store.Key
	if c := e.do("POST", "/api/keys/generate", map[string]any{"type": "ecdsa", "bits": 384}, &k); c != 201 {
		t.Fatalf("ecdsa: %d", c)
	}
	if k.Type != "ecdsa-sha2-nistp384" || k.Label != "ecdsa-sha2-nistp384 key" {
		t.Fatalf("generated key: %+v", k)
	}
}

func TestACovExecAndExport(t *testing.T) {
	o := &acovOpts{}
	addr := acovStartSSH(t, o)
	e := newEnv(t)
	h := acovHost(t, e, addr, nil)

	// Request validation.
	st, _, _ := rawReq(t, e.c, "POST", e.ts.URL+"/api/exec", strings.NewReader("{"), "application/json")
	if st != 400 {
		t.Fatalf("exec bad JSON: %d", st)
	}
	if c, out := acovPost(t, e, "/api/exec", map[string]any{"hostId": h.ID, "script": "  "}); c != 400 {
		t.Fatalf("empty script: %d %v", c, out)
	}
	if c, _ := acovPost(t, e, "/api/exec", map[string]any{"hostId": "ghost", "script": "x"}); c != 404 {
		t.Fatalf("unknown host: %d", c)
	}

	// Exit codes and output.
	c, out := acovPost(t, e, "/api/exec", map[string]any{"hostId": h.ID, "script": "exit 7"})
	if c != 200 || out["exitCode"] != float64(7) || out["output"] != "out:exit 7" {
		t.Fatalf("exit 7: %d %v", c, out)
	}
	// A command that ends without an exit status reports -1 and the reason.
	c, out = acovPost(t, e, "/api/exec", map[string]any{"hostId": h.ID, "script": "noexit"})
	if c != 200 || out["exitCode"] != float64(-1) || !strings.HasPrefix(out["output"].(string), "partial\n") {
		t.Fatalf("noexit: %d %v", c, out)
	}

	// A canceled request stops a command that never ends (exit code -1).
	a := e.account(adminName)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	rec := newACovRecorder()
	output, code, ok := a.runCommand(ctx, h.ID, "hang", sshReq{Password: "p"}, rec)
	if !ok || code != -1 || !strings.Contains(output, context.DeadlineExceeded.Error()) {
		t.Fatalf("hang: %q %d %v", output, code, ok)
	}

	// Authorizing a key on the host.
	var key store.Key
	e.do("POST", "/api/keys/generate", map[string]any{"label": "my key"}, &key)
	c, out = acovPost(t, e, "/api/keys/"+key.ID+"/export", map[string]any{"hostId": h.ID})
	if c != 200 || out["ok"] != true {
		t.Fatalf("export: %d %v", c, out)
	}
	var cmd string
	for _, x := range o.execLog() {
		if strings.Contains(x, "authorized_keys") {
			cmd = x
		}
	}
	if !strings.Contains(cmd, shellQuote(key.PublicKey)) {
		t.Fatalf("export command does not carry the public key: %q", cmd)
	}
	// Failure on the host is reported with its output.
	var bad store.Key
	e.do("POST", "/api/keys/generate", map[string]any{"label": "FAILEXPORT"}, &bad)
	c, out = acovPost(t, e, "/api/keys/"+bad.ID+"/export", map[string]any{"hostId": h.ID})
	if c != 502 || !strings.Contains(out["error"].(string), "export failed: boom") {
		t.Fatalf("failed export: %d %v", c, out)
	}
	if c, _ := acovPost(t, e, "/api/keys/nope/export", map[string]any{"hostId": h.ID}); c != 404 {
		t.Fatalf("unknown key: %d", c)
	}
	st, _, _ = rawReq(t, e.c, "POST", e.ts.URL+"/api/keys/"+key.ID+"/export", strings.NewReader("{"), "application/json")
	if st != 400 {
		t.Fatalf("export bad JSON: %d", st)
	}
}

func TestACovExecSessionRefused(t *testing.T) {
	addr := acovStartSSH(t, &acovOpts{rejectSession: true})
	e := newEnv(t)
	h := acovHost(t, e, addr, nil)
	c, out := acovPost(t, e, "/api/exec", map[string]any{"hostId": h.ID, "script": "x"})
	if c != 502 {
		t.Fatalf("refused session: %d %v", c, out)
	}
}

// acovRecorder is a minimal http.ResponseWriter.
type acovRecorder struct {
	hdr  http.Header
	code int
	body strings.Builder
}

func newACovRecorder() *acovRecorder { return &acovRecorder{hdr: http.Header{}} }

func (r *acovRecorder) Header() http.Header         { return r.hdr }
func (r *acovRecorder) WriteHeader(c int)           { r.code = c }
func (r *acovRecorder) Write(b []byte) (int, error) { return r.body.Write(b) }
