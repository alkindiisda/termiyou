package app

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"strings"
	"time"

	"termiyou/internal/store"
)

// Invites: an app synced with a bucket works like a Termiyou server on it, so
// other people can have accounts there too. Their app only needs the bucket
// settings, which a server reads from its environment. An invite hands them
// over as a QR code, link or file, encrypted under a one-time password, so
// nobody types S3 details. The invited app joins the bucket and the person
// signs up with their own email and encryption key; their data goes to
// users/<email>/, encrypted with their key, so nobody else (the bucket owner
// included) can read it.
//
// The settings carry the bucket key: whoever opens an invite can list,
// change or delete objects in the bucket, though not read anyone's data.

func (s *Server) registerInviteRoutes() {
	s.mux.HandleFunc("POST /api/sync/invite", s.handleSyncInvite)
}

// newInvitePassword returns 120 random bits as six dash separated groups of
// four base32 characters.
func newInvitePassword() string {
	s := rand.Text()[:24]
	parts := make([]string, 0, 6)
	for i := 0; i < len(s); i += 4 {
		parts = append(parts, s[i:i+4])
	}
	return strings.Join(parts, "-")
}

// handleSyncInvite returns an invite to this bucket for the email, with its
// password (shown once). The administrator types their own key first, as for
// Add a device, because the invite holds the bucket key.
func (s *Server) handleSyncInvite(w http.ResponseWriter, r *http.Request) {
	a, ok := s.syncAdmin(w, r)
	if !ok {
		return
	}
	var req struct {
		Email string `json:"email"`
		Key   string `json:"key"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	st := s.syncSettings()
	if st == nil {
		writeCode(w, http.StatusConflict, "disabled", "turn sync on first")
		return
	}
	if st.Account != "" {
		writeCode(w, http.StatusConflict, "folderkey", "this device's key opens only your own folder; ask the bucket owner to invite people")
		return
	}
	email := store.NormalizeEmail(req.Email)
	if err := store.ValidateEmail(email); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if !s.checkOwnKey(w, r, a, req.Key) {
		return
	}
	s.refreshIndex()
	if _, exists := s.index.ByEmail(email); exists {
		writeCode(w, http.StatusConflict, "exists", "this email already has an account in the bucket; send it Add a device from one of its devices instead")
		return
	}
	pass := newInvitePassword()
	code, err := store.EncryptJoin(store.JoinPayload{Email: email, S3: *st, Invite: true}, pass)
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 201, map[string]string{"code": code, "password": pass, "email": email})
}

// checkOwnKey checks the administrator's encryption key, counting wrong keys
// against the lockout like a login. It writes the error and returns false.
func (s *Server) checkOwnKey(w http.ResponseWriter, r *http.Request, a *account, key string) bool {
	name := "acct:" + a.email
	if wait := s.admit(name, clientIP(r), true); wait > 0 {
		writeThrottled(w, wait)
		return false
	}
	keys, err := s.loadKeys(a.email)
	if err != nil {
		writeError(w, err)
		return false
	}
	if _, err := keys.UnlockWithKey(key); err != nil {
		if errors.Is(err, store.ErrBadKey) {
			time.Sleep(s.failDelay)
			writeCode(w, http.StatusUnauthorized, "badkey", "the key is wrong")
		} else {
			writeError(w, err)
		}
		return false
	}
	s.forgive(name, clientIP(r), true)
	return true
}

// joinInvite moves this device onto the bucket of an invite, exactly as
// turning sync on with those settings would: a new install then shows sign-up
// (suggesting the invited email) and login, like a server.
func (s *Server) joinInvite(w http.ResponseWriter, r *http.Request, fresh bool, p store.JoinPayload) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	if err := p.S3.Provider().Probe(ctx); err != nil {
		writeCode(w, http.StatusBadGateway, "unreachable", "cannot reach the bucket of this invite: "+err.Error())
		return
	}
	s.connectBucket(ctx, w, p.S3, map[string]any{"invite": true, "email": p.Email, "fresh": fresh})
}
