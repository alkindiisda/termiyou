package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"io/fs"
	"log"
	"math/big"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"termiyou/internal/store"
)

// Guest access: the owner shares one host by email. The guest opens a
// single-use link, confirms a 6-digit code sent to the invited address and then
// gets a cookie that only works on /api/guest/*, /ws/guest/* for that host.
//
// Invitation tokens and guest cookies start with the owner's user id, then a
// dot, then random characters. The owner must be signed in: guest routes find
// the owner's running account by that id and read the share from its vault.

const (
	guestCookie      = "termiyou_guest"
	guestCodeTTL     = 10 * time.Minute
	guestCodeTries   = 5
	guestCodesPerHr  = 3
	guestIPPerHr     = 20
	guestVerifyDelay = 700 * time.Millisecond

	// ownerConnKey registers the owner's own terminals in guestState.conns so
	// that closing the account closes them too.
	ownerConnKey = "\x00owner"
)

type pendingCode struct {
	hash     string
	expires  time.Time
	attempts int
}

type guestSession struct {
	shareID string
	expires time.Time
}

// hitLimiter is a sliding-window counter keyed by string.
type hitLimiter struct {
	mu   sync.Mutex
	hits map[string][]time.Time
}

func (l *hitLimiter) prune(key string, window time.Duration) []time.Time {
	if l.hits == nil {
		l.hits = map[string][]time.Time{}
	}
	cut := time.Now().Add(-window)
	cur := l.hits[key]
	kept := cur[:0]
	for _, t := range cur {
		if t.After(cut) {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		delete(l.hits, key)
		return nil
	}
	l.hits[key] = kept
	return kept
}

// allow records a hit and reports true while under max hits per window.
func (l *hitLimiter) allow(key string, max int, window time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.prune(key, window)) >= max {
		return false
	}
	l.hits[key] = append(l.hits[key], time.Now())
	return true
}

func (l *hitLimiter) over(key string, max int, window time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.prune(key, window)) >= max
}

func (l *hitLimiter) add(key string, window time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.prune(key, window)
	l.hits[key] = append(l.hits[key], time.Now())
}

func (l *hitLimiter) sweep(window time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k := range l.hits {
		l.prune(k, window)
	}
}

// guestState is the in-memory part of guest access of one account. Nothing
// here is persisted.
type guestState struct {
	mu       sync.Mutex
	codes    map[string]*pendingCode // by share id
	sessions map[string]guestSession // by sha256 of the cookie value
	conns    map[string]map[uint64]func()
	nextConn uint64

	perShare hitLimiter // codes mailed per share
}

func newGuestState() *guestState {
	return &guestState{
		codes:    map[string]*pendingCode{},
		sessions: map[string]guestSession{},
		conns:    map[string]map[uint64]func(){},
	}
}

// register adds a closer for a live connection and returns its remover.
func (g *guestState) register(shareID string, closeFn func()) func() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.nextConn++
	id := g.nextConn
	if g.conns[shareID] == nil {
		g.conns[shareID] = map[uint64]func(){}
	}
	g.conns[shareID][id] = closeFn
	return func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if m := g.conns[shareID]; m != nil {
			delete(m, id)
			if len(m) == 0 {
				delete(g.conns, shareID)
			}
		}
	}
}

func (g *guestState) liveCount(shareID string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.conns[shareID])
}

// closeAll closes every live connection and forgets all codes and sessions.
func (g *guestState) closeAll() {
	g.mu.Lock()
	var closers []func()
	for _, m := range g.conns {
		for _, f := range m {
			closers = append(closers, f)
		}
	}
	g.conns = map[string]map[uint64]func(){}
	g.codes = map[string]*pendingCode{}
	g.sessions = map[string]guestSession{}
	g.mu.Unlock()
	for _, f := range closers {
		f()
	}
}

func sha256Hex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func codeHash(shareID, code string) string { return sha256Hex(shareID + ":" + code) }

func randomToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func clientIP(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

func shareUsable(sh store.Share, now time.Time) bool {
	return sh.RevokedAt == nil && now.Before(sh.ExpiresAt)
}

// ownerOf returns the owner id in front of the first dot of a token.
func ownerOf(token string) (string, bool) {
	id, _, ok := strings.Cut(token, ".")
	return id, ok && id != ""
}

// shareByToken finds the owner's running account and the share for an
// invitation token. It compares every stored hash in constant time.
func (s *Server) shareByToken(token string) (*account, store.Share, bool) {
	var none store.Share
	owner, ok := ownerOf(token)
	if !ok {
		return nil, none, false
	}
	a := s.runningAccount(owner)
	if a == nil {
		return nil, none, false
	}
	var found store.Share
	ok = false
	want := []byte(sha256Hex(token))
	a.store.Read(func(v *store.Vault) {
		for _, sh := range v.Shares {
			if subtle.ConstantTimeCompare(want, []byte(sh.TokenHash)) == 1 {
				found, ok = sh, true
			}
		}
	})
	if !ok {
		return nil, none, false
	}
	return a, found, true
}

func (a *account) shareByID(id string) (store.Share, bool) {
	var found store.Share
	ok := false
	a.store.Read(func(v *store.Vault) {
		for _, sh := range v.Shares {
			if sh.ID == id {
				found, ok = sh, true
			}
		}
	})
	return found, ok
}

// shareActive reports whether a redeemed share may still be used.
func (a *account) shareActive(id string) bool {
	sh, ok := a.shareByID(id)
	return ok && sh.RedeemedAt != nil && shareUsable(sh, time.Now())
}

type guestKey struct{}

// guestFromRequest validates the guest cookie and re-checks the share in the
// owner's vault, so revocation and expiry apply to the very next request.
func (s *Server) guestFromRequest(r *http.Request) (*account, store.Share, bool) {
	var none store.Share
	c, err := r.Cookie(guestCookie)
	if err != nil || c.Value == "" {
		return nil, none, false
	}
	owner, ok := ownerOf(c.Value)
	if !ok {
		return nil, none, false
	}
	a := s.runningAccount(owner)
	if a == nil {
		return nil, none, false
	}
	key := sha256Hex(c.Value)
	g := a.guest
	g.mu.Lock()
	gs, ok := g.sessions[key]
	if ok && time.Now().After(gs.expires) {
		delete(g.sessions, key)
		ok = false
	}
	g.mu.Unlock()
	if !ok {
		return nil, none, false
	}
	sh, found := a.shareByID(gs.shareID)
	if !found || sh.RedeemedAt == nil || !shareUsable(sh, time.Now()) {
		g.mu.Lock()
		delete(g.sessions, key)
		g.mu.Unlock()
		return nil, none, false
	}
	return a, sh, true
}

func writeGuestAuth(w http.ResponseWriter) {
	writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "guest session invalid or expired", "code": "guest"})
}

// closeShareLive closes everything a share has open and forgets its sessions.
func (a *account) closeShareLive(shareID string) {
	g := a.guest
	g.mu.Lock()
	var closers []func()
	for _, f := range g.conns[shareID] {
		closers = append(closers, f)
	}
	delete(g.conns, shareID)
	delete(g.codes, shareID)
	for k, gs := range g.sessions {
		if gs.shareID == shareID {
			delete(g.sessions, k)
		}
	}
	g.mu.Unlock()
	for _, f := range closers {
		f()
	}
	a.sftp.closeShare(shareID)
}

// ---- history ----

func (a *account) addGuestHistory(h store.Host, email, kind string) string {
	id := a.addHistory(h)
	_ = a.store.Update(func(v *store.Vault) error {
		for i := range v.History {
			if v.History[i].ID == id {
				v.History[i].Guest = email
				v.History[i].Label = fmt.Sprintf("%s (%s: %s)", h.Label, kind, email)
			}
		}
		return nil
	})
	return id
}

// ---- prompter ----

// denyPrompter refuses every interactive question: guests never confirm host
// keys or type credentials for the owner's host.
type denyPrompter struct{}

func (denyPrompter) ConfirmHostKey(*HostKeyInfo) bool { return false }
func (denyPrompter) Password(string) (string, error) {
	return "", errors.New("this host needs a confirmation or credentials only the owner can give; contact the owner")
}

// ---- endpoints ----

func (s *Server) registerGuestRoutes() {
	m := s.mux
	m.HandleFunc("GET /g/{token}", s.handleGuestPage)
	m.HandleFunc("POST /api/guest/start", s.handleGuestStart)
	m.HandleFunc("POST /api/guest/verify", s.handleGuestVerify)
	m.HandleFunc("GET /api/guest/me", s.handleGuestMe)
	m.HandleFunc("GET /ws/guest/terminal", s.handleGuestTerminal)

	m.HandleFunc("POST /api/guest/sftp/open", s.guestSFTP(false, s.handleGuestSFTPOpen))
	m.HandleFunc("POST /api/guest/sftp/close", s.guestSFTP(false, s.handleSFTPClose))
	m.HandleFunc("GET /api/guest/sftp/list", s.guestSFTP(false, s.handleSFTPList))
	m.HandleFunc("GET /api/guest/sftp/download", s.guestSFTP(false, s.handleSFTPDownload))
	m.HandleFunc("GET /api/guest/sftp/read", s.guestSFTP(false, s.handleSFTPRead))
	m.HandleFunc("POST /api/guest/sftp/write", s.guestSFTP(true, s.handleSFTPWrite))
	m.HandleFunc("POST /api/guest/sftp/upload", s.guestSFTP(true, s.handleSFTPUpload))
	m.HandleFunc("POST /api/guest/sftp/mkdir", s.guestSFTP(true, s.handleSFTPMkdir))
	m.HandleFunc("POST /api/guest/sftp/rename", s.guestSFTP(true, s.handleSFTPRename))
	m.HandleFunc("POST /api/guest/sftp/delete", s.guestSFTP(true, s.handleSFTPDelete))
	m.HandleFunc("POST /api/guest/sftp/chmod", s.guestSFTP(true, s.handleSFTPChmod))
}

func (s *Server) handleGuestPage(w http.ResponseWriter, r *http.Request) {
	data, err := fs.ReadFile(s.static, "guest.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

func readGuestJSON(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	return readJSON(r, v)
}

func (s *Server) handleGuestStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string `json:"token"`
	}
	if err := readGuestJSON(w, r, &req); err != nil {
		writeError(w, err)
		return
	}
	if !s.glim.startIP.allow(clientIP(r), guestIPPerHr, time.Hour) {
		writeErr(w, http.StatusTooManyRequests, "too many requests, try again later")
		return
	}
	// The same reply for every unusable token avoids confirming which tokens exist.
	generic := func() { writeJSON(w, 200, map[string]bool{"ok": true}) }
	a, sh, ok := s.shareByToken(req.Token)
	if !ok || s.live().Mailer == nil || sh.RedeemedAt != nil || !shareUsable(sh, time.Now()) {
		generic()
		return
	}
	g := a.guest
	if !g.perShare.allow(sh.ID, guestCodesPerHr, time.Hour) {
		writeErr(w, http.StatusTooManyRequests, "too many codes requested for this link, try again later")
		return
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		writeErr(w, 500, "could not create a code")
		return
	}
	code := fmt.Sprintf("%06d", n.Int64())
	g.mu.Lock()
	g.codes[sh.ID] = &pendingCode{hash: codeHash(sh.ID, code), expires: time.Now().Add(guestCodeTTL)}
	g.mu.Unlock()

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := s.live().Mailer.Send(ctx, codeMail(sh.GuestEmail, code)); err != nil {
		g.mu.Lock()
		delete(g.codes, sh.ID)
		g.mu.Unlock()
		log.Printf("guest code email failed: %v", err)
		writeErr(w, http.StatusBadGateway, "could not send the verification code")
		return
	}
	generic()
}

func codeMail(to, code string) Mail {
	text := fmt.Sprintf("Your Termiyou verification code is %s\n\nIt is valid for %d minutes. If you did not open the invitation link, ignore this email.\n",
		code, int(guestCodeTTL.Minutes()))
	htm := fmt.Sprintf("<p>Your Termiyou verification code is</p><p style=\"font-size:24px;font-family:monospace;letter-spacing:4px\"><b>%s</b></p>"+
		"<p>It is valid for %d minutes. If you did not open the invitation link, ignore this email.</p>",
		html.EscapeString(code), int(guestCodeTTL.Minutes()))
	return Mail{To: to, Subject: "Your Termiyou verification code", HTML: htm, Text: text}
}

func (s *Server) handleGuestVerify(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string `json:"token"`
		Code  string `json:"code"`
	}
	if err := readGuestJSON(w, r, &req); err != nil {
		writeError(w, err)
		return
	}
	ip := clientIP(r)
	if s.glim.verifyBad.over(ip, guestIPPerHr, time.Hour) {
		writeErr(w, http.StatusTooManyRequests, "too many failed attempts, try again later")
		return
	}
	fail := func() {
		s.glim.verifyBad.add(ip, time.Hour)
		time.Sleep(guestVerifyDelay)
		writeErr(w, http.StatusUnauthorized, "invalid or expired code")
	}
	a, sh, ok := s.shareByToken(req.Token)
	if !ok || sh.RedeemedAt != nil || !shareUsable(sh, time.Now()) {
		fail()
		return
	}
	g := a.guest
	code := strings.TrimSpace(req.Code)
	g.mu.Lock()
	pc := g.codes[sh.ID]
	if pc == nil || time.Now().After(pc.expires) {
		delete(g.codes, sh.ID)
		g.mu.Unlock()
		fail()
		return
	}
	pc.attempts++
	match := subtle.ConstantTimeCompare([]byte(codeHash(sh.ID, code)), []byte(pc.hash)) == 1
	if !match {
		if pc.attempts >= guestCodeTries {
			delete(g.codes, sh.ID)
		}
		g.mu.Unlock()
		fail()
		return
	}
	delete(g.codes, sh.ID)
	g.mu.Unlock()

	// Single use: the invitation can only be redeemed once.
	redeemed := errors.New("already redeemed")
	err := a.store.Update(func(v *store.Vault) error {
		for i := range v.Shares {
			if v.Shares[i].ID != sh.ID {
				continue
			}
			if v.Shares[i].RedeemedAt != nil || !shareUsable(v.Shares[i], time.Now()) {
				return redeemed
			}
			now := time.Now().UTC()
			v.Shares[i].RedeemedAt = &now
			v.Shares[i].UpdatedAt = now
			return nil
		}
		return redeemed
	})
	if err != nil {
		if errors.Is(err, redeemed) {
			fail()
		} else {
			writeError(w, err)
		}
		return
	}
	tok := a.id + "." + randomToken(32)
	g.mu.Lock()
	g.sessions[sha256Hex(tok)] = guestSession{shareID: sh.ID, expires: sh.ExpiresAt}
	g.mu.Unlock()
	http.SetCookie(w, &http.Cookie{
		Name:     guestCookie,
		Value:    tok,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   strings.HasPrefix(s.live().PublicURL, "https://"),
		Expires:  sh.ExpiresAt,
	})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleGuestMe(w http.ResponseWriter, r *http.Request) {
	a, sh, ok := s.guestFromRequest(r)
	if !ok {
		writeGuestAuth(w)
		return
	}
	label := ""
	if h, found := a.hostByID(sh.HostID); found {
		label = h.Label
	}
	writeJSON(w, 200, map[string]any{
		"email": sh.GuestEmail, "hostLabel": label, "terminal": sh.Terminal,
		"sftp": sh.SFTP, "expiresAt": sh.ExpiresAt,
	})
}

func (s *Server) handleGuestTerminal(w http.ResponseWriter, r *http.Request) {
	a, sh, ok := s.guestFromRequest(r)
	if !ok {
		writeGuestAuth(w)
		return
	}
	if !sh.Terminal {
		writeErr(w, http.StatusForbidden, "terminal access is not part of this share")
		return
	}
	ws, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	a.runTerminal(ws, r.URL.Query(), &sh)
}

// ---- sweeper ----

const sharePurgeAfter = 30 * 24 * time.Hour

var errNoChange = errors.New("no change")

// sweepShares closes sessions of expired or revoked shares, drops stale
// in-memory state and purges long-dead shares from the vault.
func (a *account) sweepShares() {
	now := time.Now()
	var dead []string
	live := map[string]bool{}
	a.store.Read(func(v *store.Vault) {
		for _, sh := range v.Shares {
			if shareUsable(sh, now) {
				live[sh.ID] = true
			} else {
				dead = append(dead, sh.ID)
			}
		}
	})
	for _, id := range dead {
		a.closeShareLive(id)
	}
	g := a.guest
	g.mu.Lock()
	for k, gs := range g.sessions {
		if now.After(gs.expires) || !live[gs.shareID] {
			delete(g.sessions, k)
		}
	}
	for id, pc := range g.codes {
		if now.After(pc.expires) || !live[id] {
			delete(g.codes, id)
		}
	}
	g.mu.Unlock()
	g.perShare.sweep(time.Hour)
	a.sftp.closeOrphans(live)

	_ = a.store.Update(func(v *store.Vault) error {
		kept := v.Shares[:0]
		for _, sh := range v.Shares {
			end := sh.ExpiresAt
			if sh.RevokedAt != nil && sh.RevokedAt.Before(end) {
				end = *sh.RevokedAt
			}
			if now.Sub(end) > sharePurgeAfter {
				continue
			}
			kept = append(kept, sh)
		}
		if len(kept) == len(v.Shares) {
			return errNoChange
		}
		v.Shares = kept
		return nil
	})
}

// ---- guest SFTP ----

// sftpGet returns the session for id in the request's account. A request
// carries a guest share in its context only on /api/guest/sftp/*, and then
// only that share's sessions are reachable. Owner requests cannot reach guest
// sessions either.
func (s *Server) sftpGet(r *http.Request, id string) (*sftpSession, error) {
	sess, err := accountFrom(r).sftp.get(id)
	if err != nil {
		return nil, err
	}
	owner, _ := r.Context().Value(guestKey{}).(string)
	if sess.shareID != owner {
		return nil, &httpError{http.StatusGone, "SFTP session expired, reconnect"}
	}
	return sess, nil
}

// guestSFTP authenticates the guest, checks the share permissions and runs h
// with the share and its owner account bound to the request. write marks
// handlers that change files.
func (s *Server) guestSFTP(write bool, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a, sh, ok := s.guestFromRequest(r)
		if !ok {
			writeGuestAuth(w)
			return
		}
		if sh.SFTP == "" {
			writeErr(w, http.StatusForbidden, "file access is not part of this share")
			return
		}
		if write && sh.SFTP != "rw" {
			writeErr(w, http.StatusForbidden, "this share is read-only")
			return
		}
		ctx := context.WithValue(r.Context(), guestKey{}, sh.ID)
		ctx = context.WithValue(ctx, accountKey{}, a)
		h(w, r.WithContext(ctx))
	}
}

// handleGuestSFTPOpen always connects to the shared host, whatever the
// request says, and never prompts for host keys or passwords.
func (s *Server) handleGuestSFTPOpen(w http.ResponseWriter, r *http.Request) {
	a := accountFrom(r)
	shareID, _ := r.Context().Value(guestKey{}).(string)
	sh, ok := a.shareByID(shareID)
	if !ok {
		writeGuestAuth(w)
		return
	}
	h, ok := a.hostByID(sh.HostID)
	if !ok {
		writeErr(w, http.StatusNotFound, "host not found")
		return
	}
	hist := a.addGuestHistory(h, sh.GuestEmail, "guest sftp")
	sess, err := a.openRemoteSFTP(h, denyPrompter{})
	if err != nil {
		a.setHistory(hist, "failed", err, true)
		writeErr(w, http.StatusBadGateway, "could not connect to the host")
		return
	}
	sess.shareID, sess.histID = sh.ID, hist
	a.sftp.add(sess)
	a.setHistory(hist, "connected", nil, false)
	if !a.shareActive(sh.ID) {
		// Revoked while connecting.
		a.sftp.close(sess.id)
		writeGuestAuth(w)
		return
	}
	writeJSON(w, 200, map[string]string{"id": sess.id, "label": sess.label, "home": sess.home, "sep": sess.fs.Sep()})
}

// sftpClosed finishes the history entry of a guest session.
func (a *account) sftpClosed(sess *sftpSession) {
	if sess.histID != "" {
		a.setHistory(sess.histID, "closed", nil, true)
	}
}
