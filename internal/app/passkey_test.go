package app

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"termiyou/internal/store"
	"termiyou/internal/webauthn/webauthntest"
)

const pkSecret = "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"

func b64u(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func pkID(a *webauthntest.Authenticator) string { return b64u(a.CredID) }

// pkEnroll runs the enrolment flow with the software authenticator and
// returns the status code and body of the final request.
func pkEnroll(t *testing.T, e *tenv, c *http.Client, a *webauthntest.Authenticator, key, name, secret string, tw webauthntest.Tweak) (int, map[string]any) {
	t.Helper()
	code, opt := bcall(t, c, "POST", e.ts.URL+"/api/account/passkeys/options", map[string]string{})
	if code != 200 {
		return code, opt
	}
	chal, _ := opt["challenge"].(string)
	cd, att := a.Register(chal, tw)
	return bcall(t, c, "POST", e.ts.URL+"/api/account/passkeys", map[string]string{
		"key": key, "id": pkID(a), "name": name, "secret": secret, "challenge": chal,
		"clientDataJSON": b64u(cd), "attestationObject": b64u(att),
	})
}

// pkLoginReq builds a login body. A fresh challenge is requested for
// challengeEmail (the login email when empty).
func pkLoginReq(t *testing.T, e *tenv, a *webauthntest.Authenticator, email, challengeEmail, secret string, tw webauthntest.Tweak) map[string]string {
	t.Helper()
	if challengeEmail == "" {
		challengeEmail = email
	}
	_, opt := bcall(t, browser(t), "POST", e.ts.URL+"/api/auth/passkey/options", map[string]string{"email": challengeEmail})
	chal, _ := opt["challenge"].(string)
	cd, ad, sig := a.Assert(chal, tw)
	return map[string]string{
		"email": email, "id": pkID(a), "secret": secret, "challenge": chal,
		"clientDataJSON": b64u(cd), "authenticatorData": b64u(ad), "signature": b64u(sig),
	}
}

func pkDo(t *testing.T, e *tenv, body map[string]string) (int, map[string]any, bool) {
	t.Helper()
	bc := browser(t)
	code, out := bcall(t, bc, "POST", e.ts.URL+"/api/auth/passkey/login", body)
	ok := false
	if code == 200 {
		c2, _ := bcall(t, bc, "GET", e.ts.URL+"/api/account/passkeys", nil)
		ok = c2 == 200
	}
	return code, out, ok
}

func TestPasskeyEnrollAndLogin(t *testing.T) {
	e := newTestServer(t, nil)
	c, recovery := e.signupCode("pk", "correct horse battery")
	u := e.ts.URL
	a := webauthntest.New()
	none := webauthntest.Tweak{}

	if code, _ := bcall(t, browser(t), "POST", u+"/api/account/passkeys/options", map[string]string{}); code != 401 {
		t.Fatalf("anonymous options: %d", code)
	}
	if code, _ := bcall(t, browser(t), "POST", u+"/api/account/passkeys", map[string]string{"key": "correct horse battery", "id": pkID(a), "secret": pkSecret}); code != 401 {
		t.Fatalf("anonymous enroll: %d", code)
	}
	if code, _ := pkEnroll(t, e, c, a, "wrong wrong wrong", "Phone", pkSecret, none); code != 401 {
		t.Fatalf("enroll with wrong key: %d", code)
	}
	if code, b := pkEnroll(t, e, c, a, "correct horse battery", "Phone", pkSecret, webauthntest.Tweak{Origin: "https://203.0.113.5"}); code != 400 {
		t.Fatalf("enroll with IP origin: %d %v", code, b)
	}
	if code, b := pkEnroll(t, e, c, a, "correct horse battery", "Phone", pkSecret, webauthntest.Tweak{NoUV: true}); code != 400 {
		t.Fatalf("enroll without UV: %d %v", code, b)
	}
	if code, b := pkEnroll(t, e, c, a, "correct horse battery", "Phone", "short", none); code != 400 {
		t.Fatalf("bad secret accepted: %d %v", code, b)
	}
	if code, _ := bcall(t, browser(t), "POST", u+"/api/account/passkeys", nil); code != 401 {
		t.Fatalf("anonymous: %d", code)
	}

	// Replayed registration challenge.
	_, opt := bcall(t, c, "POST", u+"/api/account/passkeys/options", map[string]string{})
	chal, _ := opt["challenge"].(string)
	if user, _ := opt["user"].(map[string]any); user == nil || user["name"] != em("pk") {
		t.Fatalf("reg options user: %v", opt)
	}
	cd, att := a.Register(chal, none)
	body := map[string]string{"key": "correct horse battery", "id": pkID(a), "name": "Phone", "secret": pkSecret, "challenge": chal, "clientDataJSON": b64u(cd), "attestationObject": b64u(att)}
	if code, b := bcall(t, c, "POST", u+"/api/account/passkeys", body); code != 200 {
		t.Fatalf("enroll: %d %v", code, b)
	}
	if code, _ := bcall(t, c, "POST", u+"/api/account/passkeys", body); code != 400 {
		t.Fatalf("replayed registration challenge: %d", code)
	}
	// A wrong attestation challenge is rejected.
	_, opt = bcall(t, c, "POST", u+"/api/account/passkeys/options", map[string]string{})
	if ex, _ := opt["exclude"].([]any); len(ex) != 1 {
		t.Fatalf("exclude list: %v", opt)
	}
	chal2, _ := opt["challenge"].(string)
	b2 := webauthntest.New()
	cd, att = b2.Register(chal, none)
	if code, _ := bcall(t, c, "POST", u+"/api/account/passkeys", map[string]string{"key": "correct horse battery", "id": pkID(b2), "secret": pkSecret, "challenge": chal2, "clientDataJSON": b64u(cd), "attestationObject": b64u(att)}); code != 400 {
		t.Fatalf("attestation for another challenge: %d", code)
	}

	_, b := bcall(t, c, "GET", u+"/api/account/passkeys", nil)
	if l, _ := b["passkeys"].([]any); len(l) != 1 {
		t.Fatalf("list: %v", b)
	}

	// Options: same shape for known and unknown users, both with a challenge.
	_, b = bcall(t, browser(t), "POST", u+"/api/auth/passkey/options", map[string]string{"email": em("pk")})
	if l, _ := b["credentials"].([]any); len(l) != 1 || b["challenge"] == "" || b["challenge"] == nil {
		t.Fatalf("options: %v", b)
	}
	_, b = bcall(t, browser(t), "POST", u+"/api/auth/passkey/options", map[string]string{"email": em("nobody")})
	if l, ok := b["credentials"].([]any); !ok || len(l) != 0 || b["challenge"] == nil || b["challenge"] == "" {
		t.Fatalf("unknown options: %v", b)
	}

	// Valid assertion plus PRF secret.
	if code, body, ok := pkDo(t, e, pkLoginReq(t, e, a, em("pk"), "", pkSecret, none)); code != 200 || !ok {
		t.Fatalf("passkey login: %d %v session=%v", code, body, ok)
	}

	// Key change and recovery keep the passkey working.
	if code, b := bcall(t, c, "POST", u+"/api/account/key", map[string]string{"current": "correct horse battery", "new": "another long key here"}); code != 200 {
		t.Fatalf("key change: %d %v", code, b)
	}
	if code, _, ok := pkDo(t, e, pkLoginReq(t, e, a, em("pk"), "", pkSecret, none)); code != 200 || !ok {
		t.Fatalf("login after key change: %d", code)
	}
	if code, b := bcall(t, browser(t), "POST", u+"/api/auth/recover", map[string]string{"email": em("pk"), "recoveryCode": recovery, "newKey": "third long key value"}); code != 200 {
		t.Fatalf("recover: %d %v", code, b)
	}
	if code, _, ok := pkDo(t, e, pkLoginReq(t, e, a, em("pk"), "", pkSecret, none)); code != 200 || !ok {
		t.Fatalf("login after recovery: %d", code)
	}

	// Delete (recovery ended the old session, so sign in with the passkey).
	c = browser(t)
	if code, _ := bcall(t, c, "POST", u+"/api/auth/passkey/login", pkLoginReq(t, e, a, em("pk"), "", pkSecret, none)); code != 200 {
		t.Fatalf("relogin: %d", code)
	}
	if code, _ := bcall(t, c, "DELETE", u+"/api/account/passkeys/"+pkID(a), nil); code != 200 {
		t.Fatalf("delete: %d", code)
	}
	if code, _ := bcall(t, c, "DELETE", u+"/api/account/passkeys/"+pkID(a), nil); code != 404 {
		t.Fatalf("second delete: %d", code)
	}
	if code, _, _ := pkDo(t, e, pkLoginReq(t, e, a, em("pk"), "", pkSecret, none)); code != 401 {
		t.Fatalf("login after delete: %d", code)
	}
}

func TestPasskeyLoginRejections(t *testing.T) {
	e := newTestServer(t, nil)
	c := e.signup("pk3", "correct horse battery")
	a := webauthntest.New()
	if code, b := pkEnroll(t, e, c, a, "correct horse battery", "Phone", pkSecret, webauthntest.Tweak{}); code != 200 {
		t.Fatalf("enroll: %d %v", code, b)
	}
	other := webauthntest.New()
	wrongSecret := strings.Repeat("ab", 32)
	type tc struct {
		name string
		req  func() map[string]string
	}
	cases := []tc{
		{"wrong PRF secret", func() map[string]string {
			return pkLoginReq(t, e, a, em("pk3"), "", wrongSecret, webauthntest.Tweak{})
		}},
		{"signature by another key", func() map[string]string {
			r := pkLoginReq(t, e, a, em("pk3"), "", pkSecret, webauthntest.Tweak{})
			cd, ad, sig := other.Assert(r["challenge"], webauthntest.Tweak{})
			r["clientDataJSON"], r["authenticatorData"], r["signature"] = b64u(cd), b64u(ad), b64u(sig)
			return r
		}},
		{"flipped signature byte", func() map[string]string {
			r := pkLoginReq(t, e, a, em("pk3"), "", pkSecret, webauthntest.Tweak{})
			sig, _ := b64uDecode(r["signature"])
			sig[len(sig)-1] ^= 1
			r["signature"] = b64u(sig)
			return r
		}},
		{"missing signature", func() map[string]string {
			r := pkLoginReq(t, e, a, em("pk3"), "", pkSecret, webauthntest.Tweak{})
			r["signature"] = ""
			return r
		}},
		{"wrong origin", func() map[string]string {
			return pkLoginReq(t, e, a, em("pk3"), "", pkSecret, webauthntest.Tweak{Origin: "https://evil.example"})
		}},
		{"wrong RP ID", func() map[string]string {
			return pkLoginReq(t, e, a, em("pk3"), "", pkSecret, webauthntest.Tweak{RPID: "evil.example"})
		}},
		{"missing UP flag", func() map[string]string {
			return pkLoginReq(t, e, a, em("pk3"), "", pkSecret, webauthntest.Tweak{NoUP: true})
		}},
		{"missing UV flag", func() map[string]string {
			return pkLoginReq(t, e, a, em("pk3"), "", pkSecret, webauthntest.Tweak{NoUV: true})
		}},
		{"wrong type", func() map[string]string {
			return pkLoginReq(t, e, a, em("pk3"), "", pkSecret, webauthntest.Tweak{Type: "webauthn.create"})
		}},
		{"challenge issued for another email", func() map[string]string {
			return pkLoginReq(t, e, a, em("pk3"), em("nobody"), pkSecret, webauthntest.Tweak{})
		}},
		{"unknown challenge", func() map[string]string {
			r := pkLoginReq(t, e, a, em("pk3"), "", pkSecret, webauthntest.Tweak{})
			cd, ad, sig := a.Assert("not-issued", webauthntest.Tweak{})
			r["challenge"] = "not-issued"
			r["clientDataJSON"], r["authenticatorData"], r["signature"] = b64u(cd), b64u(ad), b64u(sig)
			return r
		}},
		{"unknown user", func() map[string]string {
			return pkLoginReq(t, e, a, em("nobody"), "", pkSecret, webauthntest.Tweak{})
		}},
		{"unknown credential", func() map[string]string {
			return pkLoginReq(t, e, other, em("pk3"), "", pkSecret, webauthntest.Tweak{})
		}},
		{"no assertion fields", func() map[string]string {
			return map[string]string{"email": em("pk3"), "id": pkID(a), "secret": pkSecret}
		}},
	}
	var first map[string]any
	for _, c := range cases {
		// A fresh server per case keeps the shared lockout out of the way.
		e = newTestServer(t, nil)
		cl := e.signup("pk3", "correct horse battery")
		a = webauthntest.New()
		other = webauthntest.New()
		if code, b := pkEnroll(t, e, cl, a, "correct horse battery", "Phone", pkSecret, webauthntest.Tweak{}); code != 200 {
			t.Fatalf("enroll: %d %v", code, b)
		}
		code, body, _ := pkDo(t, e, c.req())
		if code != 401 {
			t.Fatalf("%s: got %d %v, want 401", c.name, code, body)
		}
		if first == nil {
			first = body
		} else if fmt.Sprint(body) != fmt.Sprint(first) {
			t.Fatalf("%s: body differs: %v vs %v", c.name, body, first)
		}
	}
}

func TestPasskeyReplayedAndExpiredChallenge(t *testing.T) {
	e := newTestServer(t, nil)
	c := e.signup("pk4", "correct horse battery")
	a := webauthntest.New()
	if code, b := pkEnroll(t, e, c, a, "correct horse battery", "Phone", pkSecret, webauthntest.Tweak{}); code != 200 {
		t.Fatalf("enroll: %d %v", code, b)
	}
	req := pkLoginReq(t, e, a, em("pk4"), "", pkSecret, webauthntest.Tweak{})
	if code, _, ok := pkDo(t, e, req); code != 200 || !ok {
		t.Fatalf("first use: %d", code)
	}
	if code, _, _ := pkDo(t, e, req); code != 401 {
		t.Fatalf("replayed assertion: %d", code)
	}
	// Expired challenge: age the stored entry.
	req = pkLoginReq(t, e, a, em("pk4"), "", pkSecret, webauthntest.Tweak{})
	e.srv.pkChal.mu.Lock()
	v := e.srv.pkChal.m[req["challenge"]]
	v.expires = time.Now().Add(-time.Second)
	e.srv.pkChal.m[req["challenge"]] = v
	e.srv.pkChal.mu.Unlock()
	if code, _, _ := pkDo(t, e, req); code != 401 {
		t.Fatalf("expired challenge: %d", code)
	}
}

func TestPasskeyLegacyEntryCannotLogIn(t *testing.T) {
	e := newTestServer(t, nil)
	c := e.signup("pk5", "correct horse battery")
	a := webauthntest.New()
	if code, b := pkEnroll(t, e, c, a, "correct horse battery", "Phone", pkSecret, webauthntest.Tweak{}); code != 200 {
		t.Fatalf("enroll: %d %v", code, b)
	}
	keys, err := e.srv.loadKeys(em("pk5"))
	if err != nil {
		t.Fatal(err)
	}
	keys.Passkeys[0].PublicKey = nil
	if err := e.srv.saveKeys(em("pk5"), keys); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := pkDo(t, e, pkLoginReq(t, e, a, em("pk5"), "", pkSecret, webauthntest.Tweak{})); code != 401 {
		t.Fatalf("legacy login: %d", code)
	}
	_, b := bcall(t, browser(t), "POST", e.ts.URL+"/api/auth/passkey/options", map[string]string{"email": em("pk5")})
	if l, _ := b["credentials"].([]any); len(l) != 0 {
		t.Fatalf("legacy credential listed: %v", b)
	}
}

func TestPasskeyLoginSharesLockout(t *testing.T) {
	e := newTestServer(t, nil)
	c := e.signup("pk2", "correct horse battery")
	a := webauthntest.New()
	if code, b := pkEnroll(t, e, c, a, "correct horse battery", "Phone", pkSecret, webauthntest.Tweak{}); code != 200 {
		t.Fatalf("enroll: %d %v", code, b)
	}
	// Correct PRF secret but a bad signature counts as a failure.
	locked := false
	for i := 0; i < 30; i++ {
		r := pkLoginReq(t, e, a, em("pk2"), "", pkSecret, webauthntest.Tweak{})
		r["signature"] = b64u([]byte("bad"))
		code, _ := bcall(t, browser(t), "POST", e.ts.URL+"/api/auth/passkey/login", r)
		if code == 429 {
			locked = true
			break
		}
	}
	if !locked {
		t.Fatal("repeated bad assertions were never throttled")
	}
	// The same lockout blocks the key.
	if _, code, _ := e.login("pk2", "correct horse battery"); code != 429 {
		t.Fatalf("key login during lockout: %d", code)
	}
}

func TestKeysPasskeyWrap(t *testing.T) {
	k, master, _, err := store.CreateKeys("a long enough key")
	if err != nil {
		t.Fatal(err)
	}
	pk := store.PasskeyKey{PublicKey: []byte{1, 2, 3}, Alg: -7, RPID: "termiyou.example", Origin: "https://termiyou.example"}
	if err := k.AddPasskey(master, "id1", "Phone", pkSecret, pk); err != nil {
		t.Fatal(err)
	}
	if m, err := k.UnlockWithPasskey("id1", pkSecret); err != nil || m != master {
		t.Fatalf("roundtrip: %v", err)
	}
	if p, ok := k.Passkey("id1"); !ok || p.Alg != -7 || p.RPID != pk.RPID || p.Origin != pk.Origin || len(p.PublicKey) != 3 {
		t.Fatalf("stored credential: %+v %v", p, ok)
	}
	if _, err := k.UnlockWithPasskey("id1", strings.Repeat("ab", 32)); !errors.Is(err, store.ErrBadKey) {
		t.Fatalf("wrong secret: %v", err)
	}
	if _, err := k.UnlockWithPasskey("id2", pkSecret); !errors.Is(err, store.ErrBadKey) {
		t.Fatalf("wrong id: %v", err)
	}
	if err := k.AddPasskey(master, "id1", "x", "zz", pk); !errors.Is(err, store.ErrBadPasskey) {
		t.Fatalf("bad secret: %v", err)
	}
	if err := k.AddPasskey(master, "id9", "x", pkSecret, store.PasskeyKey{}); !errors.Is(err, store.ErrBadPasskey) {
		t.Fatalf("missing public key: %v", err)
	}
	if err := k.AddPasskey(master, "id1", "Again", pkSecret, pk); err != nil || len(k.Passkeys) != 1 {
		t.Fatal("same id must replace")
	}
	for i := 1; i < store.MaxPasskeys; i++ {
		if err := k.AddPasskey(master, fmt.Sprint("n", i), "", pkSecret, pk); err != nil {
			t.Fatal(err)
		}
	}
	if err := k.AddPasskey(master, "over", "", pkSecret, pk); !errors.Is(err, store.ErrTooManyPasskeys) {
		t.Fatalf("cap: %v", err)
	}
	// A legacy entry without a public key is absent.
	k.Passkeys[0].PublicKey = nil
	if k.HasPasskey(k.Passkeys[0].ID) {
		t.Fatal("legacy entry must be absent")
	}
	if _, err := k.UnlockWithPasskey(k.Passkeys[0].ID, pkSecret); !errors.Is(err, store.ErrBadKey) {
		t.Fatalf("legacy unlock: %v", err)
	}
	if !k.RemovePasskey("n1") || k.RemovePasskey("n1") {
		t.Fatal("remove")
	}
	// A keys.json without passkeys has no passkeys field and still loads.
	k.Passkeys = nil
	raw, _ := json.Marshal(k)
	if strings.Contains(string(raw), "passkeys") {
		t.Fatal("empty passkeys must be omitted")
	}
}
