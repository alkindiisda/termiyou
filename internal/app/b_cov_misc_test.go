package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"termiyou/internal/store"
)

func TestBCovResendMailerErrors(t *testing.T) {
	m := NewResendMailer(fakeKey, "noreply@example.com")

	m.url = "://bad url"
	if err := m.Send(context.Background(), Mail{To: "a@example.com"}); err == nil {
		t.Fatal("an invalid URL must fail")
	}

	// Connection refused: the server is closed.
	ts := httptest.NewServer(http.NotFoundHandler())
	m.url = ts.URL
	ts.Close()
	err := m.Send(context.Background(), Mail{To: "a@example.com"})
	if err == nil || !strings.Contains(err.Error(), "resend request failed") || strings.Contains(err.Error(), fakeKey) {
		t.Fatalf("closed server: %v", err)
	}

	body := ""
	status := 422
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer ts.Close()
	m.url = ts.URL

	// Long messages are cut.
	body = `{"message":"` + strings.Repeat("x", 500) + `"}`
	err = m.Send(context.Background(), Mail{To: "a@example.com"})
	if err == nil || len(err.Error()) > 400 || !strings.Contains(err.Error(), "422") {
		t.Fatalf("long message: %v", err)
	}
	// A body without a message gives the bare status.
	body = "<html>gateway error</html>"
	status = 502
	err = m.Send(context.Background(), Mail{To: "a@example.com"})
	if err == nil || err.Error() != "resend returned HTTP 502" {
		t.Fatalf("plain error: %v", err)
	}
}

func TestBCovSignupCodeEdges(t *testing.T) {
	// Without a mailer neither endpoint is available.
	e := newTestServer(t, nil)
	c := browser(t)
	for _, p := range []string{"/api/auth/signup/code", "/api/auth/signup/verify"} {
		if code, out := bcovPost(t, e, c, p, "{"); code != 400 || !strings.Contains(out, "invalid JSON") {
			t.Errorf("bad JSON on %s: %d %s", p, code, out)
		}
		if code, body := bcall(t, c, "POST", e.ts.URL+p, map[string]string{"email": "a@example.com"}); code != 400 {
			t.Errorf("no mailer on %s: %d %v", p, code, body)
		}
	}

	fm := &fakeMailer{}
	e = newTestServer(t, func(c *Config) { c.Mailer = fm; c.MaxUsers = 1 })
	req := func(email string) (int, map[string]any) {
		return bcall(t, c, "POST", e.ts.URL+"/api/auth/signup/code", map[string]string{"email": email})
	}
	if code, body := req("not an email"); code != 400 {
		t.Fatalf("invalid email: %d %v", code, body)
	}
	// Resend wait.
	if code, body := req("a@example.com"); code != 200 {
		t.Fatalf("first code: %d %v", code, body)
	}
	if code, body := req("a@example.com"); code != 429 || body["code"] != "wait" {
		t.Fatalf("second code: %d %v", code, body)
	}
	// Per-address limit: forget the pending entry so only the limiter stops us.
	limited := false
	for i := 0; i < signupCodesPerMail+2; i++ {
		e.srv.signupVerify.mu.Lock()
		delete(e.srv.signupVerify.pending, "a@example.com")
		e.srv.signupVerify.mu.Unlock()
		if code, _ := req("a@example.com"); code == 429 {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("per-address limit never applied")
	}
	// Per-IP limit.
	limited = false
	for i := 0; i < signupCodesPerIP+2; i++ {
		if code, _ := req("n" + strings.Repeat("x", i%7) + string(rune('a'+i%26)) + "@example.com"); code == 429 {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("per-IP limit never applied")
	}

	// A failing mailer is reported and leaves no pending code.
	fm2 := &fakeMailer{fail: true}
	e = newTestServer(t, func(c *Config) { c.Mailer = fm2 })
	if code, body := bcovReq2(t, e, "b@example.com"); code != 502 {
		t.Fatalf("mail failure: %d %v", code, body)
	}
	if len(e.srv.signupVerify.pending) != 0 {
		t.Fatal("pending code must be dropped after a send failure")
	}
	// Sign-up closed.
	e = newTestServer(t, func(c *Config) { c.Mailer = fm; c.SignupClosed = true })
	bcovFirstUser(t, e)
	if code, body := bcovReq2(t, e, "c@example.com"); code != 403 || body["code"] != "signupclosed" {
		t.Fatalf("closed: %d %v", code, body)
	}
}

func bcovReq2(t *testing.T, e *tenv, email string) (int, map[string]any) {
	t.Helper()
	return bcall(t, browser(t), "POST", e.ts.URL+"/api/auth/signup/code", map[string]string{"email": email})
}

// bcovFirstUser creates the first account directly in the index.
func bcovFirstUser(t *testing.T, e *tenv) {
	t.Helper()
	if _, err := e.srv.index.Create("first@example.com", store.RoleAdmin); err != nil {
		t.Fatal(err)
	}
}

func TestBCovSignupVerifyEdges(t *testing.T) {
	fm := &fakeMailer{}
	e := newTestServer(t, func(c *Config) { c.Mailer = fm })
	c := browser(t)
	verify := func(email, code string) (int, map[string]any) {
		return bcall(t, c, "POST", e.ts.URL+"/api/auth/signup/verify", map[string]string{"email": email, "code": code})
	}
	if code, body := verify("a@example.com", "123456"); code != 401 || body["code"] != "badcode" {
		t.Fatalf("no pending code: %d %v", code, body)
	}
	if code, _ := bcall(t, c, "POST", e.ts.URL+"/api/auth/signup/code", map[string]string{"email": "a@example.com"}); code != 200 {
		t.Fatal("code request failed")
	}
	good := mailedCode(t, fm, "a@example.com")
	wrong := "000000"
	if good == wrong {
		wrong = "111111"
	}
	for i := 1; i < signupCodeTries; i++ {
		code, body := verify("a@example.com", wrong)
		if code != 401 || !strings.Contains(body["error"].(string), "attempt(s) left") {
			t.Fatalf("wrong code %d: %d %v", i, code, body)
		}
	}
	// The last wrong attempt burns the code, even the correct one is refused.
	if code, body := verify("a@example.com", wrong); code != 401 || !strings.Contains(body["error"].(string), "too many wrong codes") {
		t.Fatalf("last attempt: %d %v", code, body)
	}
	if code, _ := verify("a@example.com", good); code != 401 {
		t.Fatalf("burnt code accepted: %d", code)
	}
	// An expired code.
	e.srv.signupVerify.mu.Lock()
	e.srv.signupVerify.pending["b@example.com"] = &signupPending{codeHash: "x", codeExp: time.Now().Add(-time.Minute)}
	e.srv.signupVerify.mu.Unlock()
	if code, body := verify("b@example.com", "123456"); code != 401 || !strings.Contains(body["error"].(string), "expired") {
		t.Fatalf("expired: %d %v", code, body)
	}
	// sweep drops entries that are expired in both respects.
	e.srv.signupVerify.mu.Lock()
	e.srv.signupVerify.sweep(time.Now())
	n := len(e.srv.signupVerify.pending)
	e.srv.signupVerify.mu.Unlock()
	if n != 0 {
		t.Fatalf("sweep left %d entries", n)
	}
	// Too many failures from one address.
	for i := 0; i < signupVerifyBadIP; i++ {
		e.srv.signupVerify.badIP.add("127.0.0.1", time.Hour)
	}
	if code, body := verify("a@example.com", good); code != 429 {
		t.Fatalf("bad-IP limit: %d %v", code, body)
	}
}

func TestBCovHostStatusAndStatsEdges(t *testing.T) {
	e := newEnv(t)
	for _, p := range []string{"/api/hoststatus", "/api/hoststats"} {
		if code, _ := bcovPost(t, e, e.c, p, "{"); code != 400 {
			t.Errorf("bad JSON on %s: %d", p, code)
		}
	}
	// A cancelled context reads as a timeout; port 0 means 22.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	st := checkTCP(ctx, store.Host{Meta: store.Meta{ID: "h"}, Address: "127.0.0.1"})
	if st.Up == nil || *st.Up || st.Error != "timeout" {
		t.Fatalf("cancelled: %+v", st)
	}
	// More memory available than installed never gives a negative figure.
	if s := parseStats("memtotal=100\nmemavail=200\n"); s.MemUsed != 0 || s.MemTotal != 100*1024 {
		t.Fatalf("mem: %+v", s)
	}
}
