package app

import (
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"

	"termiyou/internal/store"
)

type fwdStatus struct {
	State string `json:"state"`
	Error string `json:"error,omitempty"`
	Conns int32  `json:"conns"`
	Since string `json:"since,omitempty"`
}

type runningFwd struct {
	client *ssh.Client
	ln     net.Listener
	conns  atomic.Int32
	since  time.Time
}

type forwardManager struct {
	a       *account
	mu      sync.Mutex
	running map[string]*runningFwd
	errs    map[string]string
	pending map[string]bool
	closed  bool
}

func newForwardManager(a *account) *forwardManager {
	return &forwardManager{a: a, running: map[string]*runningFwd{}, errs: map[string]string{}, pending: map[string]bool{}}
}

// StopAll stops every running forward and refuses new ones. It runs when the
// account is closed.
func (m *forwardManager) StopAll() {
	m.mu.Lock()
	m.closed = true
	all := make([]*runningFwd, 0, len(m.running))
	for _, rf := range m.running {
		all = append(all, rf)
	}
	m.running = map[string]*runningFwd{}
	m.mu.Unlock()
	for _, rf := range all {
		rf.ln.Close()
		rf.client.Close()
	}
}

func (m *forwardManager) Status() map[string]fwdStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]fwdStatus{}
	for id, e := range m.errs {
		out[id] = fwdStatus{State: "error", Error: e}
	}
	for id := range m.pending {
		out[id] = fwdStatus{State: "starting"}
	}
	for id, rf := range m.running {
		out[id] = fwdStatus{State: "running", Conns: rf.conns.Load(), Since: rf.since.Format(time.RFC3339)}
	}
	return out
}

func (m *forwardManager) setErr(id string, err error) {
	m.mu.Lock()
	delete(m.pending, id)
	if err != nil {
		m.errs[id] = err.Error()
	}
	m.mu.Unlock()
}

func (m *forwardManager) Start(f store.Forward, p Prompter) error {
	m.mu.Lock()
	if _, ok := m.running[f.ID]; ok || m.pending[f.ID] {
		m.mu.Unlock()
		return nil
	}
	m.pending[f.ID] = true
	delete(m.errs, f.ID)
	m.mu.Unlock()

	host, ok := m.a.hostByID(f.HostID)
	if !ok {
		err := errors.New("host not found")
		m.setErr(f.ID, err)
		return err
	}
	client, err := m.a.dial(host, p)
	if err != nil {
		m.setErr(f.ID, err)
		return err
	}
	bindHost := f.BindAddress
	if bindHost == "" {
		bindHost = "127.0.0.1"
	}
	bind := net.JoinHostPort(bindHost, strconv.Itoa(f.BindPort))
	var ln net.Listener
	if f.Type == "remote" {
		ln, err = client.Listen("tcp", bind)
	} else {
		ln, err = net.Listen("tcp", bind)
	}
	if err != nil {
		client.Close()
		m.setErr(f.ID, err)
		return err
	}
	rf := &runningFwd{client: client, ln: ln, since: time.Now()}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		ln.Close()
		client.Close()
		return errors.New("account closed")
	}
	delete(m.pending, f.ID)
	m.running[f.ID] = rf
	m.mu.Unlock()

	dest := net.JoinHostPort(f.DestHost, strconv.Itoa(f.DestPort))
	go m.serve(f.Type, rf, dest)
	go func() {
		client.Wait()
		m.stopWith(f.ID, rf, "SSH connection closed")
	}()
	return nil
}

func (m *forwardManager) serve(typ string, rf *runningFwd, dest string) {
	for {
		conn, err := rf.ln.Accept()
		if err != nil {
			return
		}
		rf.conns.Add(1)
		go func() {
			defer rf.conns.Add(-1)
			switch typ {
			case "local":
				rc, err := rf.client.Dial("tcp", dest)
				if err != nil {
					conn.Close()
					return
				}
				pipe(conn, rc)
			case "remote":
				rc, err := net.DialTimeout("tcp", dest, 10*time.Second)
				if err != nil {
					conn.Close()
					return
				}
				pipe(conn, rc)
			case "dynamic":
				socks5(conn, rf.client)
			}
		}()
	}
}

func (m *forwardManager) Stop(id string) {
	m.mu.Lock()
	rf := m.running[id]
	delete(m.running, id)
	delete(m.errs, id)
	m.mu.Unlock()
	if rf != nil {
		rf.ln.Close()
		rf.client.Close()
	}
}

func (m *forwardManager) stopWith(id string, rf *runningFwd, msg string) {
	m.mu.Lock()
	if m.running[id] == rf {
		delete(m.running, id)
		m.errs[id] = msg
	}
	m.mu.Unlock()
	rf.ln.Close()
}

func pipe(a, b net.Conn) {
	defer a.Close()
	defer b.Close()
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(a, b); done <- struct{}{} }()
	go func() { _, _ = io.Copy(b, a); done <- struct{}{} }()
	<-done
}

// socks5 implements a minimal no-auth SOCKS5 CONNECT proxy over the SSH client.
func socks5(conn net.Conn, client *ssh.Client) {
	fail := func(code byte) {
		_, _ = conn.Write([]byte{5, code, 0, 1, 0, 0, 0, 0, 0, 0})
		conn.Close()
	}
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	buf := make([]byte, 262)
	if _, err := io.ReadFull(conn, buf[:2]); err != nil || buf[0] != 5 {
		conn.Close()
		return
	}
	if _, err := io.ReadFull(conn, buf[:int(buf[1])]); err != nil {
		conn.Close()
		return
	}
	if _, err := conn.Write([]byte{5, 0}); err != nil {
		conn.Close()
		return
	}
	if _, err := io.ReadFull(conn, buf[:4]); err != nil {
		conn.Close()
		return
	}
	if buf[1] != 1 {
		fail(7)
		return
	}
	var host string
	switch buf[3] {
	case 1:
		if _, err := io.ReadFull(conn, buf[:4]); err != nil {
			conn.Close()
			return
		}
		host = net.IP(buf[:4]).String()
	case 3:
		if _, err := io.ReadFull(conn, buf[:1]); err != nil {
			conn.Close()
			return
		}
		l := int(buf[0])
		if _, err := io.ReadFull(conn, buf[:l]); err != nil {
			conn.Close()
			return
		}
		host = string(buf[:l])
	case 4:
		if _, err := io.ReadFull(conn, buf[:16]); err != nil {
			conn.Close()
			return
		}
		host = net.IP(buf[:16]).String()
	default:
		fail(8)
		return
	}
	if _, err := io.ReadFull(conn, buf[:2]); err != nil {
		conn.Close()
		return
	}
	port := int(buf[0])<<8 | int(buf[1])
	rc, err := client.Dial("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		fail(5)
		return
	}
	if _, err := conn.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}); err != nil {
		conn.Close()
		rc.Close()
		return
	}
	_ = conn.SetDeadline(time.Time{})
	pipe(conn, rc)
}

func (s *Server) handleForwardStart(w http.ResponseWriter, r *http.Request) {
	a := accountFrom(r)
	if !a.serverAccess() {
		writeErr(w, http.StatusForbidden, serverAccessMsg)
		return
	}
	var req sshReq
	if err := readJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	var f *store.Forward
	a.store.Read(func(v *store.Vault) {
		if p := findByID(v.Forwards, r.PathValue("id")); p != nil {
			c := *p
			f = &c
		}
	})
	if f == nil {
		writeErr(w, 404, "rule not found")
		return
	}
	p := req.prompter()
	if err := a.fwd.Start(*f, p); err != nil {
		if p.hostKey != nil || p.needPassword {
			a.fwd.mu.Lock()
			delete(a.fwd.errs, f.ID)
			a.fwd.mu.Unlock()
		}
		writeSSHErr(w, p, err)
		return
	}
	writeJSON(w, 200, a.fwd.Status())
}
