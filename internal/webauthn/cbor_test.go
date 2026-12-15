package webauthn

import (
	"bytes"
	"math/rand"
	"reflect"
	"testing"
)

func TestCBORDecodeValues(t *testing.T) {
	cases := []struct {
		name string
		in   []byte
		want any
		used int
	}{
		{"uint small", []byte{0x05}, int64(5), 1},
		{"uint 1 byte", []byte{0x18, 0xff}, int64(255), 2},
		{"uint 2 bytes", []byte{0x19, 0x01, 0x00}, int64(256), 3},
		{"neg small", []byte{0x20}, int64(-1), 1},
		{"neg -7", []byte{0x26}, int64(-7), 1},
		{"neg -257", []byte{0x39, 0x01, 0x00}, int64(-257), 3},
		{"bytes", []byte{0x43, 1, 2, 3}, []byte{1, 2, 3}, 4},
		{"text", []byte{0x62, 'h', 'i'}, "hi", 3},
		{"false", []byte{0xf4}, false, 1},
		{"true", []byte{0xf5}, true, 1},
		{"null", []byte{0xf6}, nil, 1},
		{"array", []byte{0x82, 0x01, 0x02}, []any{int64(1), int64(2)}, 3},
		{"map", []byte{0xa2, 0x01, 0x02, 0x61, 'a', 0x03}, map[any]any{int64(1): int64(2), "a": int64(3)}, 6},
		{"trailing data is not consumed", []byte{0x01, 0xff, 0xff}, int64(1), 1},
	}
	for _, c := range cases {
		got, n, err := decodeCBOR(c.in)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if n != c.used || !reflect.DeepEqual(got, c.want) {
			t.Fatalf("%s: got %#v (%d bytes), want %#v (%d bytes)", c.name, got, n, c.want, c.used)
		}
	}
}

func TestCBORRejects(t *testing.T) {
	deep := bytes.Repeat([]byte{0x81}, 20)
	deep = append(deep, 0x01)
	rejects := func(name string, in []byte) {
		t.Helper()
		if _, _, err := decodeCBOR(in); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
	rejects("empty", []byte{})
	rejects("truncated head", []byte{0x19, 0x01})
	rejects("truncated bytes", []byte{0x45, 1, 2})
	rejects("huge byte length", []byte{0x5b, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff})
	rejects("huge text length", []byte{0x7a, 0xff, 0xff, 0xff, 0xff})
	rejects("huge array length", []byte{0x9a, 0xff, 0xff, 0xff, 0xff})
	rejects("huge map length", []byte{0xba, 0xff, 0xff, 0xff, 0xff})
	rejects("uint above int64", []byte{0x1b, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff})
	rejects("neg above int64", []byte{0x3b, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff})
	rejects("indefinite bytes", []byte{0x5f, 0x41, 0x01, 0xff})
	rejects("indefinite array", []byte{0x9f, 0x01, 0xff})
	rejects("indefinite map", []byte{0xbf, 0xff})
	rejects("reserved info", []byte{0x1c})
	rejects("tag", []byte{0xc1, 0x01})
	rejects("float16", []byte{0xf9, 0x3c, 0x00})
	rejects("float64", []byte{0xfb, 0, 0, 0, 0, 0, 0, 0, 0})
	rejects("undefined", []byte{0xf7})
	rejects("break", []byte{0xff})
	rejects("array with missing item", []byte{0x82, 0x01})
	rejects("map with missing value", []byte{0xa1, 0x01})
	rejects("map with array key", []byte{0xa1, 0x80, 0x01})
	rejects("duplicate map key", []byte{0xa2, 0x01, 0x02, 0x01, 0x03})
	rejects("too deep", deep)
}

func TestCBORDepthLimit(t *testing.T) {
	ok := bytes.Repeat([]byte{0x81}, maxCBORDepth)
	ok = append(ok, 0x01)
	if _, _, err := decodeCBOR(ok); err != nil {
		t.Fatalf("depth %d rejected: %v", maxCBORDepth, err)
	}
	bad := bytes.Repeat([]byte{0x81}, maxCBORDepth+1)
	bad = append(bad, 0x01)
	if _, _, err := decodeCBOR(bad); err == nil {
		t.Fatal("deeper than the limit accepted")
	}
}

// The decoder must return errors, never panic, on random and truncated input.
func TestCBORNoPanic(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	valid := []byte{0xa3, 0x01, 0x02, 0x61, 'a', 0x43, 1, 2, 3, 0x03, 0x82, 0x20, 0xf5}
	for i := 0; i < 20000; i++ {
		b := make([]byte, rng.Intn(64))
		rng.Read(b)
		_, _, _ = decodeCBOR(b)
	}
	for i := 0; i <= len(valid); i++ {
		_, _, _ = decodeCBOR(valid[:i])
	}
	for i := 0; i < 5000; i++ {
		b := append([]byte(nil), valid...)
		b[rng.Intn(len(b))] = byte(rng.Intn(256))
		_, _, _ = decodeCBOR(b)
	}
}
