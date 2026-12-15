// Package recording writes terminal sessions as asciicast v2 files.
//
// Only terminal output is recorded (never keystrokes), so typed passwords are
// not captured. Files are always encrypted with
// AES-256-GCM in independently authenticated chunks, using a key derived with
// scrypt from the passphrase and a per-file random salt.
package recording

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/scrypt"
)

// ErrNoKey is returned when no encryption key is given.
var ErrNoKey = errors.New("encryption key required")

// MaxBytes is the default cap on recorded (plaintext) bytes per session.
const MaxBytes int64 = 20 << 20

const (
	magic        = "TERMIYOU-REC-ENC1\n"
	saltLen      = 16
	maxChunk     = 4 << 20
	flushEvery   = 2 * time.Second
	flushAtBytes = 64 << 10
)

func deriveKey(pass string, salt []byte) ([]byte, error) {
	return scrypt.Key([]byte(pass), salt, 1<<15, 8, 1, 32)
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func nonceFor(n int, counter uint64) []byte {
	nonce := make([]byte, n)
	binary.BigEndian.PutUint64(nonce[n-8:], counter)
	return nonce
}

// Recorder appends output events to a cast file. It is safe for concurrent use.
type Recorder struct {
	mu        sync.Mutex
	f         *os.File
	gcm       cipher.AEAD
	counter   uint64
	buf       bytes.Buffer
	carry     []byte // incomplete trailing UTF-8 sequence
	start     time.Time
	written   int64
	max       int64
	truncated bool
	closed    bool
	stop      chan struct{}
	done      chan struct{}
}

// Open creates the cast file at path (parent directories are created) and
// writes the header. max <= 0 selects MaxBytes.
func Open(path, passphrase string, cols, rows int, title string, max int64) (*Recorder, error) {
	if passphrase == "" {
		return nil, ErrNoKey
	}
	if max <= 0 {
		max = MaxBytes
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	r := &Recorder{f: f, start: time.Now(), max: max, stop: make(chan struct{}), done: make(chan struct{})}
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		err = errors.Join(err, f.Close())
		os.Remove(path)
		return nil, err
	}
	key, err := deriveKey(passphrase, salt)
	if err == nil {
		r.gcm, err = newGCM(key)
	}
	if err == nil {
		_, err = f.Write(append([]byte(magic), salt...))
	}
	if err != nil {
		err = errors.Join(err, f.Close())
		os.Remove(path)
		return nil, err
	}
	hdr, _ := json.Marshal(map[string]any{
		"version": 2, "width": cols, "height": rows,
		"timestamp": r.start.Unix(), "title": title,
		"env": map[string]string{"TERM": "xterm-256color"},
	})
	r.buf.Write(hdr)
	r.buf.WriteByte('\n')
	go r.loop()
	return r, nil
}

func (r *Recorder) loop() {
	defer close(r.done)
	t := time.NewTicker(flushEvery)
	defer t.Stop()
	for {
		select {
		case <-r.stop:
			return
		case <-t.C:
			r.mu.Lock()
			_ = r.flushLocked()
			r.mu.Unlock()
		}
	}
}

func (r *Recorder) event(kind, data string) {
	b, _ := json.Marshal(data)
	fmt.Fprintf(&r.buf, "[%.6f,%q,%s]\n", time.Since(r.start).Seconds(), kind, b)
}

// Write records p as output. It never returns an error so it cannot disturb
// the live session; after the size cap is hit further output is dropped.
func (r *Recorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.truncated {
		return len(p), nil
	}
	data := append(r.carry, p...)
	r.carry = nil
	// Keep an incomplete trailing multi-byte sequence for the next write.
	for i := 1; i < utf8.UTFMax && i <= len(data); i++ {
		c := data[len(data)-i]
		if utf8.RuneStart(c) {
			if c >= 0xC0 && !utf8.FullRune(data[len(data)-i:]) {
				r.carry = append([]byte(nil), data[len(data)-i:]...)
				data = data[:len(data)-i]
			}
			break
		}
	}
	if len(data) == 0 {
		return len(p), nil
	}
	if r.written+int64(len(data)) > r.max {
		r.truncated = true
		r.event("o", "\r\n[termiyou: recording stopped, size limit reached]\r\n")
		_ = r.flushLocked()
		return len(p), nil
	}
	r.written += int64(len(data))
	r.event("o", string(data))
	if r.buf.Len() >= flushAtBytes {
		_ = r.flushLocked()
	}
	return len(p), nil
}

// Resize records a terminal size change.
func (r *Recorder) Resize(cols, rows int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.truncated {
		return
	}
	r.event("r", fmt.Sprintf("%dx%d", cols, rows))
}

func (r *Recorder) flushLocked() error {
	if r.buf.Len() == 0 {
		return nil
	}
	data := r.buf.Bytes()
	r.buf = bytes.Buffer{}
	for len(data) > 0 {
		n := len(data)
		if n > maxChunk {
			n = maxChunk
		}
		sealed := r.gcm.Seal(nil, nonceFor(r.gcm.NonceSize(), r.counter), data[:n], nil)
		r.counter++
		var hdr [4]byte
		binary.BigEndian.PutUint32(hdr[:], uint32(len(sealed)))
		if _, err := r.f.Write(append(hdr[:], sealed...)); err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}

// Close flushes and closes the file and returns the file size in bytes.
func (r *Recorder) Close() (int64, error) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return 0, nil
	}
	r.closed = true
	close(r.stop)
	r.mu.Unlock()
	<-r.done
	r.mu.Lock()
	defer r.mu.Unlock()
	err := r.flushLocked()
	size := int64(0)
	if st, serr := r.f.Stat(); serr == nil {
		size = st.Size()
	}
	if cerr := r.f.Close(); err == nil {
		err = cerr
	}
	return size, err
}

// Truncated reports whether the size cap stopped the recording.
func (r *Recorder) Truncated() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.truncated
}

// ReadFile returns the plaintext cast stored at path, decrypting it.
func ReadFile(path, passphrase string) ([]byte, error) {
	if passphrase == "" {
		return nil, ErrNoKey
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	head := make([]byte, len(magic))
	n, _ := io.ReadFull(f, head)
	if string(head[:n]) != magic {
		return nil, errors.New("recording is not encrypted; restart Termiyou to migrate it")
	}
	salt := make([]byte, saltLen)
	if _, err := io.ReadFull(f, salt); err != nil {
		return nil, errors.New("corrupted recording")
	}
	key, err := deriveKey(passphrase, salt)
	if err != nil {
		return nil, err
	}
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	var counter uint64
	for {
		var hdr [4]byte
		if _, err := io.ReadFull(f, hdr[:]); err != nil {
			if err == io.EOF {
				return out.Bytes(), nil
			}
			return nil, errors.New("corrupted recording")
		}
		size := binary.BigEndian.Uint32(hdr[:])
		if size > maxChunk+uint32(gcm.Overhead()) {
			return nil, errors.New("corrupted recording")
		}
		sealed := make([]byte, size)
		if _, err := io.ReadFull(f, sealed); err != nil {
			return nil, errors.New("corrupted recording")
		}
		plain, err := gcm.Open(nil, nonceFor(gcm.NonceSize(), counter), sealed, nil)
		if err != nil {
			return nil, errors.New("decrypt recording: wrong encryption key or corrupted data")
		}
		counter++
		out.Write(plain)
	}
}
