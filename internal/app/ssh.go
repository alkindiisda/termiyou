package app

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"termiyou/internal/store"
)

func itoa(n int) string { return strconv.Itoa(n) }

// HostKeyInfo describes a server key that needs user confirmation.
type HostKeyInfo struct {
	Host           string `json:"host"`
	Label          string `json:"label"`
	KeyType        string `json:"keyType"`
	Fingerprint    string `json:"fingerprint"`
	Changed        bool   `json:"changed"`
	OldFingerprint string `json:"oldFingerprint,omitempty"`
}

// Prompter answers interactive questions raised while connecting.
type Prompter interface {
	ConfirmHostKey(hk *HostKeyInfo) bool
	Password(prompt string) (string, error)
}

// sshReq is embedded in REST requests that open SSH connections. The client
// retries with accepted fingerprints / a password after a 409 or 401 reply.
type sshReq struct {
	Accept   []string `json:"accept"`
	Password string   `json:"password"`
}

func (r sshReq) prompter() *restPrompter {
	return &restPrompter{accept: r.Accept, password: r.Password}
}

// restPrompter answers from values supplied in the request and records what
// was missing so the handler can ask the browser.
type restPrompter struct {
	accept       []string
	password     string
	used         int
	hostKey      *HostKeyInfo
	needPassword bool
	prompt       string
}

func (p *restPrompter) ConfirmHostKey(hk *HostKeyInfo) bool {
	for _, a := range p.accept {
		if a == hk.Fingerprint {
			return true
		}
	}
	p.hostKey = hk
	return false
}

func (p *restPrompter) Password(prompt string) (string, error) {
	if p.password != "" && p.used < 3 {
		p.used++
		return p.password, nil
	}
	if p.password == "" {
		p.needPassword = true
		p.prompt = prompt
	}
	return "", errors.New("password required")
}

func writeSSHErr(w http.ResponseWriter, p *restPrompter, err error) {
	switch {
	case p.hostKey != nil:
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": "host key verification required", "code": "hostkey", "hostkey": p.hostKey,
		})
	case p.needPassword:
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"error": "password required", "code": "password", "prompt": p.prompt,
		})
	default:
		writeErr(w, http.StatusBadGateway, err.Error())
	}
}

type endpoint struct {
	label     string
	addr      string
	user      string
	password  string
	signer    ssh.Signer
	keepAlive int
}

func findByID[T any, PT interface {
	*T
	M() *store.Meta
}](list []T, id string) PT {
	if id == "" {
		return nil
	}
	for i := range list {
		if PT(&list[i]).M().ID == id {
			return PT(&list[i])
		}
	}
	return nil
}

func (a *account) hostByID(id string) (store.Host, bool) {
	var h store.Host
	var ok bool
	a.store.Read(func(v *store.Vault) {
		if p := findByID(v.Hosts, id); p != nil {
			h, ok = *p, true
			h.Tags = append([]string(nil), p.Tags...)
		}
	})
	return h, ok
}

// resolve merges host, group-chain and identity settings into connection parameters.
func (a *account) resolve(h store.Host) (*endpoint, error) {
	ep := &endpoint{label: h.Label}
	var keyErr error
	a.store.Read(func(v *store.Vault) {
		user, pw, keyID, identID, port := h.Username, h.Password, h.KeyID, h.IdentityID, h.Port
		seen := map[string]bool{}
		for gid := h.GroupID; gid != "" && !seen[gid]; {
			seen[gid] = true
			g := findByID(v.Groups, gid)
			if g == nil {
				break
			}
			if identID == "" && user == "" && pw == "" && keyID == "" {
				identID = g.IdentityID
			}
			if user == "" {
				user = g.Username
			}
			if pw == "" {
				pw = g.Password
			}
			if keyID == "" {
				keyID = g.KeyID
			}
			if port == 0 {
				port = g.Port
			}
			gid = g.ParentID
		}
		if id := findByID(v.Identities, identID); id != nil {
			if id.Username != "" {
				user = id.Username
			}
			if id.Password != "" {
				pw = id.Password
			}
			if id.KeyID != "" {
				keyID = id.KeyID
			}
		}
		if keyID != "" {
			k := findByID(v.Keys, keyID)
			if k == nil {
				keyErr = errors.New("the selected SSH key no longer exists")
			} else if signer, err := parseSigner(k.PrivateKey, k.Passphrase); err != nil {
				keyErr = fmt.Errorf("key %q: %w", k.Label, err)
			} else {
				ep.signer = signer
			}
		}
		if port == 0 {
			port = 22
		}
		ep.user, ep.password = user, pw
		ep.addr = net.JoinHostPort(strings.TrimSpace(h.Address), itoa(port))
		ep.keepAlive = h.KeepAlive
		if ep.keepAlive == 0 {
			ep.keepAlive = v.Settings.KeepAlive
		}
	})
	if keyErr != nil {
		return nil, keyErr
	}
	if ep.user == "" {
		return nil, errors.New("username is required")
	}
	return ep, nil
}

func parseSigner(pemData, passphrase string) (ssh.Signer, error) {
	if strings.TrimSpace(pemData) == "" {
		return nil, errors.New("private key is empty")
	}
	if passphrase != "" {
		return ssh.ParsePrivateKeyWithPassphrase([]byte(pemData), []byte(passphrase))
	}
	return ssh.ParsePrivateKey([]byte(pemData))
}

// dial opens an SSH client to h, following jump hosts.
func (a *account) dial(h store.Host, p Prompter) (*ssh.Client, error) {
	return a.dialDepth(h, p, 0)
}

func (a *account) dialDepth(h store.Host, p Prompter, depth int) (*ssh.Client, error) {
	if depth > 5 {
		return nil, errors.New("host chain is too deep (max 5 jumps)")
	}
	if strings.TrimSpace(h.Address) == "" {
		return nil, errors.New("host address is empty")
	}
	ep, err := a.resolve(h)
	if err != nil {
		return nil, err
	}
	cfg := a.clientConfig(ep, p)

	var conn net.Conn
	var jump *ssh.Client
	if h.JumpHostID != "" {
		jh, ok := a.hostByID(h.JumpHostID)
		if !ok {
			return nil, errors.New("jump host not found")
		}
		if jump, err = a.dialDepth(jh, p, depth+1); err != nil {
			return nil, fmt.Errorf("jump host %s: %w", jh.Label, err)
		}
		if conn, err = jump.Dial("tcp", ep.addr); err != nil {
			jump.Close()
			return nil, fmt.Errorf("via %s: %w", jh.Label, err)
		}
	} else if conn, err = net.DialTimeout("tcp", ep.addr, 15*time.Second); err != nil {
		return nil, err
	}

	// Interactive prompts happen during the handshake, so allow time for the user.
	_ = conn.SetDeadline(time.Now().Add(3 * time.Minute))
	c, chans, reqs, err := ssh.NewClientConn(conn, ep.addr, cfg)
	if err != nil {
		conn.Close()
		if jump != nil {
			jump.Close()
		}
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	client := ssh.NewClient(c, chans, reqs)
	if jump != nil {
		go func() { client.Wait(); jump.Close() }()
	}
	if ep.keepAlive > 0 {
		go keepAlive(client, ep.keepAlive)
	}
	return client, nil
}

func (a *account) clientConfig(ep *endpoint, p Prompter) *ssh.ClientConfig {
	tried := false
	getPw := func(prompt string) (string, error) {
		if ep.password != "" && !tried {
			tried = true
			return ep.password, nil
		}
		return p.Password(prompt)
	}
	var methods []ssh.AuthMethod
	if ep.signer != nil {
		methods = append(methods, ssh.PublicKeys(ep.signer))
	}
	methods = append(methods,
		ssh.PasswordCallback(func() (string, error) {
			return getPw(fmt.Sprintf("%s@%s's password:", ep.user, ep.label))
		}),
		ssh.KeyboardInteractive(func(name, instruction string, questions []string, echos []bool) ([]string, error) {
			answers := make([]string, len(questions))
			for i, q := range questions {
				var err error
				if echos[i] {
					answers[i], err = p.Password(q)
				} else {
					answers[i], err = getPw(q)
				}
				if err != nil {
					return nil, err
				}
			}
			return answers, nil
		}),
	)
	return &ssh.ClientConfig{
		User:            ep.user,
		Auth:            methods,
		HostKeyCallback: a.hostKeyCallback(ep.label, p),
		Timeout:         15 * time.Second,
	}
}

func (a *account) hostKeyCallback(label string, p Prompter) ssh.HostKeyCallback {
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		fp := ssh.FingerprintSHA256(key)
		match := false
		old := ""
		a.store.Read(func(v *store.Vault) {
			for _, k := range v.KnownHosts {
				if k.Host != hostname {
					continue
				}
				if k.Fingerprint == fp {
					// An entry flagged Conflict (two devices trusted different
					// keys for this host) is not trusted: ask again.
					if !k.Conflict {
						match = true
					}
				} else if k.KeyType == key.Type() {
					old = k.Fingerprint
				}
			}
		})
		if match {
			return nil
		}
		info := &HostKeyInfo{Host: hostname, Label: label, KeyType: key.Type(), Fingerprint: fp,
			Changed: old != "", OldFingerprint: old}
		if !p.ConfirmHostKey(info) {
			return fmt.Errorf("host key for %s was not accepted", hostname)
		}
		now := time.Now().UTC()
		return a.store.Update(func(v *store.Vault) error {
			kept := v.KnownHosts[:0]
			for _, k := range v.KnownHosts {
				if !(k.Host == hostname && k.KeyType == key.Type()) {
					kept = append(kept, k)
				}
			}
			v.KnownHosts = append(kept, store.KnownHost{
				Meta:        store.Meta{ID: store.NewID(), CreatedAt: now, UpdatedAt: now},
				Host:        hostname,
				KeyType:     key.Type(),
				Fingerprint: fp,
				PublicKey:   strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))),
			})
			return nil
		})
	}
}

func keepAlive(c *ssh.Client, sec int) {
	t := time.NewTicker(time.Duration(sec) * time.Second)
	defer t.Stop()
	done := make(chan struct{})
	go func() { c.Wait(); close(done) }()
	for {
		select {
		case <-done:
			return
		case <-t.C:
			if _, _, err := c.SendRequest("keepalive@openssh.com", true, nil); err != nil {
				c.Close()
				return
			}
		}
	}
}

// parseQuick parses "ssh -p 2222 user@host" / "user@host:port" into a transient host.
func parseQuick(s string) (store.Host, error) {
	f := strings.Fields(strings.TrimSpace(s))
	if len(f) > 0 && f[0] == "ssh" {
		f = f[1:]
	}
	var target, user string
	port := 0
	for i := 0; i < len(f); i++ {
		switch {
		case f[i] == "-p" && i+1 < len(f):
			port, _ = strconv.Atoi(f[i+1])
			i++
		case f[i] == "-l" && i+1 < len(f):
			user = f[i+1]
			i++
		case strings.HasPrefix(f[i], "-"):
		default:
			target = f[i]
		}
	}
	if target == "" {
		return store.Host{}, errors.New("enter user@host to connect")
	}
	if at := strings.LastIndex(target, "@"); at >= 0 {
		user, target = target[:at], target[at+1:]
	}
	host := target
	if hh, pp, err := net.SplitHostPort(target); err == nil {
		host = hh
		port, _ = strconv.Atoi(pp)
	}
	label := host
	if user != "" {
		label = user + "@" + host
	}
	return store.Host{Label: label, Address: host, Port: port, Username: user}, nil
}

// ---- history ----

func (a *account) addHistory(h store.Host) string {
	now := time.Now().UTC()
	e := store.HistoryEntry{
		Meta:   store.Meta{ID: store.NewID(), CreatedAt: now, UpdatedAt: now},
		HostID: h.ID, Label: h.Label, Address: h.Address, Username: h.Username,
		Status: "connecting", StartedAt: now,
	}
	if e.Username == "" {
		if ep, err := a.resolve(h); err == nil {
			e.Username = ep.user
		}
	}
	_ = a.store.Update(func(v *store.Vault) error { v.History = append(v.History, e); return nil })
	return e.ID
}

func (a *account) setHistory(id, status string, err error, ended bool) {
	_ = a.store.Update(func(v *store.Vault) error {
		for i := range v.History {
			if v.History[i].ID != id {
				continue
			}
			v.History[i].Status = status
			v.History[i].UpdatedAt = time.Now().UTC()
			if err != nil {
				v.History[i].Error = err.Error()
			}
			if ended {
				t := time.Now().UTC()
				v.History[i].EndedAt = &t
			}
		}
		return nil
	})
}
