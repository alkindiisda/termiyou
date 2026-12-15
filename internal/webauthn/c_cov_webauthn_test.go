package webauthn

import (
	"bytes"
	"errors"
	"testing"

	"termiyou/internal/webauthn/webauthntest"
)

func ccovRSAKey(n, e []byte) []byte {
	items := [][]byte{
		webauthntest.EncInt(1), webauthntest.EncInt(3),
		webauthntest.EncInt(3), webauthntest.EncInt(-257),
	}
	if n != nil {
		items = append(items, webauthntest.EncInt(-1), webauthntest.EncBytes(n))
	}
	if e != nil {
		items = append(items, webauthntest.EncInt(-2), webauthntest.EncBytes(e))
	}
	return webauthntest.EncMap(items...)
}

func TestCCovParseOriginRejectsOtherSchemes(t *testing.T) {
	for _, o := range []string{"ftp://example.com", "ws://localhost", "file://localhost"} {
		if _, _, err := parseOrigin(o); !errors.Is(err, ErrInvalid) {
			t.Errorf("parseOrigin(%q) = %v, want ErrInvalid", o, err)
		}
	}
}

func TestCCovParseCOSEKeyRSAErrors(t *testing.T) {
	good := bytes.Repeat([]byte{0xFF}, 256) // a 2048 bit modulus
	for name, key := range map[string][]byte{
		"no modulus":        ccovRSAKey(nil, []byte{1, 0, 1}),
		"no exponent":       ccovRSAKey(good, nil),
		"empty exponent":    ccovRSAKey(good, []byte{}),
		"exponent too long": ccovRSAKey(good, []byte{1, 0, 0, 0, 1}),
		"modulus too long":  ccovRSAKey(bytes.Repeat([]byte{0xFF}, 1025), []byte{1, 0, 1}),
		"small modulus":     ccovRSAKey(bytes.Repeat([]byte{0xFF}, 64), []byte{1, 0, 1}),
		"even exponent":     ccovRSAKey(good, []byte{1, 0, 0}),
		"exponent one":      ccovRSAKey(good, []byte{1}),
		"huge exponent":     ccovRSAKey(good, []byte{0xFF, 0xFF, 0xFF, 0xFF}),
	} {
		if _, _, err := parseCOSEKey(key); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
	if _, pub, err := parseCOSEKey(ccovRSAKey(good, []byte{1, 0, 1})); err != nil || pub == nil {
		t.Errorf("a 2048 bit key with e=65537 must parse: %v", err)
	}
}
