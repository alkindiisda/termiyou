package recording

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func isEncryptedFile(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	head := make([]byte, len(magic))
	n, _ := io.ReadFull(f, head)
	return string(head[:n]) == magic, nil
}

// encryptFile rewrites the plaintext file at path as an encrypted recording.
// The temp file is removed on any failure.
func encryptFile(path, passphrase string) error {
	plain, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	key, err := deriveKey(passphrase, salt)
	if err != nil {
		return err
	}
	gcm, err := newGCM(key)
	if err != nil {
		return err
	}
	out := append([]byte(magic), salt...)
	var counter uint64
	for data := plain; len(data) > 0; {
		n := len(data)
		if n > maxChunk {
			n = maxChunk
		}
		sealed := gcm.Seal(nil, nonceFor(gcm.NonceSize(), counter), data[:n], nil)
		counter++
		var hdr [4]byte
		binary.BigEndian.PutUint32(hdr[:], uint32(len(sealed)))
		out = append(out, hdr[:]...)
		out = append(out, sealed...)
		data = data[n:]
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, out, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// MigrateDir encrypts plaintext .cast files in dir in place and removes stray
// temp files from interrupted writes. It returns how many files were encrypted.
func MigrateDir(dir, passphrase string) (int, error) {
	if passphrase == "" {
		return 0, ErrNoKey
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	count := 0
	var firstErr error
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		path := filepath.Join(dir, e.Name())
		switch {
		case strings.HasSuffix(e.Name(), ".cast.tmp"):
			_ = os.Remove(path)
		case strings.HasSuffix(e.Name(), ".cast"):
			enc, err := isEncryptedFile(path)
			if err == nil && !enc {
				err = encryptFile(path, passphrase)
				if err == nil {
					count++
				}
			}
			if err != nil && firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", e.Name(), err)
			}
		}
	}
	return count, firstErr
}
