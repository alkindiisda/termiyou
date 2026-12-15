package webauthntest

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"testing"
)

func TestCBOREncoding(t *testing.T) {
	cases := []struct {
		got  []byte
		want string
	}{
		{EncInt(0), "00"},
		{EncInt(23), "17"},
		{EncInt(24), "1818"},
		{EncInt(255), "18ff"},
		{EncInt(256), "190100"},
		{EncInt(-1), "20"},
		{EncInt(-7), "26"},
		{EncInt(-257), "390100"},
		{EncBytes([]byte{1, 2}), "420102"},
		{EncText("fmt"), "63666d74"},
		{EncMap(), "a0"},
		{EncMap(EncInt(1), EncInt(2)), "a10102"},
	}
	for i, c := range cases {
		if h := hex.EncodeToString(c.got); h != c.want {
			t.Errorf("case %d: got %s, want %s", i, h, c.want)
		}
	}
	long := EncBytes(make([]byte, 300))
	if !bytes.HasPrefix(long, []byte{0x59, 0x01, 0x2c}) || len(long) != 303 {
		t.Errorf("300 byte string header: %x", long[:3])
	}
}

func rpHash(rpid string) []byte {
	h := sha256.Sum256([]byte(rpid))
	return h[:]
}

func TestRegisterLayout(t *testing.T) {
	a := New()
	cd, att := a.Register("chal", Tweak{})
	var c map[string]any
	if err := json.Unmarshal(cd, &c); err != nil {
		t.Fatal(err)
	}
	if c["type"] != "webauthn.create" || c["challenge"] != "chal" || c["origin"] != DefaultOrigin || c["crossOrigin"] != false {
		t.Fatalf("client data: %v", c)
	}
	ad := a.authData(Tweak{}, true)
	if !bytes.Contains(att, ad) {
		t.Fatal("attestation object must hold authData")
	}
	if !bytes.Equal(ad[:32], rpHash(DefaultRPID)) {
		t.Fatal("rpIdHash")
	}
	if ad[32] != 0x45 {
		t.Fatalf("flags %#x, want UP|UV|AT", ad[32])
	}
	n := int(binary.BigEndian.Uint16(ad[53:55]))
	if n != len(a.CredID) || !bytes.Equal(ad[55:55+n], a.CredID) {
		t.Fatal("credential id")
	}
	if !bytes.Equal(ad[55+n:], a.COSEKey(Tweak{})) {
		t.Fatal("COSE key must follow the credential id")
	}
}

func TestTweaks(t *testing.T) {
	a := New()
	cd, _ := a.Register("c", Tweak{Type: "webauthn.get", Origin: "https://evil.example"})
	var c map[string]any
	json.Unmarshal(cd, &c)
	if c["type"] != "webauthn.get" || c["origin"] != "https://evil.example" {
		t.Fatalf("client data tweaks: %v", c)
	}
	if ad := a.authData(Tweak{RPID: "other.example"}, false); !bytes.Equal(ad[:32], rpHash("other.example")) {
		t.Fatal("RPID tweak")
	}
	if f := (Tweak{NoUP: true, NoUV: true, NoAT: true}).flags(true); f != 0 {
		t.Fatalf("flags %#x, want 0", f)
	}
	if f := (Tweak{}).flags(false); f != 0x05 {
		t.Fatalf("assertion flags %#x, want UP|UV", f)
	}
	if ad := a.authData(Tweak{Truncate: 10}, true); len(ad) != 10 {
		t.Fatalf("truncate: %d", len(ad))
	}
	if ad := a.authData(Tweak{CredIDLen: 999}, true); binary.BigEndian.Uint16(ad[53:55]) != 999 {
		t.Fatal("CredIDLen tweak")
	}
	if bytes.Equal(a.COSEKey(Tweak{}), a.COSEKey(Tweak{BadPoint: true})) {
		t.Fatal("BadPoint must change the key")
	}
}

func TestAssertSignaturesVerify(t *testing.T) {
	for _, a := range []*Authenticator{New(), NewRSA()} {
		cd, ad, sig := a.Assert("chal", Tweak{})
		var c map[string]any
		json.Unmarshal(cd, &c)
		if c["type"] != "webauthn.get" {
			t.Fatalf("type %v", c["type"])
		}
		if len(ad) != 37 {
			t.Fatalf("assertion authData must be 37 bytes, got %d", len(ad))
		}
		ch := sha256.Sum256(cd)
		digest := sha256.Sum256(append(append([]byte(nil), ad...), ch[:]...))
		if a.RSA != nil {
			if err := rsa.VerifyPKCS1v15(&a.RSA.PublicKey, crypto.SHA256, digest[:], sig); err != nil {
				t.Fatalf("RSA signature: %v", err)
			}
		} else if !ecdsa.VerifyASN1(&a.EC.PublicKey, digest[:], sig) {
			t.Fatal("EC signature does not verify")
		}
		// A changed message must not verify.
		digest[0] ^= 1
		if a.RSA != nil {
			if rsa.VerifyPKCS1v15(&a.RSA.PublicKey, crypto.SHA256, digest[:], sig) == nil {
				t.Fatal("RSA signature verified a changed message")
			}
		} else if ecdsa.VerifyASN1(&a.EC.PublicKey, digest[:], sig) {
			t.Fatal("EC signature verified a changed message")
		}
	}
}

func TestCOSEKeyRSA(t *testing.T) {
	a := NewRSA()
	k := a.COSEKey(Tweak{})
	// kty 3 (RSA), alg -257 (RS256).
	if !bytes.HasPrefix(k, []byte{0xa4, 0x01, 0x03, 0x03, 0x39, 0x01, 0x00}) {
		t.Fatalf("RSA COSE key header: %x", k[:8])
	}
	if !bytes.Contains(k, a.RSA.N.Bytes()) {
		t.Fatal("modulus missing")
	}
}
