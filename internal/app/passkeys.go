package app

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"termiyou/internal/store"
	"termiyou/internal/webauthn"
)

// Passkey unlock. A passkey is a real WebAuthn credential. The server issues
// a single-use challenge, stores the public key at enrolment and verifies the
// registration and every login assertion (signature, challenge, origin, RP ID
// hash, user presence and verification) before it uses the PRF secret. The PRF
// secret still wraps the master, because a signature alone cannot decrypt the
// vault, so a login needs both a valid signed assertion and the right secret.
// Failures share the key lockout and look the same as a wrong key.
//
// Challenges live in memory. Like sessions they are per instance: a login must
// finish on the instance that issued the challenge.

const (
	pkOptionsPerIP = 30
	pkChallengeTTL = 2 * time.Minute
	pkChallengeCap = 4096

	pkReg   = "reg"
	pkLogin = "login"
)

type pkChallenge struct {
	purpose string
	email   string
	expires time.Time
}

// pkChallenges holds the live single-use challenges.
type pkChallenges struct {
	mu sync.Mutex
	m  map[string]pkChallenge
}

// issue returns a fresh challenge, or false when the store is full.
func (c *pkChallenges) issue(purpose, email string) (string, bool) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", false
	}
	ch := base64.RawURLEncoding.EncodeToString(raw)
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]pkChallenge{}
	}
	if len(c.m) >= pkChallengeCap {
		for k, v := range c.m {
			if now.After(v.expires) {
				delete(c.m, k)
			}
		}
		if len(c.m) >= pkChallengeCap {
			return "", false
		}
	}
	c.m[ch] = pkChallenge{purpose: purpose, email: email, expires: now.Add(pkChallengeTTL)}
	return ch, true
}

// consume removes the challenge and reports whether it was live and issued
// for this purpose and email. It is consumed even when it does not match.
func (c *pkChallenges) consume(ch, purpose, email string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.m[ch]
	if !ok {
		return false
	}
	delete(c.m, ch)
	return time.Now().Before(v.expires) && v.purpose == purpose && v.email == email
}

func (c *pkChallenges) sweep() {
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, v := range c.m {
		if now.After(v.expires) {
			delete(c.m, k)
		}
	}
}

// b64uDecode decodes base64url with or without padding.
func b64uDecode(s string) ([]byte, bool) {
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
	return b, err == nil
}

type passkeyInfo struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
}

// handlePasskeyOptions returns a fresh login challenge and the credential ids
// of an email. The list is empty for unknown users, disabled users and users
// without passkeys, and the challenge is issued in every case.
func (s *Server) handlePasskeyOptions(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email string `json:"email"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	if !s.pkOptions.allow(clientIP(r), pkOptionsPerIP, time.Minute) {
		writeThrottled(w, time.Minute)
		return
	}
	name := store.NormalizeEmail(req.Email)
	chal, ok := s.pkChal.issue(pkLogin, name)
	if !ok {
		writeThrottled(w, time.Minute)
		return
	}
	creds := []map[string]string{}
	s.refreshIndex()
	if u, ok := s.index.ByEmail(name); ok && !u.Disabled {
		if keys, err := s.loadKeys(u.Email); err == nil {
			for _, p := range keys.Passkeys {
				if len(p.PublicKey) > 0 {
					creds = append(creds, map[string]string{"id": p.ID})
				}
			}
		}
	}
	writeJSON(w, 200, map[string]any{"challenge": chal, "credentials": creds})
}

// handlePasskeyRegOptions returns a registration challenge for the signed in
// account, the credentials to exclude and the WebAuthn user.
func (s *Server) handlePasskeyRegOptions(w http.ResponseWriter, r *http.Request) {
	a := accountFrom(r)
	if !s.pkOptions.allow(clientIP(r), pkOptionsPerIP, time.Minute) {
		writeThrottled(w, time.Minute)
		return
	}
	keys, err := s.loadKeys(a.email)
	if err != nil {
		writeError(w, err)
		return
	}
	chal, ok := s.pkChal.issue(pkReg, a.email)
	if !ok {
		writeThrottled(w, time.Minute)
		return
	}
	exclude := []map[string]string{}
	for _, p := range keys.Passkeys {
		if len(p.PublicKey) > 0 {
			exclude = append(exclude, map[string]string{"id": p.ID})
		}
	}
	h := sha256.Sum256([]byte(a.email))
	user := map[string]string{"id": base64.RawURLEncoding.EncodeToString(h[:16]), "name": a.email}
	writeJSON(w, 200, map[string]any{"challenge": chal, "exclude": exclude, "user": user})
}

// handlePasskeyLogin mirrors handleLogin. The assertion is verified before the
// PRF secret is used, and every failure gives the same answer.
func (s *Server) handlePasskeyLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email             string `json:"email"`
		ID                string `json:"id"`
		Secret            string `json:"secret"`
		Challenge         string `json:"challenge"`
		ClientDataJSON    string `json:"clientDataJSON"`
		AuthenticatorData string `json:"authenticatorData"`
		Signature         string `json:"signature"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	name := store.NormalizeEmail(req.Email)
	s.refreshIndex()
	u, ok := s.index.ByEmail(name)
	known := ok && !u.Disabled
	if wait := s.admit(name, clientIP(r), known); wait > 0 {
		writeThrottled(w, wait)
		return
	}
	// The challenge is single use, whatever happens next.
	fresh := s.pkChal.consume(req.Challenge, pkLogin, name)
	fail := func() {
		s.dummyUnlock(req.Secret)
		s.badLogin(w)
	}
	if !known || !fresh || req.Secret == "" || req.ID == "" {
		fail()
		return
	}
	keys, err := s.loadKeys(u.Email)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			fail()
			return
		}
		writeError(w, err)
		return
	}
	pk, ok := keys.Passkey(req.ID)
	if !ok {
		fail()
		return
	}
	idRaw, ok1 := b64uDecode(req.ID)
	cd, ok2 := b64uDecode(req.ClientDataJSON)
	ad, ok3 := b64uDecode(req.AuthenticatorData)
	sig, ok4 := b64uDecode(req.Signature)
	if !ok1 || !ok2 || !ok3 || !ok4 {
		fail()
		return
	}
	cred := &webauthn.Credential{ID: idRaw, PublicKey: pk.PublicKey, Alg: pk.Alg, RPID: pk.RPID, Origin: pk.Origin}
	if err := webauthn.VerifyAssertion(cred, cd, ad, sig, req.Challenge); err != nil {
		fail()
		return
	}
	master, err := keys.UnlockWithPasskey(req.ID, req.Secret)
	if err != nil {
		if errors.Is(err, store.ErrBadKey) {
			s.badLogin(w)
		} else {
			writeError(w, err)
		}
		return
	}
	s.forgive(name, clientIP(r), known)
	tok, a, err := s.startSession(u, master)
	if err != nil {
		if errors.Is(err, errAccountGone) {
			s.badLogin(w)
		} else {
			writeError(w, err)
		}
		return
	}
	s.endPresented(r)
	s.setSessionCookie(w, r, tok)
	writeJSON(w, 200, map[string]any{"ok": true, "user": a.view()})
}

func (s *Server) handlePasskeyList(w http.ResponseWriter, r *http.Request) {
	a := accountFrom(r)
	keys, err := s.loadKeys(a.email)
	if err != nil {
		writeError(w, err)
		return
	}
	out := []passkeyInfo{}
	for _, p := range keys.Passkeys {
		out = append(out, passkeyInfo{ID: p.ID, Name: p.Name, CreatedAt: p.CreatedAt})
	}
	writeJSON(w, 200, map[string]any{"passkeys": out})
}

// handlePasskeyAdd enrolls a passkey. The current key confirms it and the
// registration response is verified.
func (s *Server) handlePasskeyAdd(w http.ResponseWriter, r *http.Request) {
	a := accountFrom(r)
	var req struct {
		Key               string `json:"key"`
		ID                string `json:"id"`
		Name              string `json:"name"`
		Secret            string `json:"secret"`
		Challenge         string `json:"challenge"`
		ClientDataJSON    string `json:"clientDataJSON"`
		AttestationObject string `json:"attestationObject"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	if wait := s.admit("acct:"+a.email, clientIP(r), true); wait > 0 {
		writeThrottled(w, wait)
		return
	}
	// Verify the key (slow scrypt, failure sleep) without holding keysMu.
	cur, err := s.loadKeys(a.email)
	if err != nil {
		writeError(w, err)
		return
	}
	master, err := cur.UnlockWithKey(req.Key)
	if err != nil {
		if errors.Is(err, store.ErrBadKey) {
			time.Sleep(s.failDelay)
			writeCode(w, http.StatusUnauthorized, "badkey", "the key is wrong")
		} else {
			writeError(w, err)
		}
		return
	}
	// The challenge is single use, whatever happens next.
	fresh := s.pkChal.consume(req.Challenge, pkReg, a.email)
	idRaw, ok1 := b64uDecode(req.ID)
	cd, ok2 := b64uDecode(req.ClientDataJSON)
	att, ok3 := b64uDecode(req.AttestationObject)
	if !fresh || !ok1 || !ok2 || !ok3 {
		writeErr(w, http.StatusBadRequest, "invalid passkey data")
		return
	}
	cred, err := webauthn.ParseRegistration(cd, att, req.Challenge, idRaw)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid passkey data")
		return
	}
	pk := store.PasskeyKey{PublicKey: cred.PublicKey, Alg: cred.Alg, RPID: cred.RPID, Origin: cred.Origin}
	// The master never changes on key change or recovery, so re-load under
	// the lock to add the wrapper to the latest keys file.
	s.keysMu.Lock()
	defer s.keysMu.Unlock()
	keys, err := s.loadKeys(a.email)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := keys.AddPasskey(master, req.ID, req.Name, req.Secret, pk); err != nil {
		switch {
		case errors.Is(err, store.ErrBadPasskey):
			writeErr(w, http.StatusBadRequest, "invalid passkey data")
		case errors.Is(err, store.ErrTooManyPasskeys):
			writeErr(w, http.StatusBadRequest, "too many passkeys, remove one first")
		default:
			writeError(w, err)
		}
		return
	}
	if err := s.saveKeys(a.email, keys); err != nil {
		writeError(w, err)
		return
	}
	s.forgive("acct:"+a.email, clientIP(r), true)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handlePasskeyDelete(w http.ResponseWriter, r *http.Request) {
	a := accountFrom(r)
	s.keysMu.Lock()
	defer s.keysMu.Unlock()
	keys, err := s.loadKeys(a.email)
	if err != nil {
		writeError(w, err)
		return
	}
	if !keys.RemovePasskey(r.PathValue("id")) {
		writeErr(w, http.StatusNotFound, "passkey not found")
		return
	}
	if err := s.saveKeys(a.email, keys); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
