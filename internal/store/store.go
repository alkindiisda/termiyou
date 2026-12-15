package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"
)

// ErrNotFound is returned by a Backend when no vault has been saved yet.
var ErrNotFound = errors.New("vault not found")

// Backend persists the serialized vault as a single blob. Implementations:
// FileBackend (local JSON file) and S3Backend (any S3-compatible object store).
type Backend interface {
	Load(ctx context.Context) ([]byte, error)
	Save(ctx context.Context, data []byte) error
	Describe() string
}

// ErrConflict is returned by SaveVersion when the stored object changed since
// it was read, for example because another instance wrote it.
var ErrConflict = errors.New("changed by another instance")

// VersionedBackend is a Backend that can tell whether the stored blob changed
// and can refuse to overwrite a newer one. The version is opaque: an ETag for
// S3, size and mtime for files.
type VersionedBackend interface {
	Backend
	// LoadVersion returns the blob and its version, unless the version still
	// equals have (changed=false, data=nil). A missing blob is ErrNotFound.
	LoadVersion(ctx context.Context, have string) (data []byte, version string, changed bool, err error)
	// SaveVersion writes data only when the stored version equals expect
	// ("" means the blob must not exist, "*" any existing blob). Otherwise it
	// returns ErrConflict. It returns the new version.
	SaveVersion(ctx context.Context, data []byte, expect string) (version string, err error)
}

// maxTries bounds the read-modify-write loops that retry on ErrConflict.
const maxTries = 5

// Store keeps the vault in memory and writes it through to the backend on every change.
type Store struct {
	mu       sync.RWMutex
	vault    *Vault
	backend  Backend
	vb       VersionedBackend // backend when it supports versions, else nil
	version  string           // version of the loaded vault
	cipher   *cipherState
	loadedAt time.Time
	checked  time.Time // last successful check against the backend
}

// ErrNoKey is returned by Open when no encryption key is given.
var ErrNoKey = errors.New("encryption key required")

// Inspect reports the state of the stored vault without decrypting it:
// "new" (nothing stored), "plaintext" (legacy, not yet encrypted) or "encrypted".
func Inspect(ctx context.Context, b Backend) (string, error) {
	data, err := b.Load(ctx)
	if errors.Is(err, ErrNotFound) {
		return "new", nil
	}
	if err != nil {
		return "", fmt.Errorf("load vault from %s: %w", b.Describe(), err)
	}
	if isEncrypted(data) {
		return "encrypted", nil
	}
	return "plaintext", nil
}

// Open loads the vault from the backend. The vault is always encrypted at rest
// with AES-256-GCM (scrypt-derived key). A legacy plaintext vault is encrypted
// in place on load.
func Open(ctx context.Context, b Backend, passphrase string) (*Store, error) {
	if passphrase == "" {
		return nil, ErrNoKey
	}
	if c, ok := b.(interface{ RemoveStale() }); ok {
		c.RemoveStale()
	}
	s := &Store{backend: b, cipher: &cipherState{passphrase: passphrase}}
	s.vb, _ = b.(VersionedBackend)
	if err := s.Reload(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

// fetch loads the stored blob and its version. Without a versioned backend the
// version is empty.
func (s *Store) fetch(ctx context.Context, have string) (data []byte, ver string, changed bool, err error) {
	if s.vb != nil {
		return s.vb.LoadVersion(ctx, have)
	}
	data, err = s.backend.Load(ctx)
	return data, "", true, err
}

// Reload replaces the in-memory vault with the backend copy.
func (s *Store) Reload(ctx context.Context) error {
	data, ver, _, err := s.fetch(ctx, "")
	v := NewVault()
	legacy := false
	switch {
	case errors.Is(err, ErrNotFound):
		ver = ""
	case err != nil:
		return fmt.Errorf("load vault from %s: %w", s.backend.Describe(), err)
	default:
		legacy = !isEncrypted(data)
		plain, err := s.decode(data)
		if err != nil {
			return err
		}
		v, err = parseVault(plain)
		if err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.vault = v
	s.version = ver
	s.loadedAt = time.Now()
	s.checked = s.loadedAt
	if legacy {
		// Migrate a plaintext vault to the encrypted format. The key cannot
		// be checked against plaintext, so the current key becomes the vault key.
		log.Printf("encrypting existing plaintext vault in %s with the entered key; keep this key, it is now required to open the vault", s.backend.Describe())
		if err := s.persist(); err != nil {
			return fmt.Errorf("encrypt existing vault: %w", err)
		}
	}
	return nil
}

// parseVault reads a stored vault. Privacy-sensitive settings that capture
// terminal content (session recording, typed-command history) default to off
// when a stored vault does not mention them, so upgrading never starts
// capturing data silently. New vaults get the defaults from NewVault.
func parseVault(plain []byte) (*Vault, error) {
	v := NewVault()
	v.Settings.RecordSessions = false
	v.Settings.Autocomplete = false
	if err := json.Unmarshal(plain, v); err != nil {
		return nil, fmt.Errorf("parse vault: %w", err)
	}
	v.normalize()
	return v, nil
}

func (s *Store) decode(data []byte) ([]byte, error) {
	if isEncrypted(data) {
		return s.cipher.decrypt(data)
	}
	return data, nil
}

// Read gives fn read-only access to the vault. fn must not retain references.
func (s *Store) Read(fn func(v *Vault)) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	fn(s.vault)
}

// Update applies fn and persists the result. If fn or the save fails, the
// in-memory vault is rolled back. With a versioned backend the vault is
// refreshed first, and when another instance saved in the meantime the change
// is applied again to the fresh copy (so fn may run more than once and must
// only depend on the vault it is given).
func (s *Store) Update(fn func(v *Vault) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var err error
	for try := 0; try < maxTries; try++ {
		if s.vb != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			_, rerr := s.refreshLocked(ctx)
			cancel()
			if rerr != nil {
				return rerr
			}
		}
		backup, merr := json.Marshal(s.vault)
		if merr != nil {
			return merr
		}
		if err := fn(s.vault); err != nil {
			s.restore(backup)
			return err
		}
		if len(s.vault.History) > MaxHistory {
			s.vault.History = append([]HistoryEntry(nil), s.vault.History[len(s.vault.History)-MaxHistory:]...)
		}
		if err = s.persist(); err == nil {
			return nil
		}
		s.restore(backup)
		if !errors.Is(err, ErrConflict) {
			return err
		}
	}
	return err
}

// Refresh loads the vault again when another instance changed it. It reports
// whether the in-memory vault was replaced.
func (s *Store) Refresh(ctx context.Context) (bool, error) {
	if s.vb == nil {
		return false, nil
	}
	// The network read and decryption run without the lock so Read calls are
	// never held up by storage latency.
	s.mu.RLock()
	have := s.version
	s.mu.RUnlock()
	data, ver, changed, err := s.vb.LoadVersion(ctx, have)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("load vault from %s: %w", s.backend.Describe(), err)
	}
	var v *Vault
	if changed {
		plain, err := s.decode(data)
		if err != nil {
			return false, err
		}
		if v, err = parseVault(plain); err != nil {
			return false, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.checked = time.Now()
	if !changed || s.version != have {
		// Unchanged, or an Update moved the version while we were reading.
		return false, nil
	}
	s.vault = v
	s.version = ver
	s.loadedAt = s.checked
	return true, nil
}

// RefreshIfOlder is Refresh, skipped when the last check is younger than age.
func (s *Store) RefreshIfOlder(ctx context.Context, age time.Duration) (bool, error) {
	s.mu.RLock()
	fresh := time.Since(s.checked) < age
	s.mu.RUnlock()
	if fresh {
		return false, nil
	}
	return s.Refresh(ctx)
}

// Version identifies the loaded vault; it changes when the stored vault does.
// It is empty for backends without versions.
func (s *Store) Version() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.version
}

// refreshLocked is Refresh for callers that hold s.mu.
func (s *Store) refreshLocked(ctx context.Context) (bool, error) {
	if s.vb == nil {
		return false, nil
	}
	data, ver, changed, err := s.vb.LoadVersion(ctx, s.version)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("load vault from %s: %w", s.backend.Describe(), err)
	}
	s.checked = time.Now()
	if !changed {
		return false, nil
	}
	plain, err := s.decode(data)
	if err != nil {
		return false, err
	}
	v, err := parseVault(plain)
	if err != nil {
		return false, err
	}
	s.vault = v
	s.version = ver
	s.loadedAt = s.checked
	return true, nil
}

func (s *Store) restore(backup []byte) {
	v := &Vault{}
	if json.Unmarshal(backup, v) == nil {
		v.normalize()
		s.vault = v
	}
}

func (s *Store) persist() error {
	data, err := json.MarshalIndent(s.vault, "", "  ")
	if err != nil {
		return err
	}
	if data, err = s.cipher.encrypt(data); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if s.vb != nil {
		ver, err := s.vb.SaveVersion(ctx, data, s.version)
		if err != nil {
			return fmt.Errorf("save vault to %s: %w", s.backend.Describe(), err)
		}
		s.version = ver
		s.checked = time.Now()
		return nil
	}
	if err := s.backend.Save(ctx, data); err != nil {
		return fmt.Errorf("save vault to %s: %w", s.backend.Describe(), err)
	}
	return nil
}

// Export returns the vault as an encrypted envelope.
func (s *Store) Export() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	plain, err := json.MarshalIndent(s.vault, "", "  ")
	if err != nil {
		return nil, err
	}
	return s.cipher.encrypt(plain)
}

// Import replaces the whole vault with the given plaintext (or encrypted) JSON.
func (s *Store) Import(data []byte) error {
	s.mu.Lock()
	plain, err := s.decode(data)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	v, err := parseVault(plain)
	if err != nil {
		return err
	}
	return s.Update(func(cur *Vault) error {
		*cur = *v
		return nil
	})
}

// Info describes the storage configuration.
func (s *Store) Info() map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return map[string]any{
		"backend":   s.backend.Describe(),
		"encrypted": true,
		"loadedAt":  s.loadedAt,
	}
}
