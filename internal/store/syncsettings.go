package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// S3Settings describes a bucket an app syncs to. It holds the access keys, so
// it is only ever written to a private file (SyncFile) or inside an encrypted
// join code, and never returned by an API.
type S3Settings struct {
	Bucket       string `json:"bucket"`
	Region       string `json:"region"`
	Endpoint     string `json:"endpoint,omitempty"`
	PathStyle    bool   `json:"pathStyle,omitempty"`
	Prefix       string `json:"prefix,omitempty"`
	AccessKey    string `json:"accessKey"`
	SecretKey    string `json:"secretKey"`
	SessionToken string `json:"sessionToken,omitempty"`
	// Account is set when the key only opens one account's folder,
	// <prefix>users/<email>/ (a friend of the bucket owner). The account list
	// is then kept in that folder, see S3Provider.Account.
	Account string `json:"account,omitempty"`
	// AccountID is the id the bucket owner gave that account, so the account
	// created on this device matches the owner's account list.
	AccountID string `json:"accountId,omitempty"`
}

var (
	bucketRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{1,61}[A-Za-z0-9]$`)
	regionRe = regexp.MustCompile(`^[a-z0-9-]{2,32}$`)
)

// DefaultS3Prefix is the folder used when none is given.
const DefaultS3Prefix = "termiyou/"

// Normalize trims and validates the settings and fills in the defaults.
func (s *S3Settings) Normalize() error {
	s.Bucket = strings.TrimSpace(s.Bucket)
	s.Region = strings.TrimSpace(s.Region)
	s.Endpoint = strings.TrimRight(strings.TrimSpace(s.Endpoint), "/")
	s.Prefix = strings.TrimSpace(s.Prefix)
	s.AccessKey = strings.TrimSpace(s.AccessKey)
	s.SecretKey = strings.TrimSpace(s.SecretKey)
	s.SessionToken = strings.TrimSpace(s.SessionToken)
	if !bucketRe.MatchString(s.Bucket) {
		return errors.New("enter a valid bucket name (3 to 63 letters, digits, dots, dashes)")
	}
	if s.Region == "" {
		s.Region = "us-east-1"
	}
	if !regionRe.MatchString(s.Region) {
		return errors.New("enter a valid region such as us-east-1")
	}
	if s.Endpoint != "" {
		u, err := url.Parse(s.Endpoint)
		if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") ||
			u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return errors.New("the endpoint must be an http(s) address such as https://minio.example.com")
		}
	}
	if s.Prefix == "" {
		s.Prefix = DefaultS3Prefix
	}
	s.Prefix = strings.TrimLeft(s.Prefix, "/")
	if s.Prefix != "" && !strings.HasSuffix(s.Prefix, "/") {
		s.Prefix += "/"
	}
	if len(s.Prefix) > 200 || strings.Contains(s.Prefix, "..") || strings.ContainsAny(s.Prefix, "\\\x00\r\n") {
		return errors.New("enter a valid folder name")
	}
	if s.AccessKey == "" || s.SecretKey == "" {
		return errors.New("the access key and the secret key are required")
	}
	s.Account = NormalizeEmail(s.Account)
	s.AccountID = strings.TrimSpace(s.AccountID)
	if s.Account != "" && ValidateEmail(s.Account) != nil {
		return errors.New("enter a valid email address for the account folder")
	}
	if len(s.AccountID) > 64 || strings.ContainsAny(s.AccountID, "/\\\x00\r\n") {
		return errors.New("invalid account id")
	}
	if len(s.AccessKey) > 256 || len(s.SecretKey) > 256 || len(s.SessionToken) > 4096 {
		return errors.New("a credential is too long")
	}
	return nil
}

// Provider builds the storage provider for these settings.
func (s S3Settings) Provider() *S3Provider {
	return &S3Provider{
		Base: S3Backend{
			Bucket:       s.Bucket,
			Region:       s.Region,
			Endpoint:     s.Endpoint,
			PathStyle:    s.PathStyle,
			AccessKey:    s.AccessKey,
			SecretKey:    s.SecretKey,
			SessionToken: s.SessionToken,
		},
		Prefix:  s.Prefix,
		Account: s.Account,
	}
}

// Service names the storage service for display: the endpoint host, or
// Amazon S3 when no endpoint is set.
func (s S3Settings) Service() string {
	if s.Endpoint == "" {
		return "Amazon S3"
	}
	if u, err := url.Parse(s.Endpoint); err == nil && u.Host != "" {
		return u.Host
	}
	return "S3-compatible storage"
}

// SyncFile keeps the S3Settings of an app in one private file.
type SyncFile struct {
	Path string
	mu   sync.Mutex
}

// NewSyncFile returns the settings file at path.
func NewSyncFile(path string) *SyncFile { return &SyncFile{Path: path} }

// Load reads the settings. ok is false when none are saved.
func (f *SyncFile) Load() (s S3Settings, ok bool, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, err := os.ReadFile(f.Path)
	if errors.Is(err, os.ErrNotExist) {
		return s, false, nil
	}
	if err != nil {
		return s, false, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return S3Settings{}, false, fmt.Errorf("parse %s: %w", filepath.Base(f.Path), err)
	}
	if err := s.Normalize(); err != nil {
		return S3Settings{}, false, fmt.Errorf("%s: %w", filepath.Base(f.Path), err)
	}
	return s, true, nil
}

// Save writes the settings with owner-only permissions.
func (f *SyncFile) Save(s S3Settings) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(f.Path), 0o700); err != nil {
		return err
	}
	tmp := f.Path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, f.Path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// Clear removes the saved settings.
func (f *SyncFile) Clear() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	err := os.Remove(f.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Probe checks that the bucket can be read, written with a conditional
// request and deleted from, using a throw-away object below the prefix.
func (p *S3Provider) Probe(ctx context.Context) error {
	// A key limited to one account can only write in that account's folder.
	where := p.prefix()
	if p.Account != "" {
		where = p.accountFolder()
	}
	b := p.backend(where + ".probe-" + NewID())
	if _, _, _, err := b.LoadVersion(ctx, ""); err != nil && !errors.Is(err, ErrNotFound) {
		return fmt.Errorf("cannot read from the bucket: %w", err)
	}
	if _, err := b.SaveVersion(ctx, []byte("termiyou connection test"), ""); err != nil {
		return fmt.Errorf("cannot write to the bucket: %w", err)
	}
	if err := b.Delete(ctx); err != nil {
		return fmt.Errorf("cannot delete from the bucket: %w", err)
	}
	return nil
}

// HasData reports whether the provider already holds an account index.
func HasData(ctx context.Context, p Provider) (bool, error) {
	_, err := p.Index().Load(ctx)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// CopyProvider copies the account index and every account's vault and keys
// from one provider to another, replacing what is there. The index is written
// last so a partial copy is never mistaken for a complete one. Recordings are
// not copied.
func CopyProvider(ctx context.Context, from, to Provider) error {
	return copyProvider(ctx, from, to, false, false)
}

// CopyProviderKeep is CopyProvider for a target that may hold accounts the
// source does not know. Those accounts stay listed: the written index is the
// source's accounts plus the target-only ones.
func CopyProviderKeep(ctx context.Context, from, to Provider) error {
	return copyProvider(ctx, from, to, true, false)
}

// CopyProviderNew is CopyProvider for a target that must still be empty. The
// vault, keys and index files are written only if they do not exist yet (a
// conditional create where the storage supports it), so a device that filled
// the target in the meantime is not overwritten; ErrConflict is returned at
// the first file that exists. A leftover from an interrupted earlier attempt
// also causes ErrConflict and must be removed by hand.
func CopyProviderNew(ctx context.Context, from, to Provider) error {
	return copyProvider(ctx, from, to, false, true)
}

func copyProvider(ctx context.Context, from, to Provider, keep, createOnly bool) error {
	ix, err := OpenIndex(ctx, from.Index())
	if err != nil {
		return err
	}
	copyOne := func(src, dst Backend) error {
		data, err := src.Load(ctx)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if createOnly {
			// Create-only: never replace an object another device wrote.
			if vb, ok := dst.(VersionedBackend); ok {
				_, err := vb.SaveVersion(ctx, data, "")
				return err
			}
		}
		return dst.Save(ctx, data)
	}
	for _, u := range ix.List() {
		if err := copyOne(from.Vault(u.Email), to.Vault(u.Email)); err != nil {
			return fmt.Errorf("copy vault: %w", err)
		}
		if err := copyOne(from.Keys(u.Email), to.Keys(u.Email)); err != nil {
			return fmt.Errorf("copy keys: %w", err)
		}
	}
	users := ix.List()
	if keep {
		tx, err := OpenIndex(ctx, to.Index())
		if err != nil {
			return fmt.Errorf("copy accounts: %w", err)
		}
		have := map[string]bool{}
		for _, u := range users {
			have[NormalizeEmail(u.Email)] = true
		}
		for _, u := range tx.List() {
			if !have[NormalizeEmail(u.Email)] {
				users = append(users, u)
			}
		}
	}
	var data []byte
	if keep {
		data, err = json.MarshalIndent(indexFile{Version: 1, Users: users}, "", "  ")
	} else {
		data, err = from.Index().Load(ctx)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
	}
	if err != nil {
		return fmt.Errorf("copy accounts: %w", err)
	}
	if vb, ok := to.Index().(VersionedBackend); ok && createOnly {
		if _, err := vb.SaveVersion(ctx, data, ""); err != nil {
			return fmt.Errorf("copy accounts: %w", err)
		}
		return nil
	}
	if err := to.Index().Save(ctx, data); err != nil {
		return fmt.Errorf("copy accounts: %w", err)
	}
	return nil
}
