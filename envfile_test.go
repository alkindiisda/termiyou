package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnvBool(t *testing.T) {
	for v, want := range map[string]bool{"1": true, "TRUE": true, " yes ": true, "On": true, "0": false, "": false, "no": false, "maybe": false} {
		t.Setenv("TY_TEST_BOOL", v)
		if got := envBool("TY_TEST_BOOL"); got != want {
			t.Errorf("envBool(%q) = %v, want %v", v, got, want)
		}
	}
}

func TestSplitList(t *testing.T) {
	got := splitList(" a, b ,,c,")
	if len(got) != 3 || got[0] != "a" || got[1] != "b" || got[2] != "c" {
		t.Fatalf("splitList = %q", got)
	}
	if len(splitList("")) != 0 {
		t.Fatal("empty input should give no items")
	}
}

func TestParseEnvLine(t *testing.T) {
	cases := []struct {
		in, k, v string
		ok       bool
	}{
		{"A=1", "A", "1", true},
		{"  TERMIYOU_ADDR=127.0.0.1:8000", "TERMIYOU_ADDR", "127.0.0.1:8000", true},
		{`  X="Termiyou <a@b.c>"`, "X", "Termiyou <a@b.c>", true},
		{`X='a b'  # note`, "X", "a b", true},
		{"export Y=2", "Y", "2", true},
		{"Z=a # comment", "Z", "a", true},
		{"Z=a#b", "Z", "a#b", true},
		{"E=", "E", "", true},
		{"# comment", "", "", false},
		{"", "", "", false},
		{"novalue", "", "", false},
		{"=x", "", "", false},
	}
	for _, c := range cases {
		k, v, ok := parseEnvLine(c.in)
		if k != c.k || v != c.v || ok != c.ok {
			t.Errorf("%q: got %q %q %v", c.in, k, v, ok)
		}
	}
}

func TestLoadEnvFileKeepsRealEnvironment(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.env")
	if err := os.WriteFile(p, []byte("  TY_TEST_A=file\nTY_TEST_B=\"from file\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TERMIYOU_ENV_FILE", p)
	t.Setenv("TY_TEST_A", "real")
	os.Unsetenv("TY_TEST_B")
	t.Cleanup(func() { os.Unsetenv("TY_TEST_B") })
	loadEnvFile()
	if got := os.Getenv("TY_TEST_A"); got != "real" {
		t.Fatalf("real environment overwritten: %q", got)
	}
	if got := os.Getenv("TY_TEST_B"); got != "from file" {
		t.Fatalf("file value not loaded: %q", got)
	}
}
