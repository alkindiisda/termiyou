package main

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func ccovPNG(t *testing.T, size int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, size, size))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func ccovWinres(t *testing.T, manifest bool, icons map[string][]byte) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "winres")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if manifest {
		if err := os.WriteFile(filepath.Join(src, "app.manifest"), []byte("<assembly/>"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, data := range icons {
		if err := os.WriteFile(filepath.Join(src, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestCCovRunWritesObjects(t *testing.T) {
	dir := ccovWinres(t, true, map[string][]byte{
		"icon-300.png": ccovPNG(t, 300), // 256 or larger is stored as 0
		"icon-16.png":  ccovPNG(t, 16),
	})
	var out bytes.Buffer
	if err := run(dir, &out); err != nil {
		t.Fatal(err)
	}
	for _, arch := range []string{"amd64", "arm64"} {
		name := filepath.Join(dir, "rsrc_windows_"+arch+".syso")
		if st, err := os.Stat(name); err != nil || st.Size() == 0 {
			t.Fatalf("%s not written: %v", name, err)
		}
		if !strings.Contains(out.String(), "wrote "+name) {
			t.Errorf("output %q does not mention %s", out.String(), name)
		}
	}
}

func TestCCovRunErrors(t *testing.T) {
	t.Run("no icons", func(t *testing.T) {
		err := run(ccovWinres(t, true, nil), &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "no icon-*.png in") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("missing manifest", func(t *testing.T) {
		err := run(ccovWinres(t, false, map[string][]byte{"icon-16.png": ccovPNG(t, 16)}), &bytes.Buffer{})
		if err == nil {
			t.Fatal("want an error without app.manifest")
		}
	})
	t.Run("unreadable icon", func(t *testing.T) {
		// A directory matches the glob but cannot be read as a file.
		dir := ccovWinres(t, true, nil)
		if err := os.Mkdir(filepath.Join(dir, "winres", "icon-1.png"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := run(dir, &bytes.Buffer{}); err == nil {
			t.Fatal("want an error for an unreadable icon")
		}
	})
	t.Run("bad png", func(t *testing.T) {
		dir := ccovWinres(t, true, map[string][]byte{"icon-9.png": []byte("not a png")})
		err := run(dir, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "icon-9.png") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("unwritable output", func(t *testing.T) {
		dir := ccovWinres(t, true, map[string][]byte{"icon-16.png": ccovPNG(t, 16)})
		for _, arch := range []string{"amd64", "arm64"} {
			if err := os.Mkdir(filepath.Join(dir, "rsrc_windows_"+arch+".syso"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := run(dir, &bytes.Buffer{}); err == nil {
			t.Fatal("want an error when the output path is a directory")
		}
	})
}
