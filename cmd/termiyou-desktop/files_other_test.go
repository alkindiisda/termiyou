//go:build !windows

package main

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
)

func TestFileSink(t *testing.T) {
	dir := t.TempDir()
	s := &fileSink{open: map[string]*partFile{}, dirFn: func() string { return dir }}

	write := func(name string, parts ...string) string {
		t.Helper()
		id, err := s.begin(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range parts {
			if err := s.chunk(id, base64.StdEncoding.EncodeToString([]byte(p))); err != nil {
				t.Fatal(err)
			}
		}
		path, err := s.end(id)
		if err != nil {
			t.Fatal(err)
		}
		return path
	}

	p1 := write("../../etc/vault.json", "hello ", "world")
	if filepath.Dir(p1) != dir || filepath.Base(p1) != "vault.json" {
		t.Fatalf("path escaped or renamed: %s", p1)
	}
	if b, _ := os.ReadFile(p1); string(b) != "hello world" {
		t.Fatalf("content %q", b)
	}
	if p2 := write("vault.json", "x"); filepath.Base(p2) != "vault (1).json" {
		t.Fatalf("second file: %s", p2)
	}
	if p3 := write("...", "x"); filepath.Base(p3) != "download" {
		t.Fatalf("empty name: %s", p3)
	}

	id, _ := s.begin("aborted.bin")
	s.abort(id)
	if _, err := os.Stat(filepath.Join(dir, "aborted.bin.part")); !os.IsNotExist(err) {
		t.Fatal("part file left behind")
	}
	if err := s.chunk(id, "AA=="); err == nil {
		t.Fatal("chunk after abort accepted")
	}
}
