package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"termiyou/internal/store"
)

// acovTermWS serves a.runTerminal on a test server and returns the client end.
func acovTermWS(t *testing.T, a *account, q url.Values, guest *store.Share) *websocket.Conn {
	t.Helper()
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	done := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		a.runTerminal(ws, q, guest)
	}))
	t.Cleanup(func() {
		ts.CloseClientConnections()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
		ts.Close()
	})
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	return ws
}

// acovTerm answers the prompts of a terminal socket and collects what it says.
type acovTerm struct {
	t         *testing.T
	ws        *websocket.Conn
	acceptKey bool
	pw        string
	cancelPw  bool
	out       strings.Builder
	errMsg    string
	states    []string
	prompts   []string
	closed    bool
}

func newACovTerm(t *testing.T, ws *websocket.Conn) *acovTerm {
	return &acovTerm{t: t, ws: ws, acceptKey: true, pw: "p"}
}

func (x *acovTerm) hasState(s string) bool {
	for _, v := range x.states {
		if v == s {
			return true
		}
	}
	return false
}

// run reads until stop reports true or the socket ends (then it returns false).
func (x *acovTerm) run(stop func() bool) bool {
	x.t.Helper()
	for !stop() {
		x.ws.SetReadDeadline(time.Now().Add(10 * time.Second))
		mt, data, err := x.ws.ReadMessage()
		if err != nil {
			x.closed = true
			return false
		}
		if mt == websocket.BinaryMessage {
			x.out.Write(data)
			continue
		}
		var m map[string]any
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		switch m["type"] {
		case "hostkey":
			x.prompts = append(x.prompts, "hostkey")
			x.ws.WriteJSON(map[string]any{"type": "hostkey", "accept": x.acceptKey})
		case "password":
			x.prompts = append(x.prompts, "password")
			x.ws.WriteJSON(map[string]any{"type": "password", "value": x.pw, "cancel": x.cancelPw})
		case "error":
			x.errMsg, _ = m["message"].(string)
		case "status":
			s, _ := m["state"].(string)
			x.states = append(x.states, s)
		}
	}
	return true
}

func (x *acovTerm) waitOut(s string) {
	x.t.Helper()
	if !x.run(func() bool { return strings.Contains(x.out.String(), s) }) {
		x.t.Fatalf("socket ended before %q (out=%q err=%q)", s, x.out.String(), x.errMsg)
	}
}

func (x *acovTerm) waitEnd() {
	x.t.Helper()
	x.run(func() bool { return false })
}

func acovLastHistory(a *account) store.HistoryEntry {
	var h store.HistoryEntry
	a.store.Read(func(v *store.Vault) {
		if n := len(v.History); n > 0 {
			h = v.History[n-1]
		}
	})
	return h
}

func acovWaitHistory(t *testing.T, a *account, status string) store.HistoryEntry {
	t.Helper()
	var h store.HistoryEntry
	acovWait(t, "history status "+status, func() bool {
		h = acovLastHistory(a)
		return h.Status == status
	})
	return h
}

func TestACovTerminalQuickConnect(t *testing.T) {
	e := newEnv(t)
	a := e.account(adminName)
	q := url.Values{"quick": {"ssh u@" + e.addr}, "cols": {"100"}, "rows": {"30"}}
	ws := acovTermWS(t, a, q, nil)
	x := newACovTerm(t, ws)

	// Messages that carry no answer are ignored while a prompt is open.
	ws.WriteMessage(websocket.BinaryMessage, []byte("ignored"))
	ws.WriteMessage(websocket.TextMessage, []byte("not json"))
	ws.WriteJSON(map[string]any{"type": "resize", "cols": 90, "rows": 20})
	ws.WriteJSON(map[string]any{"type": "unknown"})

	x.waitOut("welcome")
	if len(x.prompts) != 2 || x.prompts[0] != "hostkey" || x.prompts[1] != "password" {
		t.Fatalf("prompts: %v", x.prompts)
	}
	if !x.hasState("connecting") || !x.hasState("connected") {
		t.Fatalf("states: %v", x.states)
	}
	ws.WriteJSON(map[string]any{"type": "input", "value": "typed"})
	x.waitOut("echo:typed")
	ws.WriteJSON(map[string]any{"type": "resize", "cols": 120, "rows": 40})
	ws.WriteJSON(map[string]any{"type": "resize", "cols": 0, "rows": 0})
	ws.WriteJSON(map[string]any{"type": "bogus"})
	ws.WriteMessage(websocket.TextMessage, []byte("not json"))
	ws.WriteMessage(websocket.BinaryMessage, []byte("raw"))
	x.waitOut("echo:raw")
	if h := acovLastHistory(a); h.Status != "connected" || h.Username != "u" || h.Label != "u@127.0.0.1" {
		t.Fatalf("history while open: %+v", h)
	}
	ws.Close()
	if h := acovWaitHistory(t, a, "closed"); h.EndedAt == nil {
		t.Fatalf("history after close: %+v", h)
	}
}

func TestACovTerminalSavedHostStartupSnippet(t *testing.T) {
	e := newEnv(t)
	a := e.account(adminName)
	var sn store.Snippet
	e.do("POST", "/api/snippets", map[string]any{"label": "s", "script": "uptime-now"}, &sn)
	h := acovHost(t, e, e.addr, func(x *store.Host) { x.StartupSnippetID = sn.ID })
	if got := a.snippetScript(sn.ID); got != "uptime-now" {
		t.Fatalf("snippetScript: %q", got)
	}
	if got := a.snippetScript("none"); got != "" {
		t.Fatalf("unknown snippet: %q", got)
	}
	ws := acovTermWS(t, a, url.Values{"host": {h.ID}}, nil)
	x := newACovTerm(t, ws)
	// The startup script is typed into the shell shortly after it starts.
	x.waitOut("echo:uptime-now")
}

func TestACovTerminalErrors(t *testing.T) {
	e := newEnv(t)
	a := e.account(adminName)
	expectErr := func(q url.Values, want string) {
		t.Helper()
		x := newACovTerm(t, acovTermWS(t, a, q, nil))
		x.waitEnd()
		if !strings.Contains(x.errMsg, want) {
			t.Fatalf("%v: error %q, want %q", q, x.errMsg, want)
		}
	}
	expectErr(url.Values{"host": {"ghost"}}, "host not found")
	expectErr(url.Values{"quick": {""}}, "enter user@host to connect")

	// A refused host key ends the session and is recorded as failed.
	x := newACovTerm(t, acovTermWS(t, a, url.Values{"quick": {"u@" + e.addr}}, nil))
	x.acceptKey = false
	x.waitEnd()
	if !strings.Contains(x.errMsg, "was not accepted") {
		t.Fatalf("refused key: %q", x.errMsg)
	}
	if h := acovWaitHistory(t, a, "failed"); !strings.Contains(h.Error, "was not accepted") {
		t.Fatalf("history: %+v", h)
	}

	// Accept the key once so that the next sessions only ask for a password.
	x = newACovTerm(t, acovTermWS(t, a, url.Values{"quick": {"u@" + e.addr}}, nil))
	x.waitOut("welcome")

	// Canceling the password prompt.
	x = newACovTerm(t, acovTermWS(t, a, url.Values{"quick": {"u@" + e.addr}}, nil))
	x.cancelPw = true
	x.waitEnd()
	if !strings.Contains(x.errMsg, "authentication canceled") {
		t.Fatalf("cancel: %q", x.errMsg)
	}

	// Closing the socket at the password prompt ends the session.
	histLen := func() (n int) {
		a.store.Read(func(v *store.Vault) { n = len(v.History) })
		return
	}
	before := histLen()
	ws := acovTermWS(t, a, url.Values{"quick": {"u@" + e.addr}}, nil)
	ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	for {
		_, data, err := ws.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), `"password"`) {
			break
		}
	}
	ws.Close()
	acovWait(t, "failed history after abandoned prompt", func() bool {
		return histLen() == before+1 && acovLastHistory(a).Status == "failed"
	})

	// Closing the socket at the host key prompt of an unknown host.
	e2 := newEnv(t)
	a2 := e2.account(adminName)
	ws = acovTermWS(t, a2, url.Values{"quick": {"u@" + e2.addr}}, nil)
	ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	for {
		_, data, err := ws.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), `"hostkey"`) {
			break
		}
	}
	ws.Close()
	acovWaitHistory(t, a2, "failed")

	// A request that is no WebSocket upgrade is refused.
	st, _, _ := rawReq(t, e.c, "GET", e.ts.URL+"/ws/terminal?host=x", nil, "")
	if st != http.StatusBadRequest {
		t.Fatalf("plain GET on the socket: %d", st)
	}
}

func TestACovTerminalServerRefusals(t *testing.T) {
	for name, o := range map[string]*acovOpts{
		"session": {rejectSession: true},
		"pty":     {rejectPty: true},
		"shell":   {rejectShell: true},
	} {
		t.Run(name, func(t *testing.T) {
			addr := acovStartSSH(t, o)
			e := newEnv(t)
			a := e.account(adminName)
			x := newACovTerm(t, acovTermWS(t, a, url.Values{"quick": {"u@" + addr}}, nil))
			x.waitEnd()
			if x.errMsg == "" {
				t.Fatal("expected an error message")
			}
			if h := acovWaitHistory(t, a, "failed"); h.Error == "" {
				t.Fatalf("history: %+v", h)
			}
		})
	}
}

func TestACovTerminalRemoteExit(t *testing.T) {
	addr := acovStartSSH(t, &acovOpts{shellExit: true})
	e := newEnv(t)
	a := e.account(adminName)
	ws := acovTermWS(t, a, url.Values{"quick": {"u@" + addr}}, nil)
	x := newACovTerm(t, ws)
	x.waitOut("bye")
	// Typing into a shell that has ended must not hang the handler.
	for i := 0; i < 20; i++ {
		if ws.WriteMessage(websocket.BinaryMessage, []byte("late")) != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	x.waitEnd()
	acovWaitHistory(t, a, "closed")
}

func TestACovTerminalGuestGuards(t *testing.T) {
	e := newEnv(t)
	a := e.account(adminName)
	h := acovHost(t, e, e.addr, nil)
	if c, _ := acovPost(t, e, "/api/exec", map[string]any{"hostId": h.ID, "script": "x"}); c != 200 {
		t.Fatalf("trusting the host: %d", c)
	}

	// The shared host was deleted.
	x := newACovTerm(t, acovTermWS(t, a, nil, &store.Share{Meta: store.Meta{ID: "s1"}, HostID: "ghost", ExpiresAt: time.Now().Add(time.Hour)}))
	x.waitEnd()
	if x.errMsg != "host not found" {
		t.Fatalf("missing host: %q", x.errMsg)
	}

	// The share is not (or no longer) active: the connection is closed again.
	x = newACovTerm(t, acovTermWS(t, a, nil, &store.Share{Meta: store.Meta{ID: "s2"}, HostID: h.ID, GuestEmail: "g@example.com", ExpiresAt: time.Now().Add(time.Hour)}))
	x.waitEnd()
	if x.errMsg != "this share is no longer valid" {
		t.Fatalf("inactive share: %q", x.errMsg)
	}
	if hist := acovWaitHistory(t, a, "failed"); hist.Guest != "g@example.com" {
		t.Fatalf("guest history: %+v", hist)
	}

	// A guest session on a host that needs a confirmation fails without details.
	h2 := acovHost(t, e, e.addr, func(x *store.Host) { x.Password = "wrong" })
	x = newACovTerm(t, acovTermWS(t, a, nil, &store.Share{Meta: store.Meta{ID: "s3"}, HostID: h2.ID, ExpiresAt: time.Now().Add(time.Hour)}))
	x.waitEnd()
	if x.errMsg != "could not connect to the host" {
		t.Fatalf("guest connect failure: %q", x.errMsg)
	}
}
