package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	RoleAdmin = "admin"
	RoleUser  = "user"

	MinKeyLen   = 12
	maxKeyBytes = 1024
)

var (
	ErrUserExists   = errors.New("an account with this email already exists")
	ErrUserNotFound = errors.New("user not found")
	ErrBadEmail     = errors.New("enter a valid email address (letters, digits and . _ % + - only)")
	ErrKeyTooShort  = fmt.Errorf("key must be at least %d characters", MinKeyLen)
	ErrKeyTooLong   = errors.New("key is too long")
	ErrBadRole      = errors.New("invalid role")
)

// User is one entry of the plaintext users.json index. It holds no secret.
type User struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Role      string    `json:"role"`
	Disabled  bool      `json:"disabled"`
	CreatedAt time.Time `json:"createdAt"`
}

// NormalizeEmail lowercases and trims an email address.
func NormalizeEmail(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

func isLocalChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
		c == '.' || c == '_' || c == '%' || c == '+' || c == '-'
}

// ValidateEmail checks an already normalised email address. The accepted
// subset is safe to use as a Windows folder name and as an S3 key segment.
func ValidateEmail(s string) error {
	if len(s) < 3 || len(s) > 254 || strings.Count(s, "@") != 1 {
		return ErrBadEmail
	}
	at := strings.IndexByte(s, '@')
	local, domain := s[:at], s[at+1:]
	if len(local) < 1 || len(local) > 64 || local[0] == '.' || local[len(local)-1] == '.' {
		return ErrBadEmail
	}
	for i := 0; i < len(local); i++ {
		if !isLocalChar(local[i]) {
			return ErrBadEmail
		}
	}
	if domain == "" || !strings.Contains(domain, ".") || strings.HasSuffix(domain, ".") {
		return ErrBadEmail
	}
	for _, label := range strings.Split(domain, ".") {
		if label == "" || len(label) > 63 {
			return ErrBadEmail
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
				return ErrBadEmail
			}
		}
	}
	if strings.Contains(s, "..") {
		return ErrBadEmail
	}
	return nil
}

// ValidateKey checks the minimum strength of a login key.
func ValidateKey(key string) error {
	if utf8.RuneCountInString(key) < MinKeyLen {
		return ErrKeyTooShort
	}
	if len(key) > maxKeyBytes {
		return ErrKeyTooLong
	}
	return nil
}

// Index is the account list, persisted as JSON through one Backend. With a
// versioned backend every change is a read-modify-write that retries when
// another instance saved first, so two instances never lose each other's
// accounts.
type Index struct {
	io      sync.Mutex // serialises network refreshes and writes; never held by readers
	mu      sync.Mutex // guards version and users only; held briefly, never over I/O
	backend Backend
	vb      VersionedBackend
	version string
	users   []User
}

type indexFile struct {
	Version int    `json:"version"`
	Users   []User `json:"users"`
}

// OpenIndex loads the index. A missing index is an empty one.
func OpenIndex(ctx context.Context, b Backend) (*Index, error) {
	if c, ok := b.(interface{ RemoveStale() }); ok {
		c.RemoveStale()
	}
	ix := &Index{backend: b}
	ix.vb, _ = b.(VersionedBackend)
	if _, err := ix.refreshLocked(ctx, true); err != nil {
		return nil, err
	}
	return ix, nil
}

// Refresh loads the list again when another instance changed it.
func (ix *Index) Refresh(ctx context.Context) error {
	ix.io.Lock()
	defer ix.io.Unlock()
	_, err := ix.refreshLocked(ctx, false)
	return err
}

// refreshLocked reads the stored list. Callers hold ix.io (or own ix) but not
// ix.mu, so readers are never blocked by the network round trip. With force,
// or without a versioned backend, it always reads. A missing index is an empty list.
func (ix *Index) refreshLocked(ctx context.Context, force bool) (bool, error) {
	var data []byte
	var ver string
	var err error
	if ix.vb != nil {
		have := ix.version
		if force {
			have = ""
		}
		var changed bool
		data, ver, changed, err = ix.vb.LoadVersion(ctx, have)
		if err == nil && !changed {
			return false, nil
		}
	} else {
		if !force {
			return false, nil
		}
		data, err = ix.backend.Load(ctx)
	}
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("load users from %s: %w", ix.backend.Describe(), err)
	}
	var f indexFile
	if err := json.Unmarshal(data, &f); err != nil {
		return false, fmt.Errorf("parse users from %s: %w", ix.backend.Describe(), err)
	}
	ix.mu.Lock()
	ix.users = f.Users
	ix.version = ver
	ix.mu.Unlock()
	return true, nil
}

// save persists u as the new list. Callers hold ix.io.
func (ix *Index) save(u []User) error {
	data, err := json.MarshalIndent(indexFile{Version: 1, Users: u}, "", "  ")
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ix.mu.Lock()
	expect := ix.version
	ix.mu.Unlock()
	if ix.vb != nil {
		ver, err := ix.vb.SaveVersion(ctx, data, expect)
		if err != nil {
			return fmt.Errorf("save users to %s: %w", ix.backend.Describe(), err)
		}
		ix.mu.Lock()
		ix.version = ver
		ix.mu.Unlock()
	} else if err := ix.backend.Save(ctx, data); err != nil {
		return fmt.Errorf("save users to %s: %w", ix.backend.Describe(), err)
	}
	ix.mu.Lock()
	ix.users = u
	ix.mu.Unlock()
	return nil
}

// mutate computes the next list from the fresh stored one and saves it. When
// another instance saved in between, it starts over from the new list.
func (ix *Index) mutate(fn func(cur []User) ([]User, error)) error {
	ix.io.Lock()
	defer ix.io.Unlock()
	var err error
	for try := 0; try < maxTries; try++ {
		if ix.vb != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			_, rerr := ix.refreshLocked(ctx, false)
			cancel()
			if rerr != nil {
				return rerr
			}
		}
		next, ferr := fn(ix.users)
		if ferr != nil {
			return ferr
		}
		if err = ix.save(next); !errors.Is(err, ErrConflict) {
			return err
		}
	}
	return err
}

func newUserID() (string, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// Create adds an account. The email is normalised and validated; emails are
// unique case-insensitively.
// Create adds an account with a new id.
func (ix *Index) Create(email, role string) (User, error) { return ix.CreateWithID("", email, role) }

// CreateWithID adds an account with the given id (a new one when empty), so
// an account can keep the id it has in another account list.
func (ix *Index) CreateWithID(id, email, role string) (User, error) {
	name := NormalizeEmail(email)
	if err := ValidateEmail(name); err != nil {
		return User{}, err
	}
	if role != RoleAdmin && role != RoleUser {
		return User{}, ErrBadRole
	}
	if id == "" {
		var err error
		if id, err = newUserID(); err != nil {
			return User{}, err
		}
	}
	u := User{ID: id, Email: name, Role: role, CreatedAt: time.Now().UTC()}
	err := ix.mutate(func(cur []User) ([]User, error) {
		for _, x := range cur {
			if x.Email == name || x.ID == id {
				return nil, ErrUserExists
			}
		}
		return append(append([]User(nil), cur...), u), nil
	})
	if err != nil {
		return User{}, err
	}
	return u, nil
}

// ByEmail finds a user by email, case-insensitively.
func (ix *Index) ByEmail(email string) (User, bool) {
	name := NormalizeEmail(email)
	ix.mu.Lock()
	defer ix.mu.Unlock()
	for _, u := range ix.users {
		if u.Email == name {
			return u, true
		}
	}
	return User{}, false
}

func (ix *Index) ByID(id string) (User, bool) {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	for _, u := range ix.users {
		if u.ID == id {
			return u, true
		}
	}
	return User{}, false
}

// List returns all users sorted by email.
func (ix *Index) List() []User {
	ix.mu.Lock()
	out := append([]User(nil), ix.users...)
	ix.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Email < out[j].Email })
	return out
}

func (ix *Index) Count() int {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	return len(ix.users)
}

// AdminCount counts enabled admins.
func (ix *Index) AdminCount() int {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	n := 0
	for _, u := range ix.users {
		if u.Role == RoleAdmin && !u.Disabled {
			n++
		}
	}
	return n
}

// SetDisabled enables or disables an account. Disabling the last enabled admin
// is refused.
func (ix *Index) SetDisabled(id string, disabled bool) error {
	return ix.mutate(func(cur []User) ([]User, error) {
		next := append([]User(nil), cur...)
		for i := range next {
			if next[i].ID != id {
				continue
			}
			if disabled && next[i].Role == RoleAdmin && !next[i].Disabled && enabledAdmins(next) <= 1 {
				return nil, errors.New("cannot disable the last admin")
			}
			next[i].Disabled = disabled
			return next, nil
		}
		return nil, ErrUserNotFound
	})
}

// Delete removes an account from the index. Deleting the last enabled admin is
// refused. Removing stored data is the caller's job (Provider.RemoveUser).
func (ix *Index) Delete(id string) error {
	return ix.mutate(func(cur []User) ([]User, error) {
		for i, u := range cur {
			if u.ID != id {
				continue
			}
			if u.Role == RoleAdmin && !u.Disabled && enabledAdmins(cur) <= 1 {
				return nil, errors.New("cannot delete the last admin")
			}
			return append(append([]User(nil), cur[:i]...), cur[i+1:]...), nil
		}
		return nil, ErrUserNotFound
	})
}

// Rollback removes an account that was just created but could not be set up
// (for example its keys could not be written). Unlike Delete it also removes
// the only admin, so a failed first sign-up can be retried.
func (ix *Index) Rollback(id string) error {
	return ix.mutate(func(cur []User) ([]User, error) {
		for i, u := range cur {
			if u.ID != id {
				continue
			}
			return append(append([]User(nil), cur[:i]...), cur[i+1:]...), nil
		}
		return nil, ErrUserNotFound
	})
}

func enabledAdmins(us []User) int {
	n := 0
	for _, u := range us {
		if u.Role == RoleAdmin && !u.Disabled {
			n++
		}
	}
	return n
}
