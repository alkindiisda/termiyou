package recording

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMigrateDir(t *testing.T) {
	dir := t.TempDir()
	plain := "{\"version\":2,\"width\":80,\"height\":24}\n[0.1,\"o\",\"hi\"]\n"
	write := func(name, data string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("old.cast", plain)
	write("empty.cast", "")
	write("stray.cast.tmp", "partial")
	write("notes.txt", "leave me")
	if err := os.Mkdir(filepath.Join(dir, "sub.cast"), 0o700); err != nil {
		t.Fatal(err)
	}

	// An already encrypted recording must be left as it is.
	r, err := Open(filepath.Join(dir, "new.cast"), testKey, 80, 24, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	r.Write([]byte("new"))
	r.Close()
	before, _ := os.ReadFile(filepath.Join(dir, "new.cast"))

	n, err := MigrateDir(dir, testKey)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("encrypted %d files, want 2 (old.cast and empty.cast)", n)
	}

	got, err := ReadFile(filepath.Join(dir, "old.cast"), testKey)
	if err != nil || string(got) != plain {
		t.Fatalf("old.cast: %q %v", got, err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "old.cast"))
	if strings.Contains(string(raw), "\"hi\"") {
		t.Fatal("plaintext left in migrated file")
	}
	if got, err := ReadFile(filepath.Join(dir, "empty.cast"), testKey); err != nil || len(got) != 0 {
		t.Fatalf("empty.cast: %q %v", got, err)
	}
	after, _ := os.ReadFile(filepath.Join(dir, "new.cast"))
	if string(before) != string(after) {
		t.Fatal("an encrypted recording was rewritten")
	}
	if _, err := os.Stat(filepath.Join(dir, "stray.cast.tmp")); !os.IsNotExist(err) {
		t.Fatal("stray temp file must be removed")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "notes.txt")); string(b) != "leave me" {
		t.Fatal("unrelated file changed")
	}
	if st, err := os.Stat(filepath.Join(dir, "sub.cast")); err != nil || !st.IsDir() {
		t.Fatal("directory must be left alone")
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "*.tmp"))
	if len(matches) != 0 {
		t.Fatalf("temp files left: %v", matches)
	}

	// Running again does nothing.
	if n, err := MigrateDir(dir, testKey); n != 0 || err != nil {
		t.Fatalf("second run: %d %v", n, err)
	}
}

func TestMigrateDirMissing(t *testing.T) {
	n, err := MigrateDir(filepath.Join(t.TempDir(), "nope"), testKey)
	if n != 0 || err != nil {
		t.Fatalf("missing dir: %d %v", n, err)
	}
}

func TestMigratedFileSpansChunks(t *testing.T) {
	dir := t.TempDir()
	plain := strings.Repeat("z", maxChunk+123)
	os.WriteFile(filepath.Join(dir, "big.cast"), []byte(plain), 0o600)
	if n, err := MigrateDir(dir, testKey); n != 1 || err != nil {
		t.Fatalf("migrate: %d %v", n, err)
	}
	got, err := ReadFile(filepath.Join(dir, "big.cast"), testKey)
	if err != nil || string(got) != plain {
		t.Fatalf("big.cast: len %d %v", len(got), err)
	}
}
