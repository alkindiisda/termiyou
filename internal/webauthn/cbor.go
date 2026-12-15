package webauthn

import (
	"errors"
	"math"
)

// A minimal CBOR decoder for WebAuthn attestation objects and COSE keys. It
// supports unsigned and negative integers (as int64), byte strings, text
// strings, arrays, maps, booleans and null. Indefinite lengths, tags, floats
// and other simple values are rejected. It never panics on malformed input.

const maxCBORDepth = 8

var errCBOR = errors.New("webauthn: malformed CBOR")

type cborDecoder struct {
	b   []byte
	pos int
}

// decodeCBOR decodes one item from the start of b and returns it with the
// number of bytes consumed. Maps decode to map[any]any with int64 or string
// keys, arrays to []any, byte strings to []byte, text to string.
func decodeCBOR(b []byte) (any, int, error) {
	d := &cborDecoder{b: b}
	v, err := d.item(0)
	if err != nil {
		return nil, 0, err
	}
	return v, d.pos, nil
}

// head reads the initial byte and its argument.
func (d *cborDecoder) head() (byte, uint64, error) {
	if d.pos >= len(d.b) {
		return 0, 0, errCBOR
	}
	ib := d.b[d.pos]
	d.pos++
	major := ib >> 5
	info := ib & 0x1f
	switch {
	case info < 24:
		return major, uint64(info), nil
	case info >= 28:
		// 28-30 are reserved and 31 is indefinite length or break.
		return 0, 0, errCBOR
	}
	n := 1 << (info - 24) // 1, 2, 4 or 8 bytes
	if len(d.b)-d.pos < n {
		return 0, 0, errCBOR
	}
	var v uint64
	for i := 0; i < n; i++ {
		v = v<<8 | uint64(d.b[d.pos+i])
	}
	d.pos += n
	return major, v, nil
}

func (d *cborDecoder) item(depth int) (any, error) {
	if depth > maxCBORDepth {
		return nil, errCBOR
	}
	start := d.pos
	major, val, err := d.head()
	if err != nil {
		return nil, err
	}
	switch major {
	case 0:
		if val > math.MaxInt64 {
			return nil, errCBOR
		}
		return int64(val), nil
	case 1:
		if val > math.MaxInt64 {
			return nil, errCBOR
		}
		return -1 - int64(val), nil
	case 2, 3:
		if val > uint64(len(d.b)-d.pos) {
			return nil, errCBOR
		}
		raw := d.b[d.pos : d.pos+int(val)]
		d.pos += int(val)
		if major == 2 {
			return append([]byte(nil), raw...), nil
		}
		return string(raw), nil
	case 4:
		// Every element takes at least one byte.
		if val > uint64(len(d.b)-d.pos) {
			return nil, errCBOR
		}
		out := make([]any, 0, int(val))
		for i := uint64(0); i < val; i++ {
			v, err := d.item(depth + 1)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case 5:
		// Every pair takes at least two bytes.
		if val > uint64(len(d.b)-d.pos)/2 {
			return nil, errCBOR
		}
		out := make(map[any]any, int(val))
		for i := uint64(0); i < val; i++ {
			k, err := d.item(depth + 1)
			if err != nil {
				return nil, err
			}
			switch k.(type) {
			case int64, string:
			default:
				return nil, errCBOR
			}
			if _, dup := out[k]; dup {
				return nil, errCBOR
			}
			v, err := d.item(depth + 1)
			if err != nil {
				return nil, err
			}
			out[k] = v
		}
		return out, nil
	case 7:
		// Simple values: only false, true and null. Floats (25-27) use the
		// same major type and are rejected here.
		switch d.b[start] & 0x1f {
		case 20:
			return false, nil
		case 21:
			return true, nil
		case 22:
			return nil, nil
		}
		return nil, errCBOR
	}
	// Major type 6 (tags) is not supported.
	return nil, errCBOR
}
