package app

import (
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"termiyou/internal/store"
	"termiyou/internal/webauthn/webauthntest"
)

func TestBCovPasskeyChallengeStore(t *testing.T) {
	var c pkChallenges
	// Fill the store with live entries: no room left.
	c.m = map[string]pkChallenge{}
	for i := 0; i < pkChallengeCap; i++ {
		c.m["k"+strconv.Itoa(i)] = pkChallenge{expires: time.Now().Add(time.Minute)}
	}
	if _, ok := c.issue(pkLogin, "a"); ok {
		t.Fatal("a full store must refuse")
	}
	// Expired entries are purged to make room.
	for k, v := range c.m {
		v.expires = time.Now().Add(-time.Second)
		c.m[k] = v
	}
	ch, ok := c.issue(pkLogin, "a")
	if !ok || len(c.m) != 1 {
		t.Fatalf("purge: %v %d", ok, len(c.m))
	}
	if c.consume(ch, pkReg, "a") {
		t.Fatal("wrong purpose must fail")
	}
	if c.consume(ch, pkLogin, "a") {
		t.Fatal("a mismatching consume still consumes the challenge")
	}
	c.m["old"] = pkChallenge{expires: time.Now().Add(-time.Second)}
	c.sweep()
	if len(c.m) != 0 {
		t.Fatalf("sweep: %d left", len(c.m))
	}
}

func TestBCovPasskeyOptionsFailures(t *testing.T) {
	e, fp := bcovServer(t, nil)
	c := e.signup("a@example.com", bcovKey)
	post := func(cl *http.Client, path string, body any) (int, map[string]any) {
		return bcall(t, cl, "POST", e.ts.URL+path, body)
	}
	if code, _ := bcovPost(t, e, browser(t), "/api/auth/passkey/options", "{"); code != 400 {
		t.Fatalf("bad JSON: %d", code)
	}
	if code, _ := bcovPost(t, e, c, "/api/auth/passkey/login", "{"); code != 400 {
		t.Fatalf("bad JSON login: %d", code)
	}
	// Keys that cannot be read yield no credentials but still a challenge.
	fp.keysLoad.Store(true)
	code, body := post(browser(t), "/api/auth/passkey/options", map[string]string{"email": "a@example.com"})
	if code != 200 || body["challenge"] == "" {
		t.Fatalf("options with failing keys: %d %v", code, body)
	}
	if code, _ := post(c, "/api/account/passkeys/options", map[string]string{}); code != 500 {
		t.Fatalf("reg options with failing keys: %d", code)
	}
	if code, _ := bcall(t, c, "GET", e.ts.URL+"/api/account/passkeys", nil); code != 500 {
		t.Fatalf("list with failing keys: %d", code)
	}
	if code, _ := bcall(t, c, "DELETE", e.ts.URL+"/api/account/passkeys/x", nil); code != 500 {
		t.Fatalf("delete with failing keys: %d", code)
	}
	if code, _ := post(c, "/api/account/passkeys", map[string]string{"key": bcovKey}); code != 500 {
		t.Fatalf("add with failing keys: %d", code)
	}
	fp.keysLoad.Store(false)

	// A full challenge store throttles both option endpoints.
	e.srv.pkChal.mu.Lock()
	e.srv.pkChal.m = map[string]pkChallenge{}
	for i := 0; i < pkChallengeCap; i++ {
		e.srv.pkChal.m["k"+strconv.Itoa(i)] = pkChallenge{expires: time.Now().Add(time.Minute)}
	}
	e.srv.pkChal.mu.Unlock()
	if code, _ := post(browser(t), "/api/auth/passkey/options", map[string]string{"email": "a@example.com"}); code != 429 {
		t.Fatalf("full store, options: %d", code)
	}
	if code, _ := post(c, "/api/account/passkeys/options", map[string]string{}); code != 429 {
		t.Fatalf("full store, reg options: %d", code)
	}
	e.srv.pkChal.mu.Lock()
	e.srv.pkChal.m = nil
	e.srv.pkChal.mu.Unlock()

	// Per-IP rate limit.
	limited := false
	for i := 0; i < pkOptionsPerIP+2; i++ {
		if code, _ := post(c, "/api/account/passkeys/options", map[string]string{}); code == 429 {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("reg options never rate limited")
	}
	limited = false
	for i := 0; i < pkOptionsPerIP+2; i++ {
		if code, _ := post(browser(t), "/api/auth/passkey/options", map[string]string{"email": "x@example.com"}); code == 429 {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("options never rate limited")
	}
}

func TestBCovPasskeyLoginFailures(t *testing.T) {
	e, fp := bcovServer(t, nil)
	c := e.signup("a@example.com", bcovKey)
	a := webauthntest.New()
	if code, b := pkEnroll(t, e, c, a, bcovKey, "Phone", pkSecret, webauthntest.Tweak{}); code != 200 {
		t.Fatalf("enroll: %d %v", code, b)
	}
	login := func(req map[string]string) (int, map[string]any) {
		return bcall(t, browser(t), "POST", e.ts.URL+"/api/auth/passkey/login", req)
	}
	email := "a@example.com"

	// Undecodable fields are the same failure as any other.
	req := pkLoginReq(t, e, a, email, "", pkSecret, webauthntest.Tweak{})
	req["clientDataJSON"] = "!!not base64!!"
	if code, body := login(req); code != 401 || body["code"] != "badlogin" {
		t.Fatalf("bad base64: %d %v", code, body)
	}

	// keys.json unreadable: a storage error is reported, a missing file is not.
	req = pkLoginReq(t, e, a, email, "", pkSecret, webauthntest.Tweak{})
	fp.keysLoad.Store(true)
	if code, _ := login(req); code != 500 {
		t.Fatalf("keys load failure: %d", code)
	}
	fp.keysLoad.Store(false)
	req = pkLoginReq(t, e, a, email, "", pkSecret, webauthntest.Tweak{})
	kp := filepath.Join(e.root, "users", email, "keys.json")
	data, err := os.ReadFile(kp)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(kp); err != nil {
		t.Fatal(err)
	}
	if code, body := login(req); code != 401 || body["code"] != "badlogin" {
		t.Fatalf("missing keys: %d %v", code, body)
	}
	if err := os.WriteFile(kp, data, 0o600); err != nil {
		t.Fatal(err)
	}

	// The vault cannot be opened after a valid assertion.
	u, _ := e.srv.index.ByEmail(email)
	e.srv.dropUser(u.ID)
	req = pkLoginReq(t, e, a, email, "", pkSecret, webauthntest.Tweak{})
	fp.vaultLoad.Store(true)
	if code, _ := login(req); code != 500 {
		t.Fatalf("vault load failure: %d", code)
	}
	fp.vaultLoad.Store(false)

	// Lockout is shared with the key login.
	e.srv.failLimit = 1
	login(map[string]string{"email": email})
	req = pkLoginReq(t, e, a, email, "", pkSecret, webauthntest.Tweak{})
	if code, body := login(req); code != 429 {
		t.Fatalf("lockout: %d %v", code, body)
	}
}

func TestBCovPasskeyAddFailures(t *testing.T) {
	e, fp := bcovServer(t, nil)
	c := e.signup("a@example.com", bcovKey)
	e.srv.failLimit = 100
	if code, _ := bcovPost(t, e, c, "/api/account/passkeys", "{"); code != 400 {
		t.Fatalf("bad JSON: %d", code)
	}

	// Garbage registration data.
	a := webauthntest.New()
	_, opt := bcall(t, c, "POST", e.ts.URL+"/api/account/passkeys/options", map[string]string{})
	chal, _ := opt["challenge"].(string)
	if code, b := bcall(t, c, "POST", e.ts.URL+"/api/account/passkeys", map[string]string{
		"key": bcovKey, "id": pkID(a), "secret": pkSecret, "challenge": chal,
		"clientDataJSON": b64u([]byte("{}")), "attestationObject": b64u([]byte("x")),
	}); code != 400 {
		t.Fatalf("garbage attestation: %d %v", code, b)
	}

	// The keys file cannot be read the second time (under the lock).
	fp.keysLoadNth.Store(2)
	if code, b := pkEnroll(t, e, c, a, bcovKey, "Phone", pkSecret, webauthntest.Tweak{}); code != 500 {
		t.Fatalf("second keys load failure: %d %v", code, b)
	}
	// And the final write fails.
	_, opt = bcall(t, c, "POST", e.ts.URL+"/api/account/passkeys/options", map[string]string{})
	chal, _ = opt["challenge"].(string)
	cd, att := a.Register(chal, webauthntest.Tweak{})
	body := map[string]string{
		"key": bcovKey, "id": pkID(a), "name": "P", "secret": pkSecret, "challenge": chal,
		"clientDataJSON": b64u(cd), "attestationObject": b64u(att),
	}
	fp.keysSave.Store(true)
	if code, b := bcall(t, c, "POST", e.ts.URL+"/api/account/passkeys", body); code != 500 {
		t.Fatalf("keys save failure: %d %v", code, b)
	}
	fp.keysSave.Store(false)

	// Add and delete: save failure on delete.
	if code, b := pkEnroll(t, e, c, a, bcovKey, "Phone", pkSecret, webauthntest.Tweak{}); code != 200 {
		t.Fatalf("enroll: %d %v", code, b)
	}
	fp.keysSave.Store(true)
	if code, _ := bcall(t, c, "DELETE", e.ts.URL+"/api/account/passkeys/"+pkID(a), nil); code != 500 {
		t.Fatalf("delete with failing save: %d", code)
	}
	fp.keysSave.Store(false)

	// Throttled.
	e.srv.failLimit = 1
	e.srv.fails = map[string]*failState{}
	bcall(t, c, "POST", e.ts.URL+"/api/account/passkeys", map[string]string{"key": "wrong"})
	if code, _ := bcall(t, c, "POST", e.ts.URL+"/api/account/passkeys", map[string]string{"key": bcovKey}); code != 429 {
		t.Fatalf("throttle: %d", code)
	}
}

func TestBCovPasskeyTooMany(t *testing.T) {
	e := newTestServer(t, nil)
	c := e.signup("a@example.com", bcovKey)
	a := e.account("a@example.com")
	keys, err := e.srv.loadKeys(a.email)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < store.MaxPasskeys; i++ {
		pk := store.PasskeyKey{PublicKey: []byte{1}, Alg: -7, RPID: "localhost", Origin: "http://localhost"}
		if err := keys.AddPasskey(a.master, "id"+strconv.Itoa(i), "n", pkSecret, pk); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.srv.saveKeys(a.email, keys); err != nil {
		t.Fatal(err)
	}
	code, body := pkEnroll(t, e, c, webauthntest.New(), bcovKey, "Extra", pkSecret, webauthntest.Tweak{})
	if code != 400 {
		t.Fatalf("over the limit: %d %v", code, body)
	}
	bcovContains(t, body, "error", "too many passkeys")
}
