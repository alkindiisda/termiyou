package app

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"termiyou/internal/store"
)

// acovOpts tunes the in-process SSH server used by the a_cov_* tests.
//
// Users: "u"/"p" password, "k" public key (pubKey), "kb" keyboard-interactive
// (two questions, both answered "p").
type acovOpts struct {
	pubKey        ssh.PublicKey
	noSFTP        bool // the sftp subsystem request is refused
	rejectSession bool // session channels are refused
	rejectPty     bool
	rejectShell   bool
	shellExit     bool // the shell prints "bye" and exits at once
	noDirect      bool // direct-tcpip is refused
	// subsysSeen gets a value when an sftp request arrives; the reply waits for subsysGate.
	subsysSeen chan struct{}
	subsysGate chan struct{}

	mu    sync.Mutex
	execs []string
}

func (o *acovOpts) execLog() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.execs...)
}

func acovStartSSH(t *testing.T, o *acovOpts) string {
	t.Helper()
	if o == nil {
		o = &acovOpts{}
	}
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(priv)
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			if c.User() == "u" && string(pw) == "p" {
				return nil, nil
			}
			return nil, errors.New("denied")
		},
		PublicKeyCallback: func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if o.pubKey != nil && c.User() == "k" && string(key.Marshal()) == string(o.pubKey.Marshal()) {
				return nil, nil
			}
			return nil, errors.New("denied")
		},
		KeyboardInteractiveCallback: func(c ssh.ConnMetadata, ch ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			if c.User() != "kb" {
				return nil, errors.New("denied")
			}
			ans, err := ch("", "", []string{"Code: ", "Pass: "}, []bool{true, false})
			if err != nil || len(ans) != 2 || ans[0] != "p" || ans[1] != "p" {
				return nil, errors.New("denied")
			}
			return nil, nil
		},
	}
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
			go acovServe(c, cfg, o)
		}
	}()
	return ln.Addr().String()
}

func acovServe(c net.Conn, cfg *ssh.ServerConfig, o *acovOpts) {
	sc, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	go acovGlobalReqs(sc, reqs)
	for nc := range chans {
		switch nc.ChannelType() {
		case "session":
			if o.rejectSession {
				nc.Reject(ssh.Prohibited, "no sessions")
				continue
			}
			ch, creqs, err := nc.Accept()
			if err != nil {
				continue
			}
			go acovSession(ch, creqs, o)
		case "direct-tcpip":
			if o.noDirect {
				nc.Reject(ssh.Prohibited, "no")
				continue
			}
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
}

// acovGlobalReqs implements tcpip-forward: it listens on the requested port
// and opens a forwarded-tcpip channel for every accepted connection.
func acovGlobalReqs(sc *ssh.ServerConn, reqs <-chan *ssh.Request) {
	for r := range reqs {
		if r.Type != "tcpip-forward" {
			r.Reply(false, nil)
			continue
		}
		var p struct {
			Addr string
			Port uint32
		}
		_ = ssh.Unmarshal(r.Payload, &p)
		ln, err := net.Listen("tcp", net.JoinHostPort(p.Addr, strconv.Itoa(int(p.Port))))
		if err != nil {
			r.Reply(false, nil)
			continue
		}
		r.Reply(true, nil)
		go func() {
			defer ln.Close()
			go func() { sc.Wait(); ln.Close() }()
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				go func() {
					payload := ssh.Marshal(struct {
						DestAddr string
						DestPort uint32
						OrigAddr string
						OrigPort uint32
					}{p.Addr, p.Port, "127.0.0.1", 1})
					ch, reqs, err := sc.OpenChannel("forwarded-tcpip", payload)
					if err != nil {
						conn.Close()
						return
					}
					go ssh.DiscardRequests(reqs)
					go func() { io.Copy(ch, conn); ch.Close() }()
					go func() { io.Copy(conn, ch); conn.Close() }()
				}()
			}
		}()
	}
}

func acovSession(ch ssh.Channel, reqs <-chan *ssh.Request, o *acovOpts) {
	for r := range reqs {
		switch r.Type {
		case "pty-req":
			r.Reply(!o.rejectPty, nil)
		case "window-change", "env":
			r.Reply(true, nil)
		case "shell":
			if o.rejectShell {
				r.Reply(false, nil)
				continue
			}
			r.Reply(true, nil)
			if o.shellExit {
				io.WriteString(ch, "bye")
				ch.SendRequest("exit-status", false, []byte{0, 0, 0, 0})
				ch.Close()
				continue
			}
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
			o.mu.Lock()
			o.execs = append(o.execs, p.Cmd)
			o.mu.Unlock()
			r.Reply(true, nil)
			acovExec(ch, p.Cmd)
		case "subsystem":
			if o.subsysSeen != nil {
				o.subsysSeen <- struct{}{}
				<-o.subsysGate
			}
			if o.noSFTP {
				r.Reply(false, nil)
				continue
			}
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

// acovExec: "exit N" ends with status N, "noexit" closes without a status,
// "hang" never answers, "mkdir..." fails with status 3, anything else echoes.
func acovExec(ch ssh.Channel, cmd string) {
	status := func(n uint32) {
		st := make([]byte, 4)
		binary.BigEndian.PutUint32(st, n)
		ch.SendRequest("exit-status", false, st)
		ch.Close()
	}
	switch {
	case cmd == "hang":
		return
	case cmd == "noexit":
		io.WriteString(ch, "partial")
		ch.Close()
	case strings.HasPrefix(cmd, "exit "):
		n, _ := strconv.Atoi(strings.TrimPrefix(cmd, "exit "))
		io.WriteString(ch, "out:"+cmd)
		status(uint32(n))
	case strings.Contains(cmd, "mkdir -p") && strings.Contains(cmd, "FAILEXPORT"):
		io.WriteString(ch, "boom")
		status(3)
	default:
		io.WriteString(ch, "ran:"+cmd)
		status(0)
	}
}

// acovPrompter answers prompts from fixed values and records them.
type acovPrompter struct {
	accept bool
	pw     string
	pwErr  error
	mu     sync.Mutex
	keys   []HostKeyInfo
	asked  []string
}

func (p *acovPrompter) ConfirmHostKey(hk *HostKeyInfo) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.keys = append(p.keys, *hk)
	return p.accept
}

func (p *acovPrompter) Password(prompt string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked = append(p.asked, prompt)
	return p.pw, p.pwErr
}

// acovWait polls cond until it holds or the deadline passes.
func acovWait(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// acovHost creates a saved host for the admin of e pointing at addr.
func acovHost(t *testing.T, e *tenv, addr string, mod func(*store.Host)) store.Host {
	t.Helper()
	hn, port, _ := net.SplitHostPort(addr)
	p, _ := strconv.Atoi(port)
	h := store.Host{Label: "h-" + port, Address: hn, Port: p, Username: "u", Password: "p"}
	if mod != nil {
		mod(&h)
	}
	var out store.Host
	if c := e.do("POST", "/api/hosts", h, &out); c != 201 {
		t.Fatalf("create host: %d", c)
	}
	return out
}

// acovPost sends a JSON body to the admin API and retries with the offered
// host-key fingerprint when the server asks for confirmation.
func acovPost(t *testing.T, e *tenv, path string, body map[string]any) (int, map[string]any) {
	t.Helper()
	for i := 0; i < 2; i++ {
		var out map[string]any
		c := e.do("POST", path, body, &out)
		if c == 409 && out["code"] == "hostkey" {
			body["accept"] = []string{out["hostkey"].(map[string]any)["fingerprint"].(string)}
			continue
		}
		return c, out
	}
	t.Fatalf("host key was asked twice for %s", path)
	return 0, nil
}
