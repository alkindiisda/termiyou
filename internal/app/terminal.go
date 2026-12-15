package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/crypto/ssh"

	"termiyou/internal/store"
)

// Terminal WebSocket protocol:
//   binary frames  : raw terminal bytes in both directions
//   text frames    : JSON control messages
//     client->server {type:"resize",cols,rows} {type:"hostkey",accept} {type:"password",value,cancel}
//     server->client {type:"status",state,message} {type:"hostkey",hostkey} {type:"password",prompt} {type:"error",message}

type wsConn struct {
	ws *websocket.Conn
	mu sync.Mutex
}

func (c *wsConn) json(v any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.ws.SetWriteDeadline(time.Now().Add(30 * time.Second))
	return c.ws.WriteJSON(v)
}

func (c *wsConn) binary(b []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.ws.SetWriteDeadline(time.Now().Add(30 * time.Second))
	return c.ws.WriteMessage(websocket.BinaryMessage, b)
}

type ctrlMsg struct {
	Type   string `json:"type"`
	Cols   int    `json:"cols"`
	Rows   int    `json:"rows"`
	Accept bool   `json:"accept"`
	Value  string `json:"value"`
	Cancel bool   `json:"cancel"`
}

// wsPrompter asks the browser synchronously; used only before the read loop starts.
type wsPrompter struct {
	c          *wsConn
	cols, rows int
}

func (p *wsPrompter) await(typ string) (*ctrlMsg, error) {
	for {
		mt, data, err := p.c.ws.ReadMessage()
		if err != nil {
			return nil, err
		}
		if mt != websocket.TextMessage {
			continue
		}
		var m ctrlMsg
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		if m.Type == "resize" && m.Cols > 0 && m.Rows > 0 {
			p.cols, p.rows = m.Cols, m.Rows
			continue
		}
		if m.Type == typ {
			return &m, nil
		}
	}
}

func (p *wsPrompter) ConfirmHostKey(hk *HostKeyInfo) bool {
	if p.c.json(map[string]any{"type": "hostkey", "hostkey": hk}) != nil {
		return false
	}
	m, err := p.await("hostkey")
	return err == nil && m.Accept
}

func (p *wsPrompter) Password(prompt string) (string, error) {
	if err := p.c.json(map[string]any{"type": "password", "prompt": prompt}); err != nil {
		return "", err
	}
	m, err := p.await("password")
	if err != nil {
		return "", err
	}
	if m.Cancel {
		return "", errors.New("authentication canceled")
	}
	return m.Value, nil
}

func (s *Server) handleTerminal(w http.ResponseWriter, r *http.Request) {
	ws, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	accountFrom(r).runTerminal(ws, r.URL.Query(), nil)
}

// runTerminal serves one terminal WebSocket. guest is set for sessions opened
// through a share: the host is then fixed by the share and the guest can
// neither confirm host keys nor enter passwords.
func (a *account) runTerminal(ws *websocket.Conn, q url.Values, guest *store.Share) {
	ws.SetReadLimit(1 << 20)
	c := &wsConn{ws: ws}
	cols, _ := strconv.Atoi(q.Get("cols"))
	rows, _ := strconv.Atoi(q.Get("rows"))
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	fail := func(err error) {
		_ = c.json(map[string]any{"type": "error", "message": err.Error()})
	}

	var host store.Host
	var err error
	if guest != nil {
		h, ok := a.hostByID(guest.HostID)
		if !ok {
			fail(errors.New("host not found"))
			return
		}
		host = h
	} else if id := q.Get("host"); id != "" {
		h, ok := a.hostByID(id)
		if !ok {
			fail(errors.New("host not found"))
			return
		}
		host = h
	} else if host, err = parseQuick(q.Get("quick")); err != nil {
		fail(err)
		return
	}

	_ = c.json(map[string]any{"type": "status", "state": "connecting",
		"message": fmt.Sprintf("Connecting to %s…", host.Label)})
	p := &wsPrompter{c: c, cols: cols, rows: rows}
	var dp Prompter = p
	var hist string
	if guest != nil {
		dp = denyPrompter{}
		hist = a.addGuestHistory(host, guest.GuestEmail, "guest")
	} else {
		hist = a.addHistory(host)
	}
	client, err := a.dial(host, dp)
	if err != nil {
		a.setHistory(hist, "failed", err, true)
		if guest != nil {
			// The detail (address, port, jump host) stays in the owner's history.
			fail(errors.New("could not connect to the host"))
		} else {
			fail(err)
		}
		return
	}
	defer client.Close()
	// Closing the account, a revoke or an expiry closes the socket and the
	// SSH client.
	closeFn := func() { ws.Close(); client.Close() }
	if guest != nil {
		defer a.guest.register(guest.ID, closeFn)()
		timer := time.AfterFunc(time.Until(guest.ExpiresAt), closeFn)
		defer timer.Stop()
		if !a.shareActive(guest.ID) {
			a.setHistory(hist, "failed", errors.New("share is no longer valid"), true)
			fail(errors.New("this share is no longer valid"))
			return
		}
	} else {
		defer a.guest.register(ownerConnKey, closeFn)()
	}

	sess, err := client.NewSession()
	if err != nil {
		a.setHistory(hist, "failed", err, true)
		fail(err)
		return
	}
	defer sess.Close()
	modes := ssh.TerminalModes{ssh.ECHO: 1, ssh.TTY_OP_ISPEED: 14400, ssh.TTY_OP_OSPEED: 14400}
	if err := sess.RequestPty("xterm-256color", p.rows, p.cols, modes); err != nil {
		a.setHistory(hist, "failed", err, true)
		fail(err)
		return
	}
	stdin, _ := sess.StdinPipe()
	stdout, _ := sess.StdoutPipe()
	stderr, _ := sess.StderrPipe()
	if err := sess.Shell(); err != nil {
		a.setHistory(hist, "failed", err, true)
		fail(err)
		return
	}
	a.setHistory(hist, "connected", nil, false)
	_ = c.json(map[string]any{"type": "status", "state": "connected"})
	rec := a.startRecordingOpt(hist, host.Label, p.cols, p.rows, guest != nil)

	if script := a.snippetScript(host.StartupSnippetID); script != "" {
		go func() {
			time.Sleep(400 * time.Millisecond)
			_, _ = io.WriteString(stdin, script+"\n")
		}()
	}

	var wg sync.WaitGroup
	pump := func(rd io.Reader) {
		defer wg.Done()
		buf := make([]byte, 32<<10)
		for {
			n, err := rd.Read(buf)
			if n > 0 {
				if rec != nil {
					_, _ = rec.Write(buf[:n])
				}
				if c.binary(buf[:n]) != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}
	wg.Add(2)
	go pump(stdout)
	go pump(stderr)
	pumpsDone := make(chan struct{})
	go func() {
		wg.Wait()
		close(pumpsDone)
		_ = sess.Wait()
		_ = c.json(map[string]any{"type": "status", "state": "closed", "message": "Connection closed"})
		ws.Close()
	}()

loop:
	for {
		mt, data, err := ws.ReadMessage()
		if err != nil {
			break
		}
		switch mt {
		case websocket.BinaryMessage:
			if _, err := stdin.Write(data); err != nil {
				break loop
			}
		case websocket.TextMessage:
			var m ctrlMsg
			if json.Unmarshal(data, &m) != nil {
				continue
			}
			switch m.Type {
			case "resize":
				if m.Cols > 0 && m.Rows > 0 {
					_ = sess.WindowChange(m.Rows, m.Cols)
					if rec != nil {
						rec.Resize(m.Cols, m.Rows)
					}
				}
			case "input":
				_, _ = io.WriteString(stdin, m.Value)
			}
		}
	}
	if rec != nil {
		// Stop the session so the pumps drain, then finalize the recording.
		sess.Close()
		client.Close()
		select {
		case <-pumpsDone:
		case <-time.After(2 * time.Second):
		}
		size, err := rec.Close()
		if err != nil {
			log.Printf("recording %s: %v", hist, err)
		}
		a.uploadRecording(hist)
		a.setRecording(hist, size)
		defer a.pruneRecordings()
	}
	a.setHistory(hist, "closed", nil, true)
}

func (a *account) snippetScript(id string) string {
	script := ""
	a.store.Read(func(v *store.Vault) {
		if sn := findByID(v.Snippets, id); sn != nil {
			script = sn.Script
		}
	})
	return script
}
