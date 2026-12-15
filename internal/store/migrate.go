package store

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
)

// memBackend holds a blob in memory. Migration opens the legacy data through
// it so that a plaintext legacy vault is encrypted without touching the
// original object.
type memBackend struct {
	mu   sync.Mutex
	data []byte
}

func (m *memBackend) Load(context.Context) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.data == nil {
		return nil, ErrNotFound
	}
	return append([]byte(nil), m.data...), nil
}

func (m *memBackend) Save(_ context.Context, d []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data = append([]byte(nil), d...)
	return nil
}

func (m *memBackend) Describe() string { return "memory" }

// MigrateLegacy moves the single-user vault of older versions into the
// account folder (the email). The legacy vault is already encrypted under key (or is
// plaintext and gets encrypted with key), so the account's master secret is
// the key itself. It returns the new keys file, its recovery code and
// migrated=true. When no legacy vault exists it returns migrated=false and
// changes nothing. A wrong key returns ErrBadKey.
//
// legacyRecDir and userRecDir may be empty. Files in legacyRecDir are moved
// into userRecDir.
//
// Order: vault copy, keys.json, then retire the legacy vault, then recordings,
// so an interrupted run leaves the legacy vault in place and can be repeated,
// and a rollback never deletes moved recordings.
func MigrateLegacy(ctx context.Context, p Provider, email, key, legacyRecDir, userRecDir string) (*KeysFile, string, bool, error) {
	if key == "" {
		return nil, "", false, ErrNoKey
	}
	legacy := p.Legacy()
	state, err := Inspect(ctx, legacy)
	if err != nil {
		return nil, "", false, err
	}
	if state == "new" {
		return nil, "", false, nil
	}
	raw, err := legacy.Load(ctx)
	if err != nil {
		return nil, "", false, err
	}
	mem := &memBackend{data: raw}
	if _, err := Open(ctx, mem, key); err != nil {
		if state == "encrypted" {
			return nil, "", false, fmt.Errorf("%w: legacy vault does not open with this key", ErrBadKey)
		}
		return nil, "", false, err
	}
	migrated, err := mem.Load(ctx)
	if err != nil {
		return nil, "", false, err
	}
	keys, code, err := CreateKeysWithMaster(key, key)
	if err != nil {
		return nil, "", false, err
	}
	if err := p.Vault(email).Save(ctx, migrated); err != nil {
		return nil, "", false, err
	}
	if err := SaveKeys(ctx, p.Keys(email), keys); err != nil {
		return nil, "", false, err
	}
	if state == "plaintext" {
		// Do not keep plaintext secrets in the retired copy.
		if err := legacy.Save(ctx, migrated); err != nil {
			return nil, "", false, fmt.Errorf("encrypt legacy vault copy: %w", err)
		}
	}
	if err := p.RetireLegacy(ctx); err != nil {
		return nil, "", false, fmt.Errorf("retire legacy vault: %w", err)
	}
	// Recordings move last: a failure above rolls the account back, and the
	// rollback removes the user directory, which must not hold recordings yet.
	// A failure here is not fatal; the files stay in the legacy directory and
	// can be moved by hand.
	if err := moveFiles(legacyRecDir, userRecDir); err != nil {
		log.Printf("move legacy recordings: %v", err)
	}
	return keys, code, true, nil
}

// moveFiles renames the regular files of src into dst. A missing or empty src
// is not an error. Existing files in dst are kept.
func moveFiles(src, dst string) error {
	if src == "" || dst == "" {
		return nil
	}
	entries, err := os.ReadDir(src)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		to := filepath.Join(dst, e.Name())
		if _, err := os.Stat(to); err == nil {
			continue
		}
		if err := os.Rename(filepath.Join(src, e.Name()), to); err != nil {
			return err
		}
	}
	return nil
}
