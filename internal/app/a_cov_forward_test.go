package app

import (
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"termiyou/internal/store"
)

func acovFreePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func acovEcho(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { io.Copy(c, c); c.Close() }()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

// acovPing connects to port, sends "ping" and expects it back.
func acovPing(t *testing.T, port int) {
	t.Helper()
	var c net.Conn
	var err error
	acovWait(t, "forward listener", func() bool {
		c, err = net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		return err == nil
	})
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	c.Write([]byte("ping"))
	b := make([]byte, 4)
	if _, err := io.ReadFull(c, b); err != nil || string(b) != "ping" {
		t.Fatalf("echo through the forward: %q %v", b, err)
	}
}

func acovFwdStatus(e *tenv) map[string]fwdStatus {
	var st map[string]fwdStatus
	e.do("GET", "/api/forwards/status", nil, &st)
	return st
}

func TestACovForwardStartErrors(t *testing.T) {
	e := newEnv(t)
	post := func(id string, body any) (int, map[string]any) {
		var out map[string]any
		c := e.do("POST", "/api/forwards/"+id+"/start", body, &out)
		return c, out
	}
	mk := func(f map[string]any) store.Forward {
		var out store.Forward
		if c := e.do("POST", "/api/forwards", f, &out); c != 201 {
			t.Fatalf("create forward: %d", c)
		}
		return out
	}

	// Unknown rule and bad body.
	if c, _ := post("nope", map[string]any{}); c != 404 {
		t.Fatalf("unknown rule: %d", c)
	}
	st, _, _ := rawReq(t, e.c, "POST", e.ts.URL+"/api/forwards/x/start", strings.NewReader("not json"), "application/json")
	if st != 400 {
		t.Fatalf("bad body: %d", st)
	}

	// The host of the rule is gone.
	f := mk(map[string]any{"type": "local", "hostId": "ghost", "bindPort": acovFreePort(t), "destHost": "127.0.0.1", "destPort": 1})
	if c, out := post(f.ID, map[string]any{}); c != 502 || out["error"] != "host not found" {
		t.Fatalf("missing host: %d %v", c, out)
	}
	if s := acovFwdStatus(e)[f.ID]; s.State != "error" || s.Error != "host not found" {
		t.Fatalf("status: %+v", s)
	}

	// Interactive flow: host key, then password. Prompts leave no error behind.
	h := acovHost(t, e, e.addr, func(x *store.Host) { x.Password = "" })
	port := acovFreePort(t)
	f = mk(map[string]any{"type": "local", "hostId": h.ID, "bindPort": port, "destHost": "127.0.0.1", "destPort": acovEcho(t)})
	c, out := post(f.ID, map[string]any{})
	if c != 409 || out["code"] != "hostkey" {
		t.Fatalf("host key prompt: %d %v", c, out)
	}
	if _, bad := acovFwdStatus(e)[f.ID]; bad {
		t.Fatal("a prompt must not leave an error entry")
	}
	fp := out["hostkey"].(map[string]any)["fingerprint"].(string)
	c, out = post(f.ID, map[string]any{"accept": []string{fp}})
	if c != 401 || out["code"] != "password" {
		t.Fatalf("password prompt: %d %v", c, out)
	}
	if _, bad := acovFwdStatus(e)[f.ID]; bad {
		t.Fatal("a prompt must not leave an error entry")
	}
	// A wrong password is a plain failure that stays in the status.
	if c, _ := post(f.ID, map[string]any{"password": "wrong"}); c != 502 {
		t.Fatalf("wrong password: %d", c)
	}
	if s := acovFwdStatus(e)[f.ID]; s.State != "error" {
		t.Fatalf("status after failure: %+v", s)
	}
	// Right password: runs, and a second start is a no-op.
	if c, _ := post(f.ID, map[string]any{"password": "p"}); c != 200 {
		t.Fatalf("start: %d", c)
	}
	if s := acovFwdStatus(e)[f.ID]; s.State != "running" || s.Since == "" {
		t.Fatalf("status: %+v", s)
	}
	if c, _ := post(f.ID, map[string]any{}); c != 200 {
		t.Fatalf("second start: %d", c)
	}
	acovPing(t, port)
	if c := e.do("POST", "/api/forwards/"+f.ID+"/stop", nil, nil); c != 200 {
		t.Fatalf("stop: %d", c)
	}
	if _, ok := acovFwdStatus(e)[f.ID]; ok {
		t.Fatal("a stopped forward must disappear from the status")
	}

	// The bind port is taken.
	busy, _ := net.Listen("tcp", "127.0.0.1:0")
	defer busy.Close()
	f = mk(map[string]any{"type": "local", "hostId": h.ID, "bindPort": busy.Addr().(*net.TCPAddr).Port,
		"destHost": "127.0.0.1", "destPort": 1})
	if c, _ := post(f.ID, map[string]any{"password": "p"}); c != 502 {
		t.Fatalf("busy port: %d", c)
	}
}

func TestACovForwardTraffic(t *testing.T) {
	e := newEnv(t)
	a := e.account(adminName)
	addr := acovStartSSH(t, nil)
	h := acovHost(t, e, addr, nil)
	p := &acovPrompter{accept: true, pw: "p"}
	echo := acovEcho(t)

	// Local forward: the destination is reached through SSH; a refused
	// destination closes the client connection.
	port := acovFreePort(t)
	f := store.Forward{Meta: store.Meta{ID: "f-local"}, Type: "local", HostID: h.ID, BindPort: port, DestHost: "127.0.0.1", DestPort: echo}
	if err := a.fwd.Start(f, p); err != nil {
		t.Fatal(err)
	}
	acovPing(t, port)
	deadPort := acovFreePort(t)
	port2 := acovFreePort(t)
	f2 := store.Forward{Meta: store.Meta{ID: "f-refused"}, Type: "local", HostID: h.ID, BindPort: port2, BindAddress: "127.0.0.1", DestHost: "127.0.0.1", DestPort: deadPort}
	if err := a.fwd.Start(f2, p); err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port2)))
	if err != nil {
		t.Fatal(err)
	}
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if n, err := c.Read(make([]byte, 1)); n != 0 || err == nil {
		t.Fatalf("connection to a refused destination must close: %d %v", n, err)
	}
	c.Close()

	// Remote forward: the server listens and we connect to the local target.
	rport := acovFreePort(t)
	rf := store.Forward{Meta: store.Meta{ID: "f-remote"}, Type: "remote", HostID: h.ID, BindPort: rport, DestHost: "127.0.0.1", DestPort: echo}
	if err := a.fwd.Start(rf, p); err != nil {
		t.Fatal(err)
	}
	acovPing(t, rport)
	// A remote forward to a closed destination closes the connection.
	rport2 := acovFreePort(t)
	rf2 := store.Forward{Meta: store.Meta{ID: "f-remote-dead"}, Type: "remote", HostID: h.ID, BindPort: rport2, DestHost: "127.0.0.1", DestPort: deadPort}
	if err := a.fwd.Start(rf2, p); err != nil {
		t.Fatal(err)
	}
	acovWait(t, "remote listener", func() bool {
		c, err = net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(rport2)))
		return err == nil
	})
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if n, err := c.Read(make([]byte, 1)); n != 0 || err == nil {
		t.Fatalf("remote forward to a refused destination must close: %d %v", n, err)
	}
	c.Close()
	// The same port cannot be forwarded twice.
	rf3 := rf
	rf3.ID = "f-remote-2"
	if err := a.fwd.Start(rf3, p); err == nil {
		t.Fatal("binding a remote port twice must fail")
	}

	// An SSH connection that drops marks the rule as failed.
	a.fwd.mu.Lock()
	run := a.fwd.running["f-local"]
	a.fwd.mu.Unlock()
	run.client.Close()
	acovWait(t, "closed forward", func() bool {
		s := a.fwd.Status()["f-local"]
		return s.State == "error" && s.Error == "SSH connection closed"
	})

	// Pending rules show as starting and block a second start.
	a.fwd.mu.Lock()
	a.fwd.pending["p1"] = true
	a.fwd.mu.Unlock()
	if s := a.fwd.Status()["p1"]; s.State != "starting" {
		t.Fatalf("pending: %+v", s)
	}
	if err := a.fwd.Start(store.Forward{Meta: store.Meta{ID: "p1"}}, p); err != nil {
		t.Fatalf("a pending start is a no-op: %v", err)
	}

	// After StopAll nothing starts any more and every listener is gone.
	a.fwd.StopAll()
	// The remote listener lives on the SSH server, which closes it once it
	// notices the connection is gone, so wait for that instead of racing it.
	acovWait(t, "listeners closed by StopAll", func() bool {
		c, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(rport)))
		if err == nil {
			c.Close()
		}
		return err != nil
	})
	f4 := store.Forward{Meta: store.Meta{ID: "f-late"}, Type: "local", HostID: h.ID, BindPort: acovFreePort(t), DestHost: "127.0.0.1", DestPort: echo}
	if err := a.fwd.Start(f4, p); err == nil || err.Error() != "account closed" {
		t.Fatalf("start after StopAll: %v", err)
	}
}
