//go:build !windows

package main

// File downloads for the macOS and Linux apps.
//
// WKWebView (macOS) and WebKitGTK (Linux), as embedded by webview_go, have no
// download handling: a vault export would replace the UI with the file, and
// SFTP downloads do nothing. The page therefore fetches the file itself and
// streams it here in base64 chunks (web/js/native.js, downloadUrl and
// saveBlob), and this code writes it to the user's Downloads folder.

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

type fileSink struct {
	mu    sync.Mutex
	open  map[string]*partFile
	dirFn func() string
}

type partFile struct {
	f     *os.File
	final string
}

func newFileSink() *fileSink { return &fileSink{open: map[string]*partFile{}, dirFn: downloadsDir} }

// downloadsDir is ~/Downloads on macOS and the XDG download directory on
// Linux (xdg-user-dir DOWNLOAD), falling back to ~/Downloads, then the home
// directory.
func downloadsDir() string {
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "linux" {
		if out, err := exec.Command("xdg-user-dir", "DOWNLOAD").Output(); err == nil {
			if d := strings.TrimSpace(string(out)); d != "" && d != home {
				return d
			}
		}
	}
	d := filepath.Join(home, "Downloads")
	if st, err := os.Stat(d); err == nil && st.IsDir() {
		return d
	}
	return home
}

// safeName keeps only the last path element and drops characters that are
// not allowed in file names.
func safeName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if r < 32 || r == '/' || r == 0x7f {
			return '_'
		}
		return r
	}, name)
	name = strings.TrimLeft(strings.TrimSpace(name), ".")
	if name == "" {
		name = "download"
	}
	if len(name) > 200 {
		name = name[:200]
	}
	return name
}

// uniquePath returns dir/name, or dir/"name (n).ext" if that exists.
func uniquePath(dir, name string) string {
	p := filepath.Join(dir, name)
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for n := 1; ; n++ {
		if _, err := os.Stat(p); os.IsNotExist(err) {
			return p
		}
		p = filepath.Join(dir, base+" ("+itoa(n)+")"+ext)
	}
}

func itoa(n int) string {
	var b [20]byte
	i := len(b)
	for n > 0 || i == len(b) {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// begin creates name.part in the Downloads folder and returns a handle.
func (s *fileSink) begin(name string) (string, error) {
	dir := s.dirFn()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	final := uniquePath(dir, safeName(name))
	f, err := os.OpenFile(final+".part", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return "", err
	}
	var raw [12]byte
	_, _ = rand.Read(raw[:])
	id := hex.EncodeToString(raw[:])
	s.mu.Lock()
	s.open[id] = &partFile{f: f, final: final}
	s.mu.Unlock()
	return id, nil
}

func (s *fileSink) get(id string) (*partFile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.open[id]
	if p == nil {
		return nil, errors.New("unknown download")
	}
	return p, nil
}

func (s *fileSink) chunk(id, b64 string) error {
	p, err := s.get(id)
	if err != nil {
		return err
	}
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return err
	}
	_, err = p.f.Write(data)
	return err
}

// end finishes the file and returns its full path.
func (s *fileSink) end(id string) (string, error) {
	p, err := s.get(id)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	delete(s.open, id)
	s.mu.Unlock()
	if err := p.f.Close(); err != nil {
		_ = os.Remove(p.f.Name())
		return "", err
	}
	// Do not overwrite a file that appeared while downloading.
	final := p.final
	if _, err := os.Stat(final); err == nil {
		final = uniquePath(filepath.Dir(final), filepath.Base(final))
	}
	if err := os.Rename(p.f.Name(), final); err != nil {
		return "", err
	}
	if runtime.GOOS == "darwin" {
		_ = exec.Command("open", "-R", final).Start() // show it in Finder
	}
	return final, nil
}

func (s *fileSink) abort(id string) {
	s.mu.Lock()
	p := s.open[id]
	delete(s.open, id)
	s.mu.Unlock()
	if p != nil {
		_ = p.f.Close()
		_ = os.Remove(p.f.Name())
	}
}

// bindFiles exposes the sink to the page as termiyouFileBegin, ...Chunk,
// ...End and ...Abort.
func bindFiles(bind func(string, interface{}) error, s *fileSink) error {
	for name, f := range map[string]interface{}{
		"termiyouFileBegin": s.begin,
		"termiyouFileChunk": s.chunk,
		"termiyouFileEnd":   s.end,
		"termiyouFileAbort": s.abort,
	} {
		if err := bind(name, f); err != nil {
			return err
		}
	}
	return nil
}
