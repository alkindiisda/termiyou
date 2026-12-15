package app

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"fmt"
	"html"
	"log"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	"termiyou/internal/store"
)

// Sign-up email verification. When a Mailer is configured, sign-up takes
// three steps: POST /api/auth/signup/code mails a 6-digit code to the address,
// POST /api/auth/signup/verify trades a correct code for a short-lived token,
// and POST /api/auth/signup must present that token for the same address.
// Pending codes live in memory, so with several instances all three steps
// must reach the same one.

const (
	signupCodeTTL      = 10 * time.Minute
	signupCodeTries    = 5
	signupCodesPerMail = 5  // codes mailed per address per hour
	signupCodesPerIP   = 20 // codes mailed per client address per hour
	signupVerifyBadIP  = 30 // failed verifications per client address per hour
	signupTokenTTL     = 30 * time.Minute
	signupResendWait   = 30 * time.Second
)

type signupPending struct {
	codeHash  string // empty once the code has been used
	codeExp   time.Time
	attempts  int
	sentAt    time.Time
	tokenHash string // set after a correct code
	tokenExp  time.Time
}

type signupVerifier struct {
	mu      sync.Mutex
	pending map[string]*signupPending // by normalised email
	perMail hitLimiter
	perIP   hitLimiter
	badIP   hitLimiter
}

// sweep drops expired entries. Callers hold v.mu.
func (v *signupVerifier) sweep(now time.Time) {
	for k, p := range v.pending {
		if now.After(p.codeExp) && now.After(p.tokenExp) {
			delete(v.pending, k)
		}
	}
}

func (s *Server) emailVerifyEnabled() bool { return s.live().Mailer != nil }

// signupBlocked reports why a new account may not be created now.
func (s *Server) signupBlocked(count int) (status int, code, msg string, blocked bool) {
	switch {
	case count > 0 && s.live().SignupClosed:
		return http.StatusForbidden, "signupclosed", "sign-up is closed on this server", true
	case count > 0 && s.live().MaxUsers > 0 && count >= s.live().MaxUsers:
		return http.StatusForbidden, "maxusers", "this server has reached its maximum number of users", true
	}
	return 0, "", "", false
}

func (s *Server) handleSignupCode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email string `json:"email"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	if !s.emailVerifyEnabled() {
		writeErr(w, http.StatusBadRequest, "email verification is not configured on this server")
		return
	}
	name := store.NormalizeEmail(req.Email)
	if err := store.ValidateEmail(name); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.refreshIndex()
	if st, code, msg, blocked := s.signupBlocked(s.index.Count()); blocked {
		writeCode(w, st, code, msg)
		return
	}
	if _, exists := s.index.ByEmail(name); exists {
		writeCode(w, http.StatusConflict, "exists", "an account with this email already exists, log in instead")
		return
	}

	v := &s.signupVerify
	now := time.Now()
	v.mu.Lock()
	v.sweep(now)
	if p := v.pending[name]; p != nil && now.Sub(p.sentAt) < signupResendWait {
		wait := signupResendWait - now.Sub(p.sentAt)
		v.mu.Unlock()
		writeCode(w, http.StatusTooManyRequests, "wait", fmt.Sprintf("wait %d seconds before requesting another code", int(wait.Seconds())+1))
		return
	}
	v.mu.Unlock()
	if !v.perIP.allow(clientIP(r), signupCodesPerIP, time.Hour) || !v.perMail.allow(name, signupCodesPerMail, time.Hour) {
		writeErr(w, http.StatusTooManyRequests, "too many codes requested, try again later")
		return
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		writeErr(w, 500, "could not create a code")
		return
	}
	code := fmt.Sprintf("%06d", n.Int64())
	v.mu.Lock()
	v.pending[name] = &signupPending{codeHash: codeHash("signup:"+name, code), codeExp: now.Add(signupCodeTTL), sentAt: now}
	v.mu.Unlock()

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := s.live().Mailer.Send(ctx, signupCodeMail(name, code)); err != nil {
		v.mu.Lock()
		delete(v.pending, name)
		v.mu.Unlock()
		log.Printf("sign-up code email failed: %v", err)
		writeErr(w, http.StatusBadGateway, "could not send the verification email, check the address and try again")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "expiresIn": int(signupCodeTTL.Seconds()), "resendIn": int(signupResendWait.Seconds())})
}

func signupCodeMail(to, code string) Mail {
	mins := int(signupCodeTTL.Minutes())
	text := fmt.Sprintf("Your Termiyou sign-up code is %s\n\nEnter it on the sign-up page to confirm your email address. It is valid for %d minutes. If you did not try to create a Termiyou account, ignore this email.\n",
		code, mins)
	htm := fmt.Sprintf("<p>Your Termiyou sign-up code is</p><p style=\"font-size:24px;font-family:monospace;letter-spacing:4px\"><b>%s</b></p>"+
		"<p>Enter it on the sign-up page to confirm your email address. It is valid for %d minutes. If you did not try to create a Termiyou account, ignore this email.</p>",
		html.EscapeString(code), mins)
	return Mail{To: to, Subject: "Your Termiyou sign-up code", HTML: htm, Text: text}
}

func (s *Server) handleSignupVerify(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email string `json:"email"`
		Code  string `json:"code"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	if !s.emailVerifyEnabled() {
		writeErr(w, http.StatusBadRequest, "email verification is not configured on this server")
		return
	}
	v := &s.signupVerify
	ip := clientIP(r)
	if v.badIP.over(ip, signupVerifyBadIP, time.Hour) {
		writeErr(w, http.StatusTooManyRequests, "too many failed attempts, try again later")
		return
	}
	fail := func(msg string) {
		v.badIP.add(ip, time.Hour)
		time.Sleep(s.failDelay)
		writeCode(w, http.StatusUnauthorized, "badcode", msg)
	}
	name := store.NormalizeEmail(req.Email)
	code := strings.Join(strings.Fields(req.Code), "")
	now := time.Now()

	v.mu.Lock()
	p := v.pending[name]
	if p == nil || p.codeHash == "" || now.After(p.codeExp) {
		v.mu.Unlock()
		fail("the code has expired, request a new one")
		return
	}
	p.attempts++
	if subtle.ConstantTimeCompare([]byte(codeHash("signup:"+name, code)), []byte(p.codeHash)) != 1 {
		left := signupCodeTries - p.attempts
		if left <= 0 {
			delete(v.pending, name)
			v.mu.Unlock()
			fail("too many wrong codes, request a new one")
			return
		}
		v.mu.Unlock()
		fail(fmt.Sprintf("wrong code, %d attempt(s) left", left))
		return
	}
	tok := randomToken(32)
	p.codeHash = ""
	p.tokenHash = sha256Hex(tok)
	p.tokenExp = now.Add(signupTokenTTL)
	v.mu.Unlock()
	writeJSON(w, 200, map[string]any{"ok": true, "token": tok})
}

// checkSignupToken reports whether tok is the current verification token
// for name. It does not consume it.
func (s *Server) checkSignupToken(name, tok string) bool {
	if tok == "" {
		return false
	}
	v := &s.signupVerify
	v.mu.Lock()
	defer v.mu.Unlock()
	p := v.pending[name]
	return p != nil && p.tokenHash != "" && time.Now().Before(p.tokenExp) &&
		subtle.ConstantTimeCompare([]byte(sha256Hex(tok)), []byte(p.tokenHash)) == 1
}

func (s *Server) consumeSignupToken(name string) {
	v := &s.signupVerify
	v.mu.Lock()
	delete(v.pending, name)
	v.mu.Unlock()
}
