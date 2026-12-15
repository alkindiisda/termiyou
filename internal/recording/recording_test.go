package recording

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testKey = "correct horse battery staple"

// events parses a cast file into its header and its [time, kind, data] events.
func events(t *testing.T, cast []byte) (map[string]any, [][]any) {
	t.Helper()
	sc := bufio.NewScanner(bytes.NewReader(cast))
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	if !sc.Scan() {
		t.Fatal("empty cast")
	}
	var hdr map[string]any
	if err := json.Unmarshal(sc.Bytes(), &hdr); err != nil {
		t.Fatalf("header: %v: %q", err, sc.Text())
	}
	var evs [][]any
	for sc.Scan() {
		var ev []any
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			t.Fatalf("event: %v: %q", err, sc.Text())
		}
		if len(ev) != 3 {
			t.Fatalf("event must have 3 fields: %v", ev)
		}
		evs = append(evs, ev)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return hdr, evs
}

// output joins the data of all "o" events.
func output(evs [][]any) string {
	var b strings.Builder
	for _, ev := range evs {
		if ev[1] == "o" {
			b.WriteString(ev[2].(string))
		}
	}
	return b.String()
}

func TestRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "dir", "s.cast")
	r, err := Open(path, testKey, 80, 24, "my host", 0)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := r.Write([]byte("hello ")); n != 6 || err != nil {
		t.Fatalf("write: %d %v", n, err)
	}
	r.Resize(120, 40)
	r.Write([]byte("world\r\n"))
	size, err := r.Close()
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if size != st.Size() || size == 0 {
		t.Fatalf("Close size %d, file size %d", size, st.Size())
	}
	if r.Truncated() {
		t.Fatal("must not be truncated")
	}

	raw, _ := os.ReadFile(path)
	if !bytes.HasPrefix(raw, []byte(magic)) {
		t.Fatal("file must start with the magic header")
	}
	if bytes.Contains(raw, []byte("hello")) || bytes.Contains(raw, []byte("my host")) {
		t.Fatal("plaintext found in the encrypted file")
	}

	cast, err := ReadFile(path, testKey)
	if err != nil {
		t.Fatal(err)
	}
	hdr, evs := events(t, cast)
	if hdr["version"] != float64(2) || hdr["width"] != float64(80) || hdr["height"] != float64(24) || hdr["title"] != "my host" {
		t.Fatalf("header: %v", hdr)
	}
	if env, _ := hdr["env"].(map[string]any); env["TERM"] != "xterm-256color" {
		t.Fatalf("env: %v", hdr["env"])
	}
	if got := output(evs); got != "hello world\r\n" {
		t.Fatalf("output %q", got)
	}
	var resized bool
	for _, ev := range evs {
		if ev[1] == "r" && ev[2] == "120x40" {
			resized = true
		}
	}
	if !resized {
		t.Fatalf("resize event missing: %v", evs)
	}
	last := -1.0
	for _, ev := range evs {
		ts := ev[0].(float64)
		if ts < last {
			t.Fatalf("timestamps must not go back: %v", evs)
		}
		last = ts
	}
}

func TestNoKey(t *testing.T) {
	dir := t.TempDir()
	if _, err := Open(filepath.Join(dir, "a.cast"), "", 80, 24, "", 0); !errors.Is(err, ErrNoKey) {
		t.Fatalf("Open: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "a.cast")); !os.IsNotExist(err) {
		t.Fatal("no file must be created without a key")
	}
	if _, err := ReadFile(filepath.Join(dir, "a.cast"), ""); !errors.Is(err, ErrNoKey) {
		t.Fatalf("ReadFile: %v", err)
	}
	if _, err := MigrateDir(dir, ""); !errors.Is(err, ErrNoKey) {
		t.Fatalf("MigrateDir: %v", err)
	}
}

func TestOpenRefusesExistingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.cast")
	if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path, testKey, 80, 24, "", 0); err == nil {
		t.Fatal("Open must not overwrite an existing file")
	}
	if b, _ := os.ReadFile(path); string(b) != "keep" {
		t.Fatalf("existing file changed: %q", b)
	}
}

func TestWrongKeyAndCorruption(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.cast")
	r, err := Open(path, testKey, 80, 24, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	r.Write([]byte("secret output"))
	if _, err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFile(path, "wrong key"); err == nil || !strings.Contains(err.Error(), "wrong encryption key") {
		t.Fatalf("wrong key: %v", err)
	}

	raw, _ := os.ReadFile(path)
	flipped := append([]byte(nil), raw...)
	flipped[len(flipped)-1] ^= 0xff
	os.WriteFile(path, flipped, 0o600)
	if _, err := ReadFile(path, testKey); err == nil {
		t.Fatal("a modified chunk must be rejected")
	}

	os.WriteFile(path, raw[:len(raw)-5], 0o600)
	if _, err := ReadFile(path, testKey); err == nil || !strings.Contains(err.Error(), "corrupted") {
		t.Fatalf("truncated chunk: %v", err)
	}

	os.WriteFile(path, raw[:len(magic)+4], 0o600)
	if _, err := ReadFile(path, testKey); err == nil || !strings.Contains(err.Error(), "corrupted") {
		t.Fatalf("short salt: %v", err)
	}

	os.WriteFile(path, []byte("{\"version\":2}\n"), 0o600)
	if _, err := ReadFile(path, testKey); err == nil || !strings.Contains(err.Error(), "not encrypted") {
		t.Fatalf("plaintext file: %v", err)
	}

	if _, err := ReadFile(filepath.Join(t.TempDir(), "missing.cast"), testKey); !os.IsNotExist(err) {
		t.Fatalf("missing file: %v", err)
	}
}

func TestSplitUTF8IsCarriedOver(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.cast")
	r, err := Open(path, testKey, 80, 24, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	s := []byte("é€😀")
	// Write one byte at a time so every multi-byte rune is split.
	for i := range s {
		r.Write(s[i : i+1])
	}
	r.Close()
	cast, err := ReadFile(path, testKey)
	if err != nil {
		t.Fatal(err)
	}
	_, evs := events(t, cast)
	if got := output(evs); got != string(s) {
		t.Fatalf("output %q, want %q", got, s)
	}
	for _, ev := range evs {
		if strings.ContainsRune(ev[2].(string), '\uFFFD') {
			t.Fatalf("event holds a broken rune: %q", ev[2])
		}
	}
}

func TestSizeCap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.cast")
	r, err := Open(path, testKey, 80, 24, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	r.Write([]byte("12345"))
	r.Write([]byte("67890"))
	if r.Truncated() {
		t.Fatal("exactly at the cap must not truncate")
	}
	if n, err := r.Write([]byte("x")); n != 1 || err != nil {
		t.Fatalf("write past cap must still report success: %d %v", n, err)
	}
	if !r.Truncated() {
		t.Fatal("must be truncated past the cap")
	}
	r.Write([]byte("dropped"))
	r.Resize(1, 1)
	r.Close()
	cast, err := ReadFile(path, testKey)
	if err != nil {
		t.Fatal(err)
	}
	_, evs := events(t, cast)
	got := output(evs)
	if !strings.HasPrefix(got, "1234567890") || !strings.Contains(got, "size limit reached") || strings.Contains(got, "dropped") {
		t.Fatalf("output %q", got)
	}
	for _, ev := range evs {
		if ev[1] == "r" {
			t.Fatal("no resize must be recorded after truncation")
		}
	}
}

func TestWriteAfterCloseAndDoubleClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.cast")
	r, err := Open(path, testKey, 80, 24, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	r.Write([]byte("before"))
	if _, err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if n, err := r.Write([]byte("after")); n != 5 || err != nil {
		t.Fatalf("write after close: %d %v", n, err)
	}
	r.Resize(10, 10)
	if size, err := r.Close(); size != 0 || err != nil {
		t.Fatalf("second close: %d %v", size, err)
	}
	cast, _ := ReadFile(path, testKey)
	_, evs := events(t, cast)
	if got := output(evs); got != "before" {
		t.Fatalf("output %q", got)
	}
}

func TestLargeOutputSpansChunks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.cast")
	r, err := Open(path, testKey, 80, 24, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	line := strings.Repeat("abcdefghij", 1000) // 10 KB
	for i := 0; i < 20; i++ {
		r.Write([]byte(line))
	}
	r.Close()
	cast, err := ReadFile(path, testKey)
	if err != nil {
		t.Fatal(err)
	}
	_, evs := events(t, cast)
	if got := output(evs); got != strings.Repeat(line, 20) {
		t.Fatalf("output length %d, want %d", len(got), 20*len(line))
	}
}

func TestConcurrentWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.cast")
	r, err := Open(path, testKey, 80, 24, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	for g := 0; g < 4; g++ {
		go func() {
			for i := 0; i < 100; i++ {
				r.Write([]byte("x"))
			}
			done <- struct{}{}
		}()
	}
	for g := 0; g < 4; g++ {
		<-done
	}
	r.Close()
	cast, err := ReadFile(path, testKey)
	if err != nil {
		t.Fatal(err)
	}
	_, evs := events(t, cast)
	if got := output(evs); got != strings.Repeat("x", 400) {
		t.Fatalf("got %d bytes, want 400", len(got))
	}
}
