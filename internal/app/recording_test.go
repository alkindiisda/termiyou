package app

import (
	"bytes"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"termiyou/internal/recording"
	"termiyou/internal/store"
)

type renv struct {
	*tenv
	dir    string
	hostID string
}

func newRecEnv(t *testing.T) *renv {
	t.Helper()
	e := newEnv(t)
	u, _ := e.srv.index.ByEmail(adminName)
	recDir := filepath.Join(e.root, "users", u.Email, "recordings")
	host, port, _ := net.SplitHostPort(e.addr)
	p, _ := strconv.Atoi(port)
	var h store.Host
	if c := e.do("POST", "/api/hosts", map[string]any{"label": "rec", "address": host, "port": p, "username": "u", "password": "p"}, &h); c != 201 {
		t.Fatalf("create host: %d", c)
	}
	return &renv{tenv: e, dir: recDir, hostID: h.ID}
}

// session runs one terminal session, types "abc", closes it and returns the history id.
func (e *renv) session(t *testing.T) string {
	t.Helper()
	ws, _, err := e.wsDial(e.c, "/ws/terminal?host="+e.hostID+"&cols=100&rows=30")
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	sent := false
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
		case "hostkey":
			ws.WriteJSON(map[string]any{"type": "hostkey", "accept": true})
		case "error":
			t.Fatalf("terminal error: %v", m["message"])
		case "status":
			if m["state"] == "connected" && !sent {
				sent = true
				ws.WriteJSON(map[string]any{"type": "resize", "cols": 120, "rows": 40})
				ws.WriteMessage(websocket.BinaryMessage, []byte("abc"))
			}
		}
	}
	ws.Close()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var hist []store.HistoryEntry
		e.do("GET", "/api/history", nil, &hist)
		if n := len(hist); n > 0 && hist[n-1].Status == "closed" {
			return hist[n-1].ID
		}
		if time.Now().After(deadline) {
			t.Fatal("session did not close")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (e *renv) entry(id string) store.HistoryEntry {
	var hist []store.HistoryEntry
	e.do("GET", "/api/history", nil, &hist)
	for _, h := range hist {
		if h.ID == id {
			return h
		}
	}
	e.t.Fatalf("history %s missing", id)
	return store.HistoryEntry{}
}

func (e *renv) get(path string) (int, []byte) {
	res, err := e.c.Get(e.ts.URL + path)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	var b bytes.Buffer
	b.ReadFrom(res.Body)
	return res.StatusCode, b.Bytes()
}

func TestSessionRecording(t *testing.T) {
	e := newRecEnv(t)
	id := e.session(t)

	h := e.entry(id)
	if !h.Recorded || h.RecordingBytes <= 0 {
		t.Fatalf("history not marked recorded: %+v", h)
	}
	code, body := e.get("/api/recordings/" + id)
	if code != 200 {
		t.Fatalf("get recording: %d %s", code, body)
	}
	lines := strings.Split(strings.TrimSpace(string(body)), "\n")
	var hdr map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &hdr); err != nil || hdr["version"] != float64(2) || hdr["width"] != float64(100) {
		t.Fatalf("bad header %q: %v", lines[0], err)
	}
	if !strings.Contains(string(body), "welcome") || !strings.Contains(string(body), "echo:abc") {
		t.Fatalf("recording lacks output: %s", body)
	}
	if !strings.Contains(string(body), `"r","120x40"`) {
		t.Fatalf("recording lacks resize event: %s", body)
	}

	// With a vault key the file on disk is not plaintext.
	raw, err := os.ReadFile(filepath.Join(e.dir, id+".cast"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("welcome")) || bytes.Contains(raw, []byte("echo:abc")) {
		t.Fatal("recording is stored in plaintext")
	}

	// The vault does not carry terminal output.
	vdata, _ := os.ReadFile(filepath.Join(filepath.Dir(e.dir), "vault.json"))
	if bytes.Contains(vdata, []byte("echo:abc")) {
		t.Fatal("terminal output leaked into the vault")
	}

	// Path traversal and unknown ids are rejected.
	for _, bad := range []string{"..%2Fvault", "..%5Cvault", "%2e%2e", "zzzz", strings.Repeat("a", 32)} {
		if c, _ := e.get("/api/recordings/" + bad); c < 400 || c >= 500 {
			t.Fatalf("id %q: expected 4xx, got %d", bad, c)
		}
		if c := e.do("DELETE", "/api/recordings/"+bad, nil, nil); c < 400 || c >= 500 {
			t.Fatalf("delete id %q: expected 4xx, got %d", bad, c)
		}
	}

	if c := e.do("DELETE", "/api/recordings/"+id, nil, nil); c != 200 {
		t.Fatalf("delete recording: %d", c)
	}
	if _, err := os.Stat(filepath.Join(e.dir, id+".cast")); !os.IsNotExist(err) {
		t.Fatal("recording file still exists")
	}
	if e.entry(id).Recorded {
		t.Fatal("history still marked recorded")
	}
	if c, _ := e.get("/api/recordings/" + id); c != 404 {
		t.Fatalf("expected 404 after delete, got %d", c)
	}
}

func TestRecordingRemovedWithHistory(t *testing.T) {
	e := newRecEnv(t)
	id := e.session(t)
	path := filepath.Join(e.dir, id+".cast")
	raw, err := os.ReadFile(path)
	if err != nil || bytes.Contains(raw, []byte("echo:abc")) {
		t.Fatalf("recording must exist and be encrypted: %v", err)
	}
	if c := e.do("DELETE", "/api/history/"+id, nil, nil); c != 200 {
		t.Fatalf("delete history: %d", c)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("recording not removed with history entry")
	}

	id2 := e.session(t)
	if c := e.do("DELETE", "/api/history", nil, nil); c != 200 {
		t.Fatalf("clear history: %d", c)
	}
	if _, err := os.Stat(filepath.Join(e.dir, id2+".cast")); !os.IsNotExist(err) {
		t.Fatal("recording not removed when history cleared")
	}
}

func TestRecordingDisabled(t *testing.T) {
	e := newRecEnv(t)
	var st store.Settings
	e.do("GET", "/api/settings", nil, &st)
	if !st.RecordSessions {
		t.Fatal("recording should default to on")
	}
	st.RecordSessions = false
	if c := e.do("PUT", "/api/settings", st, nil); c != 200 {
		t.Fatalf("save settings: %d", c)
	}
	id := e.session(t)
	if e.entry(id).Recorded {
		t.Fatal("session recorded although setting is off")
	}
	if _, err := os.Stat(filepath.Join(e.dir, id+".cast")); !os.IsNotExist(err) {
		t.Fatal("cast file created although setting is off")
	}
}

func TestRecorderSizeCap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.cast")
	r, err := recording.Open(path, "pw", 80, 24, "t", 100)
	if err != nil {
		t.Fatal(err)
	}
	r.Write([]byte("0123456789"))
	r.Write(bytes.Repeat([]byte("x"), 200))
	r.Write([]byte("after cap"))
	if !r.Truncated() {
		t.Fatal("expected truncation")
	}
	if _, err := r.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := recording.ReadFile(path, "pw")
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	if !strings.Contains(s, "0123456789") || !strings.Contains(s, "size limit") || strings.Contains(s, "after cap") {
		t.Fatalf("unexpected cast: %s", s)
	}
}

func TestRecorderEncryptionRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "e.cast")
	r, err := recording.Open(path, "pw", 80, 24, "t", 0)
	if err != nil {
		t.Fatal(err)
	}
	// A multi-byte character split across writes must survive intact.
	euro := []byte("€")
	r.Write([]byte("secret-output "))
	r.Write(euro[:1])
	r.Write(euro[1:])
	if _, err := r.Close(); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if bytes.Contains(raw, []byte("secret-output")) {
		t.Fatal("file is not encrypted")
	}
	got, err := recording.ReadFile(path, "pw")
	if err != nil || !strings.Contains(string(got), "secret-output") || !strings.Contains(string(got), `"€"`) {
		t.Fatalf("round trip failed: %v %q", err, got)
	}
	if _, err := recording.ReadFile(path, "wrong"); err == nil {
		t.Fatal("wrong key must fail")
	}
	if _, err := recording.ReadFile(path, ""); err == nil {
		t.Fatal("missing key must fail")
	}
}
