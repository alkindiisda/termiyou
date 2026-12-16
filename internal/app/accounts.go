package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"termiyou/internal/store"
)

// The same text for an unknown user, a disabled user and a wrong key.
const badLoginMsg = "wrong email or key"

func (s *Server) signupOpen(count int) bool {
	limit := s.maxUsers()
	return !s.live().SignupClosed && (limit <= 0 || count < limit)
}

// sharedMaxUsers is the account limit of an app synced with a whole bucket,
// the same default as a server (TERMIYOU_MAX_USERS).
const sharedMaxUsers = 100

// maxUsers is the account limit in effect. An app synced with a whole bucket
// works like a server on it, so its one-owner limit no longer applies; a key
// limited to one account's folder holds exactly that account.
func (s *Server) maxUsers() int {
	limit := s.live().MaxUsers
	if s.live().AppSync == nil {
		return limit
	}
	if st := s.syncSettings(); st != nil {
		if st.Account != "" {
			return 1
		}
		if limit > 0 && limit < sharedMaxUsers {
			return sharedMaxUsers
		}
	}
	return limit
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	authed := s.authed(r)
	resp := map[string]any{"required": s.live().Password != "", "authenticated": authed}
	if !authed {
		writeJSON(w, 200, resp)
		return
	}
	count := s.index.Count()
	resp["setupRequired"] = count == 0
	resp["signupOpen"] = count > 0 && s.signupOpen(count)
	resp["emailVerify"] = s.emailVerifyEnabled()
	if count == 0 {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		if state, err := store.Inspect(ctx, s.cfg.Provider.Legacy()); err == nil && state != "new" {
			resp["legacyVault"] = true
		}
		cancel()
	}
	a, _ := s.sessionFor(r)
	if a != nil {
		resp["user"] = a.view()
	} else {
		resp["user"] = nil
	}
	resp["capabilities"] = s.capabilities(a)
	writeJSON(w, 200, resp)
}

func (s *Server) handleSignup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email string `json:"email"`
		Key   string `json:"key"`
		Token string `json:"token"` // from /api/auth/signup/verify
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	if !s.signupLim.allow("ip:"+clientIP(r), s.signupIPMax, time.Hour) ||
		!s.signupLim.allow("all", s.signupAllMax, time.Hour) {
		writeErr(w, http.StatusTooManyRequests, "too many sign-ups, try again later")
		return
	}
	s.signupMu.Lock()
	defer s.signupMu.Unlock()
	s.refreshIndex()

	count := s.index.Count()
	first := count == 0
	if st, code, msg, blocked := s.signupBlocked(count); blocked {
		writeCode(w, st, code, msg)
		return
	}
	name := store.NormalizeEmail(req.Email)
	if err := store.ValidateEmail(name); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.emailVerifyEnabled() && !s.checkSignupToken(name, req.Token) {
		writeCode(w, http.StatusForbidden, "verify", "confirm your email address first")
		return
	}
	if req.Key == "" {
		writeErr(w, http.StatusBadRequest, "key required")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	// The first account adopts the single-user vault of older versions. An
	// encrypted legacy vault is opened with the typed key, which therefore
	// need not meet the minimum length; any other key must.
	legacy := "new"
	if first {
		st, err := store.Inspect(ctx, s.cfg.Provider.Legacy())
		if err != nil {
			writeError(w, err)
			return
		}
		legacy = st
	}
	if legacy == "encrypted" {
		if _, err := store.Open(ctx, s.cfg.Provider.Legacy(), req.Key); err != nil {
			writeCode(w, http.StatusUnauthorized, "badkey", "this key does not open the existing vault")
			return
		}
	} else if err := store.ValidateKey(req.Key); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	// A key limited to one account's folder can only hold that account, with
	// the id the bucket owner gave it.
	id := ""
	if st := s.syncSettings(); st != nil && st.Account != "" {
		if name != st.Account {
			writeCode(w, http.StatusForbidden, "folderaccount", "this device syncs the account of "+st.Account+"; sign up with that email")
			return
		}
		id = st.AccountID
	}
	role := store.RoleUser
	if first {
		role = store.RoleAdmin
	}
	u, err := s.index.CreateWithID(id, name, role)
	if err != nil {
		if errors.Is(err, store.ErrUserExists) {
			writeCode(w, http.StatusConflict, "exists", err.Error())
		} else {
			writeError(w, err)
		}
		return
	}
	rollback := func(cause error) {
		_ = s.index.Rollback(u.ID)
		_ = s.cfg.Provider.RemoveUser(ctx, u.Email)
		writeError(w, cause)
	}

	var master, code string
	migrated := false
	if legacy != "new" {
		_, c, ok, err := store.MigrateLegacy(ctx, s.cfg.Provider, u.Email, req.Key, s.cfg.LegacyRecordingsDir, s.recDir(u.Email))
		if err != nil {
			rollback(err)
			return
		}
		if ok {
			master, code, migrated = req.Key, c, true
		}
	}
	if !migrated {
		keys, m, c, err := store.CreateKeys(req.Key)
		if err != nil {
			rollback(err)
			return
		}
		if err := store.SaveKeys(ctx, s.cfg.Provider.Keys(u.Email), keys); err != nil {
			rollback(err)
			return
		}
		master, code = m, c
	}
	s.consumeSignupToken(name)
	tok, a, err := s.startSession(u, master)
	if err != nil {
		writeError(w, err)
		return
	}
	// Write the (still empty) vault now so a new account folder always holds
	// both vault.json and keys.json, instead of only after the first change.
	// Migrated legacy accounts already have vault.json, and rolling back
	// would remove migrated data, so they are skipped.
	if !migrated {
		if err := a.store.Update(func(*store.Vault) error { return nil }); err != nil {
			s.endSession(tok)
			rollback(err)
			return
		}
	}
	s.endPresented(r)
	s.setSessionCookie(w, r, tok)
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok": true, "user": a.view(), "recoveryCode": code, "migrated": migrated,
	})
}

func (s *Server) badLogin(w http.ResponseWriter) {
	time.Sleep(s.failDelay)
	writeCode(w, http.StatusUnauthorized, "badlogin", badLoginMsg)
}

// loadKeys reads the keys file of a user.
func (s *Server) loadKeys(email string) (*store.KeysFile, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	k, err := store.LoadKeys(ctx, s.cfg.Provider.Keys(email))
	if err != nil {
		return nil, fmt.Errorf("load account keys: %w", err)
	}
	return k, nil
}

func (s *Server) saveKeys(email string, k *store.KeysFile) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return store.SaveKeys(ctx, s.cfg.Provider.Keys(email), k)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email string `json:"email"`
		Key   string `json:"key"`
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
	if !known || req.Key == "" {
		s.dummyUnlock(req.Key)
		s.badLogin(w)
		return
	}
	keys, err := s.loadKeys(u.Email)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			// Signup on another instance has not written keys.json yet.
			s.badLogin(w)
			return
		}
		writeError(w, err)
		return
	}
	master, err := keys.UnlockWithKey(req.Key)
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

// handleRecover sets a new key for an account from its recovery code. The old
// key stops working and a new recovery code is returned.
func (s *Server) handleRecover(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email        string `json:"email"`
		RecoveryCode string `json:"recoveryCode"`
		NewKey       string `json:"newKey"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	if err := store.ValidateKey(req.NewKey); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	name := store.NormalizeEmail(req.Email)
	s.refreshIndex()
	u, ok := s.index.ByEmail(name)
	known := ok && !u.Disabled
	// Recovery has its own counters so a locked login does not block it.
	rname := "recover:" + name
	if wait := s.admit(rname, clientIP(r), known); wait > 0 {
		writeThrottled(w, wait)
		return
	}
	if !known {
		s.dummyUnlock(req.RecoveryCode)
		s.badLogin(w)
		return
	}
	s.keysMu.Lock()
	keys, err := s.loadKeys(u.Email)
	if err != nil {
		s.keysMu.Unlock()
		writeError(w, err)
		return
	}
	master, err := keys.UnlockWithRecovery(req.RecoveryCode)
	if err != nil {
		s.keysMu.Unlock()
		if errors.Is(err, store.ErrBadKey) || errors.Is(err, store.ErrBadRecoveryCode) {
			s.dummyUnlock(req.RecoveryCode)
			s.badLogin(w)
		} else {
			writeError(w, err)
		}
		return
	}
	newCode, err := rewrapAndSave(s, u.Email, keys, master, req.NewKey, true)
	s.keysMu.Unlock()
	if err != nil {
		writeError(w, err)
		return
	}
	s.forgive(rname, clientIP(r), known)
	tok, a, err := s.startSession(u, master)
	if err != nil {
		writeError(w, err)
		return
	}
	s.endPresented(r)
	// Recovery answers a lost or stolen key, so no other session survives.
	s.dropOtherSessions(u.ID, tok)
	s.setSessionCookie(w, r, tok)
	writeJSON(w, 200, map[string]any{"ok": true, "user": a.view(), "recoveryCode": newCode})
}

// rewrapAndSave replaces the key wrapper when newKey is not empty and the
// recovery wrapper when rotate is true, then saves keys.json. It returns the
// new recovery code (empty when not rotated). The caller holds keysMu.
func rewrapAndSave(s *Server, email string, keys *store.KeysFile, master, newKey string, rotate bool) (string, error) {
	code := ""
	if newKey != "" {
		if err := keys.RewrapKey(master, newKey); err != nil {
			return "", err
		}
	}
	if rotate {
		c, err := keys.RewrapRecovery(master)
		if err != nil {
			return "", err
		}
		code = c
	}
	if err := s.saveKeys(email, keys); err != nil {
		return "", err
	}
	return code, nil
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		s.endSession(c.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https",
	})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// handleAccountKey changes the login key. The master secret is unchanged, so
// the vault and recordings are not re-encrypted.
func (s *Server) handleAccountKey(w http.ResponseWriter, r *http.Request) {
	a := accountFrom(r)
	var req struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	if err := store.ValidateKey(req.New); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if wait := s.admit("acct:"+a.email, clientIP(r), true); wait > 0 {
		writeThrottled(w, wait)
		return
	}
	s.keysMu.Lock()
	defer s.keysMu.Unlock()
	keys, err := s.loadKeys(a.email)
	if err != nil {
		writeError(w, err)
		return
	}
	master, err := keys.UnlockWithKey(req.Current)
	if err != nil {
		if errors.Is(err, store.ErrBadKey) {
			time.Sleep(s.failDelay)
			writeCode(w, http.StatusUnauthorized, "badkey", "the current key is wrong")
		} else {
			writeError(w, err)
		}
		return
	}
	if _, err := rewrapAndSave(s, a.email, keys, master, req.New, false); err != nil {
		writeError(w, err)
		return
	}
	s.forgive("acct:"+a.email, clientIP(r), true)
	// The key may have been stolen: end every other session of this user.
	if c, err := r.Cookie(sessionCookie); err == nil {
		s.dropOtherSessions(a.id, c.Value)
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// handleAccountRecovery issues a new recovery code. The old code stops working.
func (s *Server) handleAccountRecovery(w http.ResponseWriter, r *http.Request) {
	a := accountFrom(r)
	var req struct {
		Key string `json:"key"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	if wait := s.admit("acct:"+a.email, clientIP(r), true); wait > 0 {
		writeThrottled(w, wait)
		return
	}
	s.keysMu.Lock()
	defer s.keysMu.Unlock()
	keys, err := s.loadKeys(a.email)
	if err != nil {
		writeError(w, err)
		return
	}
	master, err := keys.UnlockWithKey(req.Key)
	if err != nil {
		if errors.Is(err, store.ErrBadKey) {
			time.Sleep(s.failDelay)
			writeCode(w, http.StatusUnauthorized, "badkey", "the key is wrong")
		} else {
			writeError(w, err)
		}
		return
	}
	code, err := rewrapAndSave(s, a.email, keys, master, "", true)
	if err != nil {
		writeError(w, err)
		return
	}
	s.forgive("acct:"+a.email, clientIP(r), true)
	writeJSON(w, 200, map[string]any{"ok": true, "recoveryCode": code})
}
