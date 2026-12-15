package app

import (
	"errors"
	"io"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"termiyou/internal/store"
)

// socksExchange runs socks5 on one end of a pipe, sends in from the other end
// and returns everything the proxy writes back until it closes the connection.
func socksExchange(t *testing.T, client *ssh.Client, in []byte) []byte {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	done := make(chan struct{})
	go func() {
		srv, err := ln.Accept()
		if err != nil {
			close(done)
			return
		}
		socks5(srv, client)
		close(done)
	}()
	cli, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	cli.Write(in)
	// Half-close so a truncated request ends instead of waiting for more bytes.
	cli.(*net.TCPConn).CloseWrite()
	cli.SetReadDeadline(time.Now().Add(5 * time.Second))
	out, _ := io.ReadAll(cli)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("socks5 did not return")
	}
	return out
}

func TestSocks5Handshake(t *testing.T) {
	greet := []byte{5, 1, 0}

	// Not SOCKS5.
	if out := socksExchange(t, nil, []byte{4, 1}); len(out) != 0 {
		t.Fatalf("wrong version: %v", out)
	}
	// Truncated greeting and request.
	if out := socksExchange(t, nil, []byte{5, 3, 0}); len(out) != 0 {
		t.Fatalf("truncated methods: %v", out)
	}
	if out := socksExchange(t, nil, greet); len(out) != 2 || out[1] != 0 {
		t.Fatalf("greeting reply: %v", out)
	}
	// Only CONNECT is supported.
	req := append(append([]byte{}, greet...), 5, 2, 0, 1)
	if out := socksExchange(t, nil, req); len(out) != 12 || out[3] != 7 {
		t.Fatalf("bind must be refused with 7: %v", out)
	}
	// Unknown address type.
	req = append(append([]byte{}, greet...), 5, 1, 0, 9)
	if out := socksExchange(t, nil, req); len(out) != 12 || out[3] != 8 {
		t.Fatalf("unknown address type must be refused with 8: %v", out)
	}
	// Truncated addresses of each type.
	for _, atyp := range []byte{1, 3, 4} {
		req = append(append([]byte{}, greet...), 5, 1, 0, atyp)
		socksExchange(t, nil, req)
	}
	req = append(append([]byte{}, greet...), 5, 1, 0, 3, 200)
	socksExchange(t, nil, req)
	req = append(append([]byte{}, greet...), 5, 1, 0, 1, 127, 0, 0, 1)
	socksExchange(t, nil, req) // no port
}

func TestSocks5DialFailure(t *testing.T) {
	addr := startSSHServer(t)
	client, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{
		User: "u", Auth: []ssh.AuthMethod{ssh.Password("p")},
		HostKeyCallback: trustTestServer, Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	greet := []byte{5, 1, 0, 5, 1, 0}
	ipv4 := append(append([]byte{}, greet...), 1, 127, 0, 0, 1, 0, 80)
	domain := append(append([]byte{}, greet...), 3, 9, 'l', 'o', 'c', 'a', 'l', 'h', 'o', 's', 't', 0, 80)
	ipv6 := append(append([]byte{}, greet...), 4, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0, 80)
	for name, in := range map[string][]byte{"ipv4": ipv4, "domain": domain, "ipv6": ipv6} {
		out := socksExchange(t, client, in)
		// The test SSH server does not open direct-tcpip channels, so the proxy
		// answers "general failure"/"host unreachable" after the greeting.
		if len(out) != 12 || out[3] != 5 {
			t.Fatalf("%s: expected a refusal reply, got %v", name, out)
		}
	}
}

func TestPasskeyChallengeSweep(t *testing.T) {
	c := &pkChallenges{m: map[string]pkChallenge{
		"old":  {expires: time.Now().Add(-time.Minute)},
		"live": {expires: time.Now().Add(time.Minute)},
	}}
	c.sweep()
	if _, ok := c.m["old"]; ok {
		t.Fatal("expired challenge must be dropped")
	}
	if _, ok := c.m["live"]; !ok {
		t.Fatal("live challenge must stay")
	}
}

func TestSmallHelpers(t *testing.T) {
	if got := (&httpError{code: 418, msg: "teapot"}).Error(); got != "teapot" {
		t.Fatalf("httpError: %q", got)
	}
	var dp denyPrompter
	if dp.ConfirmHostKey(nil) {
		t.Fatal("guests never confirm host keys")
	}
	if pw, err := dp.Password("x"); err == nil || pw != "" {
		t.Fatalf("guests never give passwords: %q %v", pw, err)
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "203.0.113.9:5555"
	if got := clientIP(r); got != "203.0.113.9" {
		t.Fatalf("clientIP: %s", got)
	}
	r.RemoteAddr = "no-port"
	if got := clientIP(r); got != "no-port" {
		t.Fatalf("clientIP without a port: %s", got)
	}
	var v struct{ A int }
	if err := readJSON(httptest.NewRequest("POST", "/", strings.NewReader("{bad")), &v); err == nil {
		t.Fatal("invalid JSON must be refused")
	}
	if err := readJSON(httptest.NewRequest("POST", "/", strings.NewReader(`{"A":2}`)), &v); err != nil || v.A != 2 {
		t.Fatalf("readJSON: %v %+v", err, v)
	}
	w := httptest.NewRecorder()
	adminErr(w, store.ErrUserNotFound)
	if w.Code != 404 {
		t.Fatalf("adminErr not found: %d", w.Code)
	}
	w = httptest.NewRecorder()
	adminErr(w, errors.New("boom"))
	if w.Code != 400 {
		t.Fatalf("adminErr: %d", w.Code)
	}
}

func TestAdminEnableErrors(t *testing.T) {
	e := newEnv(t)
	bob, _ := e.signupCode("bob", bobKey)
	if c := e.do("POST", "/api/admin/users/nosuchid/enable", map[string]string{}, nil); c != 404 {
		t.Fatalf("enable unknown: %d", c)
	}
	if c := e.do("POST", "/api/admin/users/nosuchid/disable", map[string]string{}, nil); c != 404 {
		t.Fatalf("disable unknown: %d", c)
	}
	if c := e.doAs(bob, "POST", "/api/admin/users/nosuchid/enable", map[string]string{}, nil); c != 403 {
		t.Fatalf("non-admin enable: %d", c)
	}
}

func TestForwardManagerStop(t *testing.T) {
	addr := startSSHServer(t)
	dial := func() *ssh.Client {
		c, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{
			User: "u", Auth: []ssh.AuthMethod{ssh.Password("p")},
			HostKeyCallback: trustTestServer, Timeout: 5 * time.Second,
		})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	listen := func() net.Listener {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		return ln
	}
	m := &forwardManager{running: map[string]*runningFwd{}, errs: map[string]string{}}
	rf := &runningFwd{ln: listen(), client: dial()}
	defer rf.client.Close()
	m.running["a"] = rf
	m.stopWith("a", rf, "lost connection")
	if _, ok := m.running["a"]; ok || m.errs["a"] != "lost connection" {
		t.Fatalf("stopWith: running=%v errs=%v", m.running, m.errs)
	}
	// A stale reference does not clobber a newer forward with the same id.
	newer := &runningFwd{ln: listen(), client: dial()}
	defer newer.client.Close()
	m.running["b"] = newer
	m.stopWith("b", &runningFwd{ln: listen(), client: nil}, "stale")
	if m.running["b"] != newer || m.errs["b"] != "" {
		t.Fatalf("stale stopWith must not change the running forward")
	}

	m.running["c"] = &runningFwd{ln: listen(), client: dial()}
	m.StopAll()
	if len(m.running) != 0 || !m.closed {
		t.Fatalf("StopAll: %v closed=%v", m.running, m.closed)
	}
}

// trustTestServer accepts the throwaway in-process SSH server used by these tests.
func trustTestServer(string, net.Addr, ssh.PublicKey) error { return nil }
