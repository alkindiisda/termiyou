package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"termiyou/internal/store"
)

// startSSHServer runs a minimal SSH server: password auth (u/p), echo shell,
// exec, sftp subsystem and direct-tcpip forwarding.
func startSSHServer(t *testing.T) string {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(priv)
	cfg := &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
		if c.User() == "u" && string(pw) == "p" {
			return nil, nil
		}
		return nil, io.EOF
	}}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				_, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					switch nc.ChannelType() {
					case "session":
						ch, creqs, _ := nc.Accept()
						go handleSession(ch, creqs)
					case "direct-tcpip":
						var p struct {
							Host  string
							Port  uint32
							OHost string
							OPort uint32
						}
						_ = ssh.Unmarshal(nc.ExtraData(), &p)
						rc, err := net.Dial("tcp", net.JoinHostPort(p.Host, strconv.Itoa(int(p.Port))))
						if err != nil {
							nc.Reject(ssh.ConnectionFailed, err.Error())
							continue
						}
						ch, r2, _ := nc.Accept()
						go ssh.DiscardRequests(r2)
						go func() { io.Copy(ch, rc); ch.Close() }()
						go func() { io.Copy(rc, ch); rc.Close() }()
					default:
						nc.Reject(ssh.UnknownChannelType, "no")
					}
				}
			}()
		}
	}()
	return ln.Addr().String()
}

func handleSession(ch ssh.Channel, reqs <-chan *ssh.Request) {
	for r := range reqs {
		switch r.Type {
		case "pty-req", "window-change", "env":
			r.Reply(true, nil)
		case "shell":
			r.Reply(true, nil)
			go func() {
				io.WriteString(ch, "welcome\r\n")
				buf := make([]byte, 1024)
				for {
					n, err := ch.Read(buf)
					if n > 0 {
						ch.Write([]byte("echo:" + string(buf[:n])))
					}
					if err != nil {
						return
					}
				}
			}()
		case "exec":
			var p struct{ Cmd string }
			_ = ssh.Unmarshal(r.Payload, &p)
			r.Reply(true, nil)
			io.WriteString(ch, "ran:"+p.Cmd)
			st := make([]byte, 4)
			binary.BigEndian.PutUint32(st, 0)
			ch.SendRequest("exit-status", false, st)
			ch.Close()
		case "subsystem":
			r.Reply(true, nil)
			go func() {
				srv, _ := sftp.NewServer(ch)
				srv.Serve()
				ch.Close()
			}()
		default:
			r.Reply(false, nil)
		}
	}
}

type tenv struct {
	t        *testing.T
	srv      *Server
	ts       *httptest.Server
	root     string
	provider *store.FileProvider
	c        *http.Client // signed in as the first (admin) account
	addr     string       // in-process SSH server
}

const adminName = "admin@example.com"

// em turns a short test name such as "bob" into bob@example.com. Strings that
// already hold an @ are kept.
func em(name string) string {
	if strings.Contains(name, "@") {
		return name
	}
	return name + "@example.com"
}

func (e *tenv) doAs(c *http.Client, method, path string, body any, out any) int {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, e.ts.URL+path, rd)
	req.Header.Set("X-Termiyou", "1")
	req.Header.Set("Content-Type", "application/json")
	res, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			e.t.Fatalf("%s %s: decode %q: %v", method, path, data, err)
		}
	}
	return res.StatusCode
}

// do sends a request as the admin account.
func (e *tenv) do(method, path string, body any, out any) int {
	e.t.Helper()
	return e.doAs(e.c, method, path, body, out)
}

// newTestServer starts a server on a fresh data directory without accounts.
func newTestServer(t *testing.T, mod func(*Config)) *tenv {
	t.Helper()
	return newTestServerAt(t, t.TempDir(), mod)
}

func newTestServerAt(t *testing.T, root string, mod func(*Config)) *tenv {
	t.Helper()
	p, err := store.NewFileProvider(root, "")
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{
		Provider:            p,
		RecordingsDir:       func(email string) string { return filepath.Join(root, "users", email, "recordings") },
		LegacyRecordingsDir: filepath.Join(root, "recordings"),
		MaxUsers:            100,
		LocalSFTP:           true, // most tests use the local pane; TestLocalSFTPDisabled covers the default
	}
	if mod != nil {
		mod(&cfg)
	}
	srv, err := New(cfg, fstest.MapFS{
		"index.html":           {Data: []byte("ok")},
		"guest.html":           {Data: []byte("guest page")},
		"sw.js":                {Data: []byte("// sw")},
		"manifest.webmanifest": {Data: []byte("{}")},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.failDelay = 0
	srv.signupIPMax = 1000
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return &tenv{t: t, srv: srv, ts: ts, root: root, provider: p}
}

// signupCode creates an account through the API and returns its signed-in
// client and recovery code.
func (e *tenv) signupCode(name, key string) (*http.Client, string) {
	e.t.Helper()
	c := browser(e.t)
	req := map[string]string{"email": em(name), "key": key}
	if e.srv.emailVerifyEnabled() {
		req["token"] = e.signupToken(c, em(name))
	}
	code, body := bcall(e.t, c, "POST", e.ts.URL+"/api/auth/signup", req)
	if code != 201 {
		e.t.Fatalf("signup %s: %d %v", name, code, body)
	}
	rc, _ := body["recoveryCode"].(string)
	if rc == "" {
		e.t.Fatalf("signup %s: no recovery code in %v", name, body)
	}
	return c, rc
}

func (e *tenv) signup(name, key string) *http.Client {
	e.t.Helper()
	c, _ := e.signupCode(name, key)
	return c
}

// login signs in with a fresh browser and returns it with the status code.
func (e *tenv) login(name, key string) (*http.Client, int, map[string]any) {
	e.t.Helper()
	c := browser(e.t)
	code, body := bcall(e.t, c, "POST", e.ts.URL+"/api/auth/login", map[string]string{"email": em(name), "key": key})
	return c, code, body
}

// account returns the running runtime of a signed-in user.
func (e *tenv) account(name string) *account {
	e.t.Helper()
	u, ok := e.srv.index.ByEmail(em(name))
	if !ok {
		e.t.Fatalf("no user %q", name)
	}
	a := e.srv.runningAccount(u.ID)
	if a == nil {
		e.t.Fatalf("user %q is not signed in", name)
	}
	return a
}

// wsDial opens a WebSocket carrying the cookies of client c.
func (e *tenv) wsDial(c *http.Client, path string) (*websocket.Conn, *http.Response, error) {
	u, _ := url.Parse(e.ts.URL)
	h := http.Header{}
	for _, ck := range c.Jar.Cookies(u) {
		h.Add("Cookie", ck.String())
	}
	return websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(e.ts.URL, "http")+path, h)
}

// reopen opens a second copy of a user's vault from disk. The master secret of
// a migrated account is the key typed at the first sign-up.
func (e *tenv) reopen(name, master string) *store.Store {
	e.t.Helper()
	u, ok := e.srv.index.ByEmail(em(name))
	if !ok {
		e.t.Fatalf("no user %q", name)
	}
	st, err := store.Open(context.Background(), e.provider.Vault(u.Email), master)
	if err != nil {
		e.t.Fatal(err)
	}
	return st
}

// newEnv starts a server with a signed-in admin and an in-process SSH server.
func newEnv(t *testing.T) *tenv {
	t.Helper()
	e := newTestServer(t, nil)
	e.c = e.signup(adminName, unlockKey)
	e.addr = startSSHServer(t)
	return e
}

func TestEndToEnd(t *testing.T) {
	e := newEnv(t)
	host, port, _ := net.SplitHostPort(e.addr)
	p, _ := strconv.Atoi(port)

	// CSRF header is enforced.
	res, _ := http.Post(e.ts.URL+"/api/hosts", "application/json", strings.NewReader(`{}`))
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Fatalf("expected 403 without X-Termiyou, got %d", res.StatusCode)
	}
	// The API needs a session.
	if c := e.doAs(browser(t), "GET", "/api/hosts", nil, nil); c != 401 {
		t.Fatalf("expected 401 without a session, got %d", c)
	}

	var h store.Host
	if c := e.do("POST", "/api/hosts", map[string]any{"label": "test", "address": host, "port": p, "username": "u", "tags": []string{"a", "a", " b "}}, &h); c != 201 {
		t.Fatalf("create host: %d", c)
	}
	if len(h.Tags) != 2 {
		t.Fatalf("tags not normalized: %v", h.Tags)
	}

	// exec: host key prompt -> password prompt -> success.
	var r1 map[string]any
	if c := e.do("POST", "/api/exec", map[string]any{"hostId": h.ID, "script": "hi"}, &r1); c != 409 || r1["code"] != "hostkey" {
		t.Fatalf("expected hostkey 409, got %d %v", c, r1)
	}
	fp := r1["hostkey"].(map[string]any)["fingerprint"].(string)
	var r2 map[string]any
	if c := e.do("POST", "/api/exec", map[string]any{"hostId": h.ID, "script": "hi", "accept": []string{fp}}, &r2); c != 401 || r2["code"] != "password" {
		t.Fatalf("expected password 401, got %d %v", c, r2)
	}
	var r3 map[string]any
	if c := e.do("POST", "/api/exec", map[string]any{"hostId": h.ID, "script": "hi", "password": "p"}, &r3); c != 200 || r3["output"] != "ran:hi" {
		t.Fatalf("exec failed: %d %v", c, r3)
	}
	var known []store.KnownHost
	e.do("GET", "/api/knownhosts", nil, &known)
	if len(known) != 1 || known[0].Fingerprint != fp {
		t.Fatalf("known host not saved: %+v", known)
	}

	// Store the password so later steps are non-interactive.
	h.Password = "p"
	if c := e.do("PUT", "/api/hosts/"+h.ID, h, nil); c != 200 {
		t.Fatalf("update host: %d", c)
	}

	t.Run("terminal", func(t *testing.T) {
		h2 := h
		h2.Password = ""
		var tmp store.Host
		e.do("POST", "/api/hosts", h2, &tmp)
		ws, _, err := e.wsDial(e.c, "/ws/terminal?host="+tmp.ID+"&cols=100&rows=30")
		if err != nil {
			t.Fatal(err)
		}
		defer ws.Close()
		ws.SetReadDeadline(time.Now().Add(10 * time.Second))
		connected := false
		var out strings.Builder
		for !strings.Contains(out.String(), "echo:abc") {
			mt, data, err := ws.ReadMessage()
			if err != nil {
				t.Fatalf("read: %v (out=%q)", err, out.String())
			}
			if mt == websocket.BinaryMessage {
				out.Write(data)
				continue
			}
			var m map[string]any
			json.Unmarshal(data, &m)
			switch m["type"] {
			case "password":
				ws.WriteJSON(map[string]any{"type": "password", "value": "p"})
			case "error":
				t.Fatalf("terminal error: %v", m["message"])
			case "status":
				if m["state"] == "connected" && !connected {
					connected = true
					ws.WriteJSON(map[string]any{"type": "resize", "cols": 120, "rows": 40})
					ws.WriteMessage(websocket.BinaryMessage, []byte("abc"))
				}
			}
		}
		var hist []store.HistoryEntry
		e.do("GET", "/api/history", nil, &hist)
		if len(hist) == 0 {
			t.Fatal("no history recorded")
		}
	})

	t.Run("sftp", func(t *testing.T) {
		remoteDir := t.TempDir()
		localDir := t.TempDir()
		var rs, ls map[string]string
		if c := e.do("POST", "/api/sftp/open", map[string]any{"hostId": h.ID}, &rs); c != 200 {
			t.Fatalf("open remote: %d %v", c, rs)
		}
		if c := e.do("POST", "/api/sftp/open", map[string]any{"hostId": "local"}, &ls); c != 200 {
			t.Fatalf("open local: %d", c)
		}
		// Upload to "remote".
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		fw, _ := mw.CreateFormFile("file", "hello.txt")
		fw.Write([]byte("hello world"))
		mw.Close()
		req, _ := http.NewRequest("POST", e.ts.URL+"/api/sftp/upload?id="+rs["id"]+"&dir="+url.QueryEscape(filepath.ToSlash(remoteDir)), &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("X-Termiyou", "1")
		res, err := e.c.Do(req)
		if err != nil || res.StatusCode != 200 {
			b, _ := io.ReadAll(res.Body)
			t.Fatalf("upload: %v %d %s", err, res.StatusCode, b)
		}
		e.do("POST", "/api/sftp/mkdir", map[string]any{"id": rs["id"], "dir": filepath.ToSlash(remoteDir), "name": "sub"}, nil)

		var list struct {
			Entries []fileEntry `json:"entries"`
		}
		e.do("GET", "/api/sftp/list?id="+rs["id"]+"&path="+url.QueryEscape(filepath.ToSlash(remoteDir)), nil, &list)
		if len(list.Entries) != 2 || !list.Entries[0].IsDir {
			t.Fatalf("unexpected listing: %+v", list.Entries)
		}

		// Transfer remote -> local.
		var tr map[string]string
		e.do("POST", "/api/sftp/transfer", map[string]any{"srcId": rs["id"], "dstId": ls["id"], "dstDir": localDir,
			"paths": []string{filepath.ToSlash(filepath.Join(remoteDir, "hello.txt"))}}, &tr)
		deadline := time.Now().Add(10 * time.Second)
		for {
			var xs []transferView
			e.do("GET", "/api/sftp/transfers", nil, &xs)
			if len(xs) == 1 && xs[0].State != "running" {
				if xs[0].State != "done" || xs[0].Done != 11 {
					t.Fatalf("transfer: %+v", xs[0])
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("transfer timeout")
			}
			time.Sleep(50 * time.Millisecond)
		}
		got, err := os.ReadFile(filepath.Join(localDir, "hello.txt"))
		if err != nil || string(got) != "hello world" {
			t.Fatalf("transferred file: %q %v", got, err)
		}

		var rd map[string]string
		e.do("GET", "/api/sftp/read?id="+ls["id"]+"&path="+url.QueryEscape(filepath.Join(localDir, "hello.txt")), nil, &rd)
		if rd["content"] != "hello world" {
			t.Fatalf("read: %v", rd)
		}
		if c := e.do("POST", "/api/sftp/delete", map[string]any{"id": rs["id"], "paths": []string{filepath.ToSlash(filepath.Join(remoteDir, "sub"))}}, nil); c != 200 {
			t.Fatalf("delete: %d", c)
		}
		if _, err := os.Stat(filepath.Join(remoteDir, "sub")); !os.IsNotExist(err) {
			t.Fatal("dir not deleted")
		}
	})

	t.Run("forward", func(t *testing.T) {
		echo, _ := net.Listen("tcp", "127.0.0.1:0")
		defer echo.Close()
		go func() {
			for {
				c, err := echo.Accept()
				if err != nil {
					return
				}
				go func() { io.Copy(c, c); c.Close() }()
			}
		}()
		free, _ := net.Listen("tcp", "127.0.0.1:0")
		bindPort := free.Addr().(*net.TCPAddr).Port
		free.Close()
		ep := echo.Addr().(*net.TCPAddr).Port
		for _, typ := range []string{"local", "dynamic"} {
			var f store.Forward
			if c := e.do("POST", "/api/forwards", map[string]any{"type": typ, "hostId": h.ID, "bindPort": bindPort, "destHost": "127.0.0.1", "destPort": ep}, &f); c != 201 {
				t.Fatalf("create forward: %d", c)
			}
			if c := e.do("POST", "/api/forwards/"+f.ID+"/start", map[string]any{}, nil); c != 200 {
				t.Fatalf("start forward: %d", c)
			}
			c, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(bindPort)))
			if err != nil {
				t.Fatal(err)
			}
			if typ == "dynamic" {
				c.Write([]byte{5, 1, 0})
				b := make([]byte, 2)
				io.ReadFull(c, b)
				req := []byte{5, 1, 0, 1, 127, 0, 0, 1, byte(ep >> 8), byte(ep)}
				c.Write(req)
				rep := make([]byte, 10)
				io.ReadFull(c, rep)
				if rep[1] != 0 {
					t.Fatalf("socks reply %v", rep)
				}
			}
			c.Write([]byte("ping"))
			b := make([]byte, 4)
			c.SetReadDeadline(time.Now().Add(5 * time.Second))
			if _, err := io.ReadFull(c, b); err != nil || string(b) != "ping" {
				t.Fatalf("%s forward echo: %q %v", typ, b, err)
			}
			c.Close()
			e.do("DELETE", "/api/forwards/"+f.ID, nil, nil)
			time.Sleep(100 * time.Millisecond)
		}
	})

	t.Run("keys", func(t *testing.T) {
		var k store.Key
		if c := e.do("POST", "/api/keys/generate", map[string]any{"label": "my key", "type": "ed25519", "passphrase": "pp"}, &k); c != 201 {
			t.Fatalf("generate: %d", c)
		}
		if !strings.HasPrefix(k.PublicKey, "ssh-ed25519 ") || k.Fingerprint == "" {
			t.Fatalf("bad key: %+v", k)
		}
		var bad map[string]string
		if c := e.do("POST", "/api/keys", map[string]any{"privateKey": k.PrivateKey}, &bad); c != 400 {
			t.Fatalf("expected 400 for missing passphrase, got %d", c)
		}
	})
}

func TestEncryptedVaultOnDisk(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v.json")
	b := &store.FileBackend{Path: path}
	st, _ := store.Open(context.Background(), b, "pw")
	if err := st.Update(func(v *store.Vault) error {
		v.Hosts = append(v.Hosts, store.Host{Label: "topsecret-host"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if bytes.Contains(raw, []byte("topsecret")) {
		t.Fatal("vault stored in plaintext")
	}
	if _, err := store.Open(context.Background(), b, "wrong"); err == nil {
		t.Fatal("expected error with wrong passphrase")
	}
	st2, err := store.Open(context.Background(), b, "pw")
	if err != nil {
		t.Fatal(err)
	}
	st2.Read(func(v *store.Vault) {
		if len(v.Hosts) != 1 || v.Hosts[0].Label != "topsecret-host" {
			t.Fatalf("roundtrip failed: %+v", v.Hosts)
		}
	})
}

func TestWorkspace(t *testing.T) {
	root := t.TempDir()
	// Old vault without workspace or restoreWorkspace still loads with defaults
	// when it is migrated into the first account.
	if err := os.WriteFile(filepath.Join(root, "vault.json"), []byte(`{"version":1,"hosts":[],"settings":{"appTheme":"dark","fontSize":14}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	e := newTestServerAt(t, root, nil)
	e.c = e.signup(adminName, unlockKey)

	var ws store.Workspace
	if c := e.do("GET", "/api/workspace", nil, &ws); c != 200 || ws.Tabs == nil || len(ws.Tabs) != 0 {
		t.Fatalf("empty workspace: %d %+v", c, ws)
	}
	var set store.Settings
	e.do("GET", "/api/settings", nil, &set)
	if !set.RestoreWorkspace {
		t.Fatal("restoreWorkspace should default to true for old vaults")
	}

	in := store.Workspace{
		Tabs:   []store.WorkspaceTab{{HostID: "h1", Label: "one"}, {Quick: "u@example.com", Label: "two"}},
		Active: 1,
		SFTP:   []store.WorkspaceSFTPPane{{HostID: "h1", Path: "/tmp"}},
	}
	if c := e.do("PUT", "/api/workspace", in, nil); c != 200 {
		t.Fatalf("put workspace: %d", c)
	}
	var out store.Workspace
	e.do("GET", "/api/workspace", nil, &out)
	if len(out.Tabs) != 2 || out.Active != 1 || out.Tabs[1].Quick != "u@example.com" || len(out.SFTP) != 1 || out.SFTP[0].Path != "/tmp" {
		t.Fatalf("round trip mismatch: %+v", out)
	}

	// Survives a store reload.
	st2 := e.reopen(adminName, unlockKey)
	st2.Read(func(v *store.Vault) {
		if len(v.Workspace.Tabs) != 2 || v.Workspace.Active != 1 {
			t.Fatalf("not persisted: %+v", v.Workspace)
		}
	})

	// Oversized lists and fields are rejected.
	big := store.Workspace{Tabs: make([]store.WorkspaceTab, store.MaxWorkspaceTabs+1)}
	if c := e.do("PUT", "/api/workspace", big, nil); c != 400 {
		t.Fatalf("expected 400 for too many tabs, got %d", c)
	}
	long := store.Workspace{Tabs: []store.WorkspaceTab{{Label: strings.Repeat("x", store.MaxWorkspaceStr+1)}}}
	if c := e.do("PUT", "/api/workspace", long, nil); c != 400 {
		t.Fatalf("expected 400 for long field, got %d", c)
	}
}

func TestCommands(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "vault.json"), []byte(`{"version":1,"hosts":[],"settings":{"appTheme":"dark","fontSize":14}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	e := newTestServerAt(t, root, nil)
	e.c = e.signup(adminName, unlockKey)

	var list []store.CommandEntry
	if c := e.do("GET", "/api/commands", nil, &list); c != 200 || list == nil || len(list) != 0 {
		t.Fatalf("empty list: %d %+v", c, list)
	}
	var set store.Settings
	e.do("GET", "/api/settings", nil, &set)
	if set.Autocomplete || set.RecordSessions {
		t.Fatal("autocomplete and recording should default to off for existing vaults")
	}

	if c := e.do("POST", "/api/commands", map[string]any{"command": "  ls -la  ", "hostId": "h1"}, nil); c != 200 {
		t.Fatalf("post single: %d", c)
	}
	body := map[string]any{"commands": []map[string]string{{"command": "ls -la", "hostId": "h2"}, {"command": "uptime"}}}
	if c := e.do("POST", "/api/commands", body, &list); c != 200 {
		t.Fatalf("post batch: %d", c)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 deduped commands, got %+v", list)
	}
	for _, c := range list {
		if c.Command == "ls -la" && (c.Count != 2 || c.HostID != "h2") {
			t.Fatalf("count bump failed: %+v", c)
		}
	}

	// Validation.
	if c := e.do("POST", "/api/commands", map[string]any{"command": "   "}, nil); c != 400 {
		t.Fatalf("empty: %d", c)
	}
	if c := e.do("POST", "/api/commands", map[string]any{}, nil); c != 400 {
		t.Fatalf("none: %d", c)
	}
	if c := e.do("POST", "/api/commands", map[string]any{"command": strings.Repeat("x", store.MaxCommandLen+1)}, nil); c != 400 {
		t.Fatalf("oversized: %d", c)
	}
	// An oversized entry in a batch is dropped, the rest is kept.
	mixed := map[string]any{"commands": []map[string]string{{"command": strings.Repeat("x", store.MaxCommandLen+1)}, {"command": "whoami"}}}
	if c := e.do("POST", "/api/commands", mixed, &list); c != 200 {
		t.Fatalf("mixed batch: %d", c)
	}
	if len(list) != 3 {
		t.Fatalf("expected 3 commands after mixed batch, got %+v", list)
	}

	// Persisted across reload.
	st2 := e.reopen(adminName, unlockKey)
	st2.Read(func(v *store.Vault) {
		if len(v.Commands) != 3 {
			t.Fatalf("not persisted: %+v", v.Commands)
		}
	})

	// Cap keeps the most recently used entries.
	for i := 0; i < 6; i++ {
		var cs []map[string]string
		for j := 0; j < 200; j++ {
			cs = append(cs, map[string]string{"command": "cmd-" + itoa(i*200+j)})
		}
		if c := e.do("POST", "/api/commands", map[string]any{"commands": cs}, nil); c != 200 {
			t.Fatalf("bulk post: %d", c)
		}
	}
	e.do("GET", "/api/commands", nil, &list)
	if len(list) != store.MaxCommands {
		t.Fatalf("cap not enforced: %d", len(list))
	}
	seen := map[string]bool{}
	for _, c := range list {
		seen[c.Command] = true
	}
	if !seen["cmd-1199"] || seen["ls -la"] {
		t.Fatal("cap should drop least recently used")
	}

	if c := e.do("DELETE", "/api/commands", nil, nil); c != 200 {
		t.Fatalf("delete: %d", c)
	}
	e.do("GET", "/api/commands", nil, &list)
	if len(list) != 0 {
		t.Fatalf("not cleared: %d", len(list))
	}
}

func TestQuickParse(t *testing.T) {
	h, _ := parseQuick("ssh -p 2222 root@example.com")
	if h.Username != "root" || h.Address != "example.com" || h.Port != 2222 {
		t.Fatalf("%+v", h)
	}
	h, _ = parseQuick("bob@10.0.0.1:2200")
	if h.Username != "bob" || h.Address != "10.0.0.1" || h.Port != 2200 {
		t.Fatalf("%+v", h)
	}
}
