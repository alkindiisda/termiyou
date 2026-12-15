package app

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/pem"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"termiyou/internal/store"
)

// prepKey validates the private key and derives public key, type and fingerprint.
func prepKey(v *store.Vault, k *store.Key) error {
	k.PrivateKey = strings.TrimSpace(k.PrivateKey)
	if k.PrivateKey == "" {
		return badRequest("private key is required")
	}
	k.PrivateKey += "\n"
	signer, err := parseSigner(k.PrivateKey, k.Passphrase)
	if err != nil {
		var pm *ssh.PassphraseMissingError
		if errors.As(err, &pm) {
			return badRequest("this key is encrypted: enter its passphrase")
		}
		return badRequest("invalid private key: " + err.Error())
	}
	pub := signer.PublicKey()
	k.Type = pub.Type()
	k.Fingerprint = ssh.FingerprintSHA256(pub)
	auth := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))
	if k.Label != "" {
		auth += " " + strings.ReplaceAll(k.Label, " ", "-")
	}
	k.PublicKey = auth
	if k.Label == "" {
		k.Label = k.Type + " key"
	}
	return nil
}

func generateKey(typ string, bits int, comment, passphrase string) (string, error) {
	var priv crypto.PrivateKey
	var err error
	switch typ {
	case "", "ed25519":
		_, priv, err = ed25519.GenerateKey(rand.Reader)
	case "rsa":
		if bits == 0 {
			bits = 3072
		}
		if bits < 2048 || bits > 8192 {
			return "", badRequest("RSA key size must be 2048-8192")
		}
		priv, err = rsa.GenerateKey(rand.Reader, bits)
	case "ecdsa":
		var curve elliptic.Curve
		switch bits {
		case 0, 256:
			curve = elliptic.P256()
		case 384:
			curve = elliptic.P384()
		case 521:
			curve = elliptic.P521()
		default:
			return "", badRequest("ECDSA size must be 256, 384 or 521")
		}
		priv, err = ecdsa.GenerateKey(curve, rand.Reader)
	default:
		return "", badRequest("unsupported key type")
	}
	if err != nil {
		return "", err
	}
	var block *pem.Block
	if passphrase != "" {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(priv, comment, []byte(passphrase))
	} else {
		block, err = ssh.MarshalPrivateKey(priv, comment)
	}
	if err != nil {
		return "", err
	}
	return string(pem.EncodeToMemory(block)), nil
}

func (s *Server) handleKeyGenerate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Label      string `json:"label"`
		Type       string `json:"type"`
		Bits       int    `json:"bits"`
		Passphrase string `json:"passphrase"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	pemStr, err := generateKey(req.Type, req.Bits, req.Label, req.Passphrase)
	if err != nil {
		writeError(w, err)
		return
	}
	now := time.Now().UTC()
	k := store.Key{Meta: store.Meta{ID: store.NewID(), CreatedAt: now, UpdatedAt: now},
		Label: req.Label, PrivateKey: pemStr, Passphrase: req.Passphrase}
	err = accountFrom(r).store.Update(func(v *store.Vault) error {
		if err := prepKey(v, &k); err != nil {
			return err
		}
		v.Keys = append(v.Keys, k)
		return nil
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 201, k)
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// runCommand executes cmd on the host and returns combined output and exit code.
func (a *account) runCommand(ctx context.Context, hostID string, cmd string, req sshReq, w http.ResponseWriter) (string, int, bool) {
	h, ok := a.hostByID(hostID)
	if !ok {
		writeErr(w, 404, "host not found")
		return "", 0, false
	}
	p := req.prompter()
	client, err := a.dial(h, p)
	if err != nil {
		writeSSHErr(w, p, err)
		return "", 0, false
	}
	defer client.Close()
	sess, err := client.NewSession()
	if err != nil {
		writeErr(w, 502, err.Error())
		return "", 0, false
	}
	defer sess.Close()
	var out limitedBuffer
	out.max = 1 << 20
	sess.Stdout = &out
	sess.Stderr = &out
	done := make(chan error, 1)
	go func() { done <- sess.Run(cmd) }()
	code := 0
	select {
	case err = <-done:
	case <-ctx.Done():
		err = ctx.Err()
		client.Close()
	}
	if err != nil {
		var ee *ssh.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitStatus()
		} else {
			code = -1
			out.WriteString("\n" + err.Error())
		}
	}
	return out.String(), code, true
}

// limitedBuffer keeps at most max bytes. Stdout and Stderr of an SSH session
// are copied by two goroutines into the same buffer, so it has a lock. It does
// not embed bytes.Buffer, because io.Copy would then use Buffer.ReadFrom, which
// bypasses the limit and races with the other copy.
type limitedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if room := b.max - b.buf.Len(); room > 0 {
		if len(p) > room {
			b.buf.Write(p[:room])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *limitedBuffer) WriteString(s string) (int, error) { return b.Write([]byte(s)) }

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (s *Server) handleKeyExport(w http.ResponseWriter, r *http.Request) {
	var req struct {
		HostID string `json:"hostId"`
		sshReq
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	a := accountFrom(r)
	pub := ""
	a.store.Read(func(v *store.Vault) {
		if k := findByID(v.Keys, r.PathValue("id")); k != nil {
			pub = k.PublicKey
		}
	})
	if pub == "" {
		writeErr(w, 404, "key not found")
		return
	}
	q := shellQuote(pub)
	cmd := "umask 077; mkdir -p ~/.ssh && touch ~/.ssh/authorized_keys && " +
		"(grep -qxF " + q + " ~/.ssh/authorized_keys || echo " + q + " >> ~/.ssh/authorized_keys)"
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	out, code, ok := a.runCommand(ctx, req.HostID, cmd, req.sshReq, w)
	if !ok {
		return
	}
	if code != 0 {
		writeErr(w, 502, "export failed: "+strings.TrimSpace(out))
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleExec(w http.ResponseWriter, r *http.Request) {
	var req struct {
		HostID string `json:"hostId"`
		Script string `json:"script"`
		sshReq
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	if strings.TrimSpace(req.Script) == "" {
		writeErr(w, 400, "script is empty")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	out, code, ok := accountFrom(r).runCommand(ctx, req.HostID, req.Script, req.sshReq, w)
	if !ok {
		return
	}
	writeJSON(w, 200, map[string]any{"output": out, "exitCode": code})
}
