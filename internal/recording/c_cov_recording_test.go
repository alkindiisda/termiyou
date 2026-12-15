package recording

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func ccovCastFile(t *testing.T, tail []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "x.cast")
	data := append([]byte(magic), make([]byte, saltLen)...)
	data = append(data, tail...)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCCovOpenBelowAFile(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(filepath.Join(blocker, "sub", "x.cast"), "pw", 80, 24, "t", 0); err == nil {
		t.Fatal("want an error when the parent is a file")
	}
}

func TestCCovWriteFailureIsSilentAndCloseReportsIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.cast")
	r, err := Open(path, "pw", 80, 24, "t", 0)
	if err != nil {
		t.Fatal(err)
	}
	// Break the file under the recorder: writes must not fail the session.
	r.f.Close()
	n, err := r.Write(bytes.Repeat([]byte("a"), flushAtBytes+1))
	if err != nil || n != flushAtBytes+1 {
		t.Fatalf("Write = %d, %v", n, err)
	}
	if _, err := r.Close(); err == nil {
		t.Error("Close must report the broken file")
	}
}

func TestCCovTimerFlush(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "x.cast")
	r, err := Open(path, "pw", 80, 24, "t", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	base := int64(len(magic) + saltLen)
	if _, err := r.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if st, err := os.Stat(path); err == nil && st.Size() > base {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the background flush never wrote the pending output")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestCCovLargeSingleWriteSplitsChunks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.cast")
	r, err := Open(path, "pw", 80, 24, "t", 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	payload := strings.Repeat("a", maxChunk+maxChunk/2)
	if _, err := r.Write([]byte(payload)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Close(); err != nil {
		t.Fatal(err)
	}
	cast, err := ReadFile(path, "pw")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cast), payload) {
		t.Errorf("recording lost output: %d bytes", len(cast))
	}
}

func TestCCovReadFileErrors(t *testing.T) {
	t.Parallel()
	if _, err := ReadFile(filepath.Join(t.TempDir(), "missing"), "pw"); err == nil {
		t.Error("missing file")
	}
	// Not encrypted.
	plain := filepath.Join(t.TempDir(), "p.cast")
	if err := os.WriteFile(plain, []byte(`{"version":2}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFile(plain, "pw"); err == nil || !strings.Contains(err.Error(), "not encrypted") {
		t.Errorf("plaintext: %v", err)
	}
	// The magic without a full salt.
	short := filepath.Join(t.TempDir(), "s.cast")
	if err := os.WriteFile(short, append([]byte(magic), 1, 2, 3), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFile(short, "pw"); err == nil || !strings.Contains(err.Error(), "corrupted") {
		t.Errorf("short salt: %v", err)
	}
	// A header that is cut off.
	if _, err := ReadFile(ccovCastFile(t, []byte{0, 0}), "pw"); err == nil || !strings.Contains(err.Error(), "corrupted") {
		t.Errorf("short header: %v", err)
	}
	// A chunk larger than allowed.
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], maxChunk+1<<20)
	if _, err := ReadFile(ccovCastFile(t, hdr[:]), "pw"); err == nil || !strings.Contains(err.Error(), "corrupted") {
		t.Errorf("huge chunk: %v", err)
	}
	// A chunk whose body is cut off.
	binary.BigEndian.PutUint32(hdr[:], 64)
	if _, err := ReadFile(ccovCastFile(t, append(hdr[:], 1, 2, 3)), "pw"); err == nil || !strings.Contains(err.Error(), "corrupted") {
		t.Errorf("short chunk: %v", err)
	}
	// A chunk that does not authenticate.
	binary.BigEndian.PutUint32(hdr[:], 32)
	bogus := append(append([]byte(nil), hdr[:]...), make([]byte, 32)...)
	if _, err := ReadFile(ccovCastFile(t, bogus), "pw"); err == nil || !strings.Contains(err.Error(), "decrypt recording") {
		t.Errorf("bogus chunk: %v", err)
	}
	if _, err := ReadFile(plain, ""); !errors.Is(err, ErrNoKey) {
		t.Errorf("no key: %v", err)
	}
}

func TestCCovMigrateErrors(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if _, err := isEncryptedFile(filepath.Join(dir, "missing")); err == nil {
		t.Error("isEncryptedFile of a missing file")
	}
	if err := encryptFile(filepath.Join(dir, "missing"), "pw"); err == nil {
		t.Error("encryptFile of a missing file")
	}
	// The temp name is a directory: the rewrite fails and the file is untouched.
	cast := filepath.Join(dir, "a.cast")
	if err := os.WriteFile(cast, []byte("plain"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(cast+".tmp", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := encryptFile(cast, "pw"); err == nil {
		t.Error("encryptFile with a directory as temp file")
	}
	// encryptFile removed the empty temp directory when it gave up.
	if err := os.Mkdir(cast+".tmp", 0o700); err != nil {
		t.Fatal(err)
	}
	n, err := MigrateDir(dir, "pw")
	if err == nil || !strings.Contains(err.Error(), "a.cast") || n != 0 {
		t.Errorf("MigrateDir = %d, %v; want the first error naming a.cast", n, err)
	}
	if b, _ := os.ReadFile(cast); string(b) != "plain" {
		t.Errorf("failed migration changed the file: %q", b)
	}
	// Replacing a file that another handle holds open fails on Windows, where
	// the rewrite must clean up its temp file; elsewhere the rename succeeds.
	open := filepath.Join(dir, "open.cast")
	if err := os.WriteFile(open, []byte("plain"), 0o600); err != nil {
		t.Fatal(err)
	}
	holder, err := os.Open(open)
	if err != nil {
		t.Fatal(err)
	}
	err = encryptFile(open, "pw")
	holder.Close()
	if runtime.GOOS == "windows" && err == nil {
		t.Error("rename over an open file should fail on Windows")
	}
	if _, serr := os.Stat(open + ".tmp"); !errors.Is(serr, os.ErrNotExist) {
		t.Errorf("temp file left behind: %v", serr)
	}

	// A path that is a file instead of a directory: an error or nothing to do,
	// depending on the platform, but never a panic or a migration.
	file := filepath.Join(dir, "afile")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if n, _ := MigrateDir(file, "pw"); n != 0 {
		t.Errorf("migrated %d files from a file", n)
	}
}
