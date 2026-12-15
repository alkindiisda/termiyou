package app

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
)

var sixDigits = regexp.MustCompile(`\b\d{6}\b`)

// mailedCode returns the 6-digit code of the last mail sent to addr.
func mailedCode(t *testing.T, fm *fakeMailer, addr string) string {
	t.Helper()
	m := fm.last()
	if m.To != addr {
		t.Fatalf("last mail went to %q, want %q", m.To, addr)
	}
	code := sixDigits.FindString(m.Text)
	if code == "" {
		t.Fatalf("no code in mail %q", m.Text)
	}
	return code
}

// signupToken runs the email verification steps and returns the token.
func (e *tenv) signupToken(c *http.Client, addr string) string {
	e.t.Helper()
	fm, ok := e.srv.live().Mailer.(*fakeMailer)
	if !ok {
		e.t.Fatal("signupToken needs a fakeMailer")
	}
	if code, body := bcall(e.t, c, "POST", e.ts.URL+"/api/auth/signup/code", map[string]string{"email": addr}); code != 200 {
		e.t.Fatalf("signup code %s: %d %v", addr, code, body)
	}
	code, body := bcall(e.t, c, "POST", e.ts.URL+"/api/auth/signup/verify",
		map[string]string{"email": addr, "code": mailedCode(e.t, fm, addr)})
	tok, _ := body["token"].(string)
	if code != 200 || tok == "" {
		e.t.Fatalf("signup verify %s: %d %v", addr, code, body)
	}
	return tok
}

func TestSignupWithoutMailerNeedsNoCode(t *testing.T) {
	e := newTestServer(t, nil)
	c := browser(t)
	if _, body := bcall(t, c, "GET", e.ts.URL+"/api/auth", nil); body["emailVerify"] != false {
		t.Fatalf("emailVerify must be false without a mailer: %v", body)
	}
	if code, _ := bcall(t, c, "POST", e.ts.URL+"/api/auth/signup/code", map[string]string{"email": "a@example.com"}); code != 400 {
		t.Fatalf("code endpoint without mailer: %d", code)
	}
	e.signupCode("alice", unlockKey)
}

func TestSignupEmailVerification(t *testing.T) {
	fm := &fakeMailer{}
	e := newTestServer(t, func(c *Config) { c.Mailer = fm })
	e.srv.failDelay = 0
	c := browser(t)
	addr := "Alice@Example.com"
	norm := "alice@example.com"

	if _, body := bcall(t, c, "GET", e.ts.URL+"/api/auth", nil); body["emailVerify"] != true {
		t.Fatalf("emailVerify must be true with a mailer: %v", body)
	}
	// Sign-up without a token is refused.
	if code, body := bcall(t, c, "POST", e.ts.URL+"/api/auth/signup", map[string]string{"email": addr, "key": unlockKey}); code != 403 || body["code"] != "verify" {
		t.Fatalf("signup without token: %d %v", code, body)
	}
	// Invalid address: no mail.
	if code, _ := bcall(t, c, "POST", e.ts.URL+"/api/auth/signup/code", map[string]string{"email": "not-an-email"}); code != 400 || fm.count() != 0 {
		t.Fatalf("bad address: %d, %d mails", code, fm.count())
	}
	if code, body := bcall(t, c, "POST", e.ts.URL+"/api/auth/signup/code", map[string]string{"email": addr}); code != 200 {
		t.Fatalf("send code: %d %v", code, body)
	}
	good := mailedCode(t, fm, norm)
	if !strings.Contains(fm.last().Subject, "sign-up code") {
		t.Fatalf("subject %q", fm.last().Subject)
	}
	// A second request right away is throttled.
	if code, body := bcall(t, c, "POST", e.ts.URL+"/api/auth/signup/code", map[string]string{"email": addr}); code != 429 || body["code"] != "wait" {
		t.Fatalf("resend cooldown: %d %v", code, body)
	}
	wrong := "000000"
	if good == wrong {
		wrong = "111111"
	}
	code, body := bcall(t, c, "POST", e.ts.URL+"/api/auth/signup/verify", map[string]string{"email": addr, "code": wrong})
	if code != 401 || !strings.Contains(body["error"].(string), "4 attempt") {
		t.Fatalf("wrong code: %d %v", code, body)
	}
	// The code of one address does not verify another.
	if code, _ := bcall(t, c, "POST", e.ts.URL+"/api/auth/signup/verify", map[string]string{"email": "bob@example.com", "code": good}); code != 401 {
		t.Fatalf("code for another address: %d", code)
	}
	code, body = bcall(t, c, "POST", e.ts.URL+"/api/auth/signup/verify", map[string]string{"email": addr, "code": good[:3] + " " + good[3:]})
	tok, _ := body["token"].(string)
	if code != 200 || tok == "" {
		t.Fatalf("verify: %d %v", code, body)
	}
	// A used code cannot be verified again.
	if code, _ := bcall(t, c, "POST", e.ts.URL+"/api/auth/signup/verify", map[string]string{"email": addr, "code": good}); code != 401 {
		t.Fatalf("reused code: %d", code)
	}
	// The token is bound to its address.
	if code, body := bcall(t, c, "POST", e.ts.URL+"/api/auth/signup", map[string]string{"email": "bob@example.com", "key": unlockKey, "token": tok}); code != 403 || body["code"] != "verify" {
		t.Fatalf("token for another address: %d %v", code, body)
	}
	// A bad key keeps the token so the user can retry.
	if code, _ := bcall(t, c, "POST", e.ts.URL+"/api/auth/signup", map[string]string{"email": addr, "key": "short", "token": tok}); code != 400 {
		t.Fatalf("short key: %d", code)
	}
	code, body = bcall(t, c, "POST", e.ts.URL+"/api/auth/signup", map[string]string{"email": addr, "key": unlockKey, "token": tok})
	if code != 201 || body["user"].(map[string]any)["email"] != norm {
		t.Fatalf("signup: %d %v", code, body)
	}
	if e.srv.checkSignupToken(norm, tok) {
		t.Fatal("token must be consumed by a successful sign-up")
	}
	// An existing account gets no code.
	n := fm.count()
	if code, body := bcall(t, browser(t), "POST", e.ts.URL+"/api/auth/signup/code", map[string]string{"email": norm}); code != 409 || fm.count() != n {
		t.Fatalf("existing account: %d %v", code, body)
	}
}

func TestSignupCodeTooManyWrongTries(t *testing.T) {
	fm := &fakeMailer{}
	e := newTestServer(t, func(c *Config) { c.Mailer = fm })
	c := browser(t)
	addr := "carol@example.com"
	bcall(t, c, "POST", e.ts.URL+"/api/auth/signup/code", map[string]string{"email": addr})
	good := mailedCode(t, fm, addr)
	wrong := "000000"
	if good == wrong {
		wrong = "111111"
	}
	for i := 0; i < signupCodeTries; i++ {
		bcall(t, c, "POST", e.ts.URL+"/api/auth/signup/verify", map[string]string{"email": addr, "code": wrong})
	}
	if code, _ := bcall(t, c, "POST", e.ts.URL+"/api/auth/signup/verify", map[string]string{"email": addr, "code": good}); code != 401 {
		t.Fatalf("code must be dropped after %d wrong tries: %d", signupCodeTries, code)
	}
}

func TestSignupCodeMailFailure(t *testing.T) {
	fm := &fakeMailer{fail: true}
	e := newTestServer(t, func(c *Config) { c.Mailer = fm })
	c := browser(t)
	if code, _ := bcall(t, c, "POST", e.ts.URL+"/api/auth/signup/code", map[string]string{"email": "dave@example.com"}); code != 502 {
		t.Fatalf("mail failure: %d", code)
	}
	// No cooldown after a failed send: the user can retry at once.
	fm.mu.Lock()
	fm.fail = false
	fm.mu.Unlock()
	if code, _ := bcall(t, c, "POST", e.ts.URL+"/api/auth/signup/code", map[string]string{"email": "dave@example.com"}); code != 200 {
		t.Fatalf("retry after failure: %d", code)
	}
}
