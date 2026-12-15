package main

import (
	"reflect"
	"testing"
)

func TestLoopbackAddr(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1:8080":   true,
		"[::1]:8080":       true,
		"localhost:8080":   true,
		"LOCALHOST:8080":   true,
		"0.0.0.0:8080":     false,
		":8080":            false,
		"192.168.1.5:8080": false,
		"example.com:80":   false,
		"not an address":   false,
	} {
		if got := loopbackAddr(addr); got != want {
			t.Errorf("loopbackAddr(%q) = %v, want %v", addr, got, want)
		}
	}
}

func TestEnvHelpers(t *testing.T) {
	t.Setenv("TERMIYOU_T_STR", "  value ")
	t.Setenv("TERMIYOU_T_EMPTY", "   ")
	if got := envOr("TERMIYOU_T_STR", "def"); got != "value" {
		t.Errorf("envOr set = %q", got)
	}
	if got := envOr("TERMIYOU_T_EMPTY", "def"); got != "def" {
		t.Errorf("envOr empty = %q", got)
	}
	if got := envOr("TERMIYOU_T_UNSET", "def"); got != "def" {
		t.Errorf("envOr unset = %q", got)
	}
	for v, want := range map[string]bool{"1": true, "TRUE": true, " yes ": true, "On": true, "0": false, "no": false, "": false} {
		t.Setenv("TERMIYOU_T_BOOL", v)
		if got := envBool("TERMIYOU_T_BOOL"); got != want {
			t.Errorf("envBool(%q) = %v, want %v", v, got, want)
		}
	}
	if got := splitList(" a, b ,,c ,"); !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Errorf("splitList = %v", got)
	}
	if got := splitList(""); len(got) != 0 {
		t.Errorf("splitList empty = %v", got)
	}
}
