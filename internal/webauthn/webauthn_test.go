package webauthn_test

import (
	"bytes"
	"errors"
	"math/rand"
	"testing"

	"termiyou/internal/webauthn"
	"termiyou/internal/webauthn/webauthntest"
)

const (
	regChal   = "cmVnaXN0ZXItY2hhbGxlbmdl"
	loginChal = "bG9naW4tY2hhbGxlbmdl"
)

func register(t *testing.T, a *webauthntest.Authenticator, tw webauthntest.Tweak) *webauthn.Credential {
	t.Helper()
	cd, att := a.Register(regChal, tw)
	c, err := webauthn.ParseRegistration(cd, att, regChal, a.CredID)
	if err != nil {
		t.Fatalf("registration refused: %v", err)
	}
	return c
}

func TestRegistrationSuccess(t *testing.T) {
	a := webauthntest.New()
	c := register(t, a, webauthntest.Tweak{})
	if c.Alg != webauthn.AlgES256 || c.RPID != webauthntest.DefaultRPID || c.Origin != webauthntest.DefaultOrigin {
		t.Fatalf("credential: %+v", c)
	}
	if !bytes.Equal(c.ID, a.CredID) || !bytes.Equal(c.PublicKey, a.COSEKey(webauthntest.Tweak{})) {
		t.Fatal("id or public key differ")
	}
}

func TestRegistrationLocalhostHTTP(t *testing.T) {
	a := webauthntest.New()
	c := register(t, a, webauthntest.Tweak{Origin: "http://localhost:8080", RPID: "localhost"})
	if c.RPID != "localhost" || c.Origin != "http://localhost:8080" {
		t.Fatalf("credential: %+v", c)
	}
}

func TestRegistrationRejects(t *testing.T) {
	a := webauthntest.New()
	cases := []struct {
		name string
		tw   webauthntest.Tweak
		chal string
		id   []byte
	}{
		{"wrong type", webauthntest.Tweak{Type: "webauthn.get"}, regChal, a.CredID},
		{"wrong challenge", webauthntest.Tweak{}, "b3RoZXI", a.CredID},
		{"empty challenge", webauthntest.Tweak{}, "", a.CredID},
		{"http origin", webauthntest.Tweak{Origin: "http://termiyou.example"}, regChal, a.CredID},
		{"ipv4 origin", webauthntest.Tweak{Origin: "https://192.0.2.1", RPID: "192.0.2.1"}, regChal, a.CredID},
		{"ipv6 origin", webauthntest.Tweak{Origin: "https://[2001:db8::1]:8443", RPID: "2001:db8::1"}, regChal, a.CredID},
		{"origin with path", webauthntest.Tweak{Origin: "https://termiyou.example/app"}, regChal, a.CredID},
		{"origin with userinfo", webauthntest.Tweak{Origin: "https://user@termiyou.example"}, regChal, a.CredID},
		{"bad rpIdHash", webauthntest.Tweak{RPID: "evil.example"}, regChal, a.CredID},
		{"no user verification", webauthntest.Tweak{NoUV: true}, regChal, a.CredID},
		{"no user presence", webauthntest.Tweak{NoUP: true}, regChal, a.CredID},
		{"no attested data flag", webauthntest.Tweak{NoAT: true}, regChal, a.CredID},
		{"credential id mismatch", webauthntest.Tweak{}, regChal, []byte("another credential id")},
		{"empty credential id", webauthntest.Tweak{}, regChal, nil},
		{"truncated authData", webauthntest.Tweak{Truncate: 30}, regChal, a.CredID},
		{"truncated after flags", webauthntest.Tweak{Truncate: 40}, regChal, a.CredID},
		{"truncated credential id", webauthntest.Tweak{Truncate: 60}, regChal, a.CredID},
		{"truncated key", webauthntest.Tweak{Truncate: 55 + 32 + 10}, regChal, a.CredID},
		{"off-curve point", webauthntest.Tweak{BadPoint: true}, regChal, a.CredID},
		{"huge credential id length", webauthntest.Tweak{CredIDLen: 60000}, regChal, a.CredID},
		{"credential id length past the data", webauthntest.Tweak{CredIDLen: 1000}, regChal, a.CredID},
	}
	for _, c := range cases {
		cd, att := a.Register(regChal, c.tw)
		if _, err := webauthn.ParseRegistration(cd, att, c.chal, c.id); !errors.Is(err, webauthn.ErrInvalid) {
			t.Fatalf("%s: err = %v", c.name, err)
		}
	}
}

func TestRegistrationRejectsMalformedObjects(t *testing.T) {
	a := webauthntest.New()
	cd, att := a.Register(regChal, webauthntest.Tweak{})
	bad := map[string][]byte{
		"empty":            nil,
		"not a map":        webauthntest.EncInt(5),
		"no authData":      webauthntest.EncMap(webauthntest.EncText("fmt"), webauthntest.EncText("none")),
		"authData is text": webauthntest.EncMap(webauthntest.EncText("authData"), webauthntest.EncText("x")),
		"huge length":      {0xa1, 0x68, 'a', 'u', 't', 'h', 'D', 'a', 't', 'a', 0x5a, 0xff, 0xff, 0xff, 0xff},
		"trailing bytes":   append(append([]byte(nil), att...), 0x00),
		"too large":        bytes.Repeat([]byte{0}, 9000),
	}
	for name, obj := range bad {
		if _, err := webauthn.ParseRegistration(cd, obj, regChal, a.CredID); !errors.Is(err, webauthn.ErrInvalid) {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
	if _, err := webauthn.ParseRegistration([]byte("not json"), att, regChal, a.CredID); !errors.Is(err, webauthn.ErrInvalid) {
		t.Fatalf("bad client data: %v", err)
	}
	if _, err := webauthn.ParseRegistration(bytes.Repeat([]byte(" "), 5000), att, regChal, a.CredID); !errors.Is(err, webauthn.ErrInvalid) {
		t.Fatalf("large client data: %v", err)
	}
}

func TestAssertionSuccess(t *testing.T) {
	a := webauthntest.New()
	c := register(t, a, webauthntest.Tweak{})
	cd, ad, sig := a.Assert(loginChal, webauthntest.Tweak{})
	if err := webauthn.VerifyAssertion(c, cd, ad, sig, loginChal); err != nil {
		t.Fatalf("assertion refused: %v", err)
	}
}

func TestAssertionRejects(t *testing.T) {
	a := webauthntest.New()
	c := register(t, a, webauthntest.Tweak{})
	other := webauthntest.New()

	cases := []struct {
		name string
		tw   webauthntest.Tweak
		chal string
	}{
		{"wrong challenge", webauthntest.Tweak{}, "b3RoZXI"},
		{"wrong type", webauthntest.Tweak{Type: "webauthn.create"}, loginChal},
		{"wrong origin", webauthntest.Tweak{Origin: "https://evil.example"}, loginChal},
		{"wrong rpIdHash", webauthntest.Tweak{RPID: "evil.example"}, loginChal},
		{"no user verification", webauthntest.Tweak{NoUV: true}, loginChal},
		{"no user presence", webauthntest.Tweak{NoUP: true}, loginChal},
		{"truncated authData", webauthntest.Tweak{Truncate: 36}, loginChal},
	}
	for _, tc := range cases {
		cd, ad, sig := a.Assert(loginChal, tc.tw)
		if err := webauthn.VerifyAssertion(c, cd, ad, sig, tc.chal); !errors.Is(err, webauthn.ErrInvalid) {
			t.Fatalf("%s: err = %v", tc.name, err)
		}
	}

	cd, ad, sig := a.Assert(loginChal, webauthntest.Tweak{})
	flipped := append([]byte(nil), sig...)
	flipped[len(flipped)-1] ^= 0x01
	if err := webauthn.VerifyAssertion(c, cd, ad, flipped, loginChal); !errors.Is(err, webauthn.ErrInvalid) {
		t.Fatalf("flipped signature: %v", err)
	}
	if err := webauthn.VerifyAssertion(c, cd, ad, nil, loginChal); !errors.Is(err, webauthn.ErrInvalid) {
		t.Fatalf("missing signature: %v", err)
	}
	if err := webauthn.VerifyAssertion(c, cd, ad, bytes.Repeat([]byte{1}, 2000), loginChal); !errors.Is(err, webauthn.ErrInvalid) {
		t.Fatalf("huge signature: %v", err)
	}
	if err := webauthn.VerifyAssertion(nil, cd, ad, sig, loginChal); !errors.Is(err, webauthn.ErrInvalid) {
		t.Fatalf("nil credential: %v", err)
	}

	// A valid signature from a different key.
	cd2, ad2, sig2 := other.Assert(loginChal, webauthntest.Tweak{})
	if err := webauthn.VerifyAssertion(c, cd2, ad2, sig2, loginChal); !errors.Is(err, webauthn.ErrInvalid) {
		t.Fatalf("other key: %v", err)
	}

	// The signature covers the client data and the authenticator data.
	cd3, ad3, sig3 := a.Assert(loginChal, webauthntest.Tweak{})
	cd3 = append(bytes.TrimRight(cd3, "}"), []byte(`,"x":1}`)...)
	if err := webauthn.VerifyAssertion(c, cd3, ad3, sig3, loginChal); !errors.Is(err, webauthn.ErrInvalid) {
		t.Fatalf("changed client data: %v", err)
	}
	cd4, ad4, sig4 := a.Assert(loginChal, webauthntest.Tweak{})
	ad4 = append(ad4, 0x00)
	if err := webauthn.VerifyAssertion(c, cd4, ad4, sig4, loginChal); !errors.Is(err, webauthn.ErrInvalid) {
		t.Fatalf("changed authData: %v", err)
	}

	// A stored credential with a corrupt public key or algorithm never verifies.
	bad := *c
	bad.PublicKey = []byte{0xa0}
	if err := webauthn.VerifyAssertion(&bad, cd, ad, sig, loginChal); !errors.Is(err, webauthn.ErrInvalid) {
		t.Fatalf("corrupt key: %v", err)
	}
	bad = *c
	bad.Alg = webauthn.AlgRS256
	if err := webauthn.VerifyAssertion(&bad, cd, ad, sig, loginChal); !errors.Is(err, webauthn.ErrInvalid) {
		t.Fatalf("algorithm mismatch: %v", err)
	}
}

func TestRS256RoundTrip(t *testing.T) {
	a := webauthntest.NewRSA()
	c := register(t, a, webauthntest.Tweak{})
	if c.Alg != webauthn.AlgRS256 {
		t.Fatalf("alg = %d", c.Alg)
	}
	cd, ad, sig := a.Assert(loginChal, webauthntest.Tweak{})
	if err := webauthn.VerifyAssertion(c, cd, ad, sig, loginChal); err != nil {
		t.Fatalf("rs256 assertion refused: %v", err)
	}
	flipped := append([]byte(nil), sig...)
	flipped[0] ^= 0x01
	if err := webauthn.VerifyAssertion(c, cd, ad, flipped, loginChal); !errors.Is(err, webauthn.ErrInvalid) {
		t.Fatalf("flipped rs256 signature: %v", err)
	}
	cd2, ad2, sig2 := a.Assert(loginChal, webauthntest.Tweak{Origin: "https://evil.example"})
	if err := webauthn.VerifyAssertion(c, cd2, ad2, sig2, loginChal); !errors.Is(err, webauthn.ErrInvalid) {
		t.Fatalf("rs256 wrong origin: %v", err)
	}
}

// Nothing may panic on random, truncated or mutated input.
func TestNoPanicOnGarbage(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	a := webauthntest.New()
	cd, att := a.Register(regChal, webauthntest.Tweak{})
	c := register(t, a, webauthntest.Tweak{})
	acd, aad, asig := a.Assert(loginChal, webauthntest.Tweak{})

	for i := 0; i <= len(att); i++ {
		_, _ = webauthn.ParseRegistration(cd, att[:i], regChal, a.CredID)
	}
	for i := 0; i < 3000; i++ {
		m := append([]byte(nil), att...)
		for j := 0; j < 1+rng.Intn(4); j++ {
			m[rng.Intn(len(m))] = byte(rng.Intn(256))
		}
		_, _ = webauthn.ParseRegistration(cd, m, regChal, a.CredID)

		r := make([]byte, rng.Intn(200))
		rng.Read(r)
		_, _ = webauthn.ParseRegistration(cd, r, regChal, a.CredID)
		_ = webauthn.VerifyAssertion(c, acd, r, asig, loginChal)
		_ = webauthn.VerifyAssertion(c, r, aad, asig, loginChal)
		_ = webauthn.VerifyAssertion(c, acd, aad, r, loginChal)

		k := *c
		k.PublicKey = append([]byte(nil), c.PublicKey...)
		k.PublicKey[rng.Intn(len(k.PublicKey))] = byte(rng.Intn(256))
		_ = webauthn.VerifyAssertion(&k, acd, aad, asig, loginChal)
	}
}
