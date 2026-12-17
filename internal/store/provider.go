package store

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// Provider hands out the per-object backends of a multi-user installation.
//
// Layout (file root dir, or S3 keys below the prefix):
//
//	users.json                 plaintext account index
//	users/<email>/vault.json   encrypted vault
//	users/<email>/keys.json    wrapped master secret
//
// Every account has a folder named by its normalised email address. The
// Vault, Keys and RemoveUser methods take that folder name and reject
// anything that is not a valid email, so nothing path-like reaches the disk.
type Provider interface {
	Index() Backend
	Vault(email string) Backend
	Keys(email string) Backend
	// Legacy is the single-user vault of older versions.
	Legacy() Backend
	// RetireLegacy takes the legacy vault out of use after it was migrated:
	// a file is renamed to <name>.migrated, an S3 object is deleted.
	RetireLegacy(ctx context.Context) error
	// RemoveUser deletes everything stored for the user (vault and keys).
	RemoveUser(ctx context.Context, email string) error
	Describe() string
}

// ErrBadUserID is returned for folder names that are not safe to use in a
// path or key.
var ErrBadUserID = errors.New("invalid account folder name")

// validUserID accepts only a normalised, valid email address, and refuses
// anything with a path separator or dot-dot as a second line of defence.
func validUserID(id string) error {
	if id != NormalizeEmail(id) || ValidateEmail(id) != nil {
		return ErrBadUserID
	}
	if strings.ContainsAny(id, "/\\") || strings.Contains(id, "..") {
		return ErrBadUserID
	}
	return nil
}

// UserDir is the local folder of an account below root: <root>/users/<email>.
func UserDir(root, email string) string { return filepath.Join(root, "users", email) }

// FileProvider keeps everything below a local root directory.
type FileProvider struct {
	Root       string
	LegacyPath string // defaults to <Root>/vault.json
}

// NewFileProvider creates the root with private permissions and removes
// leftover temp files of interrupted writes, which could hold plaintext.
func NewFileProvider(root, legacyPath string) (*FileProvider, error) {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	p := &FileProvider{Root: root, LegacyPath: legacyPath}
	if p.LegacyPath == "" {
		p.LegacyPath = filepath.Join(root, "vault.json")
	}
	p.removeStale()
	return p, nil
}

func (p *FileProvider) removeStale() {
	_ = os.Remove(filepath.Join(p.Root, "users.json.tmp"))
	_ = os.Remove(p.LegacyPath + ".tmp")
	_ = filepath.WalkDir(filepath.Join(p.Root, "users"), func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(path, ".tmp") {
			base := filepath.Base(path)
			if base == "vault.json.tmp" || base == "keys.json.tmp" {
				_ = os.Remove(path)
			}
		}
		return nil
	})
}

func (p *FileProvider) Describe() string { return "file:" + p.Root }

func (p *FileProvider) userDir(id string) string { return UserDir(p.Root, id) }

func (p *FileProvider) Index() Backend {
	return &FileBackend{Path: filepath.Join(p.Root, "users.json")}
}

// Vault returns a backend for the user's vault. An invalid id yields a
// backend that always fails, so a bad id can never reach the file system.
func (p *FileProvider) Vault(id string) Backend {
	if validUserID(id) != nil {
		return badBackend{}
	}
	return &FileBackend{Path: filepath.Join(p.userDir(id), "vault.json")}
}

func (p *FileProvider) Keys(id string) Backend {
	if validUserID(id) != nil {
		return badBackend{}
	}
	return &FileBackend{Path: filepath.Join(p.userDir(id), "keys.json")}
}

func (p *FileProvider) Legacy() Backend { return &FileBackend{Path: p.LegacyPath} }

func (p *FileProvider) RetireLegacy(ctx context.Context) error {
	err := os.Rename(p.LegacyPath, p.LegacyPath+".migrated")
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (p *FileProvider) RemoveUser(ctx context.Context, id string) error {
	if err := validUserID(id); err != nil {
		return err
	}
	return os.RemoveAll(p.userDir(id))
}

type badBackend struct{}

func (badBackend) Load(context.Context) ([]byte, error) { return nil, ErrBadUserID }
func (badBackend) Save(context.Context, []byte) error   { return ErrBadUserID }
func (badBackend) Delete(context.Context) error         { return ErrBadUserID }
func (badBackend) Describe() string                     { return "invalid" }

// RecordingObject is one remote recording (an encrypted .cast file).
type RecordingObject interface {
	Load(ctx context.Context) ([]byte, error)
	Save(ctx context.Context, data []byte) error
	Delete(ctx context.Context) error
}

// RemoteRecordings is implemented by providers that keep recordings in shared
// storage (S3), so instances pointing at the same bucket see each other's
// recordings. The local recordings directory then only caches them.
type RemoteRecordings interface {
	// RecordingObject returns the object for a recording id (32 hex chars) of
	// the account folder email. Invalid names yield an object that fails.
	RecordingObject(email, id string) RecordingObject
	// ListRecordings returns the ids of the account's remote recordings.
	ListRecordings(ctx context.Context, email string) ([]string, error)
}

// S3Provider keeps the same layout as object keys below Prefix.
type S3Provider struct {
	// Base carries bucket, region, endpoint and credentials; its Key is ignored.
	Base      S3Backend
	Prefix    string // e.g. "termiyou/"; normalised to end with '/' unless empty
	LegacyKey string // object key of the single-user vault
	// Account limits the provider to one account's folder,
	// <prefix>users/<Account>/, for a key that cannot reach the rest of the
	// bucket. The account list is then <prefix>users/<Account>/account.json,
	// holding that account only, instead of the shared <prefix>users.json.
	Account string

	capsOnce sync.Once
}

func (p *S3Provider) prefix() string {
	pre := strings.TrimLeft(p.Prefix, "/")
	if pre != "" && !strings.HasSuffix(pre, "/") {
		pre += "/"
	}
	return pre
}

func (p *S3Provider) backend(key string) *S3Backend {
	// One S3Caps for all backends of this provider, so the first answer that
	// conditional requests are unsupported is remembered everywhere.
	p.capsOnce.Do(func() {
		if p.Base.Caps == nil {
			p.Base.Caps = &S3Caps{}
		}
	})
	b := p.Base
	b.Key = key
	return &b
}

var recordingIDOK = regexp.MustCompile(`^[0-9a-f]{32}$`)

// RecordingObject implements RemoteRecordings.
func (p *S3Provider) RecordingObject(email, id string) RecordingObject {
	if validUserID(email) != nil || !recordingIDOK.MatchString(id) {
		return badBackend{}
	}
	b := p.backend(p.prefix() + "users/" + email + "/recordings/" + id + ".cast")
	b.ContentType = "application/octet-stream"
	return b
}

// ListRecordings implements RemoteRecordings.
func (p *S3Provider) ListRecordings(ctx context.Context, email string) ([]string, error) {
	if err := validUserID(email); err != nil {
		return nil, err
	}
	pre := p.prefix() + "users/" + email + "/recordings/"
	keys, err := p.backend("").List(ctx, pre)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, k := range keys {
		name := strings.TrimSuffix(strings.TrimPrefix(k, pre), ".cast")
		if strings.HasPrefix(k, pre) && strings.HasSuffix(k, ".cast") && recordingIDOK.MatchString(name) {
			ids = append(ids, name)
		}
	}
	return ids, nil
}

func (p *S3Provider) Describe() string {
	return fmt.Sprintf("s3://%s/%s", p.Base.Bucket, p.prefix())
}

// Index is the account list: the shared users.json, or the one-account list
// in the folder of a provider limited to one account.
func (p *S3Provider) Index() Backend {
	if p.Account != "" {
		return p.backend(p.accountFolder() + "account.json")
	}
	return p.backend(p.prefix() + "users.json")
}

// accountFolder is <prefix>users/<Account>/.
func (p *S3Provider) accountFolder() string { return p.prefix() + "users/" + p.Account + "/" }

func (p *S3Provider) Vault(id string) Backend {
	if validUserID(id) != nil {
		return badBackend{}
	}
	return p.backend(p.prefix() + "users/" + id + "/vault.json")
}

func (p *S3Provider) Keys(id string) Backend {
	if validUserID(id) != nil {
		return badBackend{}
	}
	return p.backend(p.prefix() + "users/" + id + "/keys.json")
}

// Legacy returns the single-user vault object. Without a LegacyKey (app sync
// and keys limited to one account's folder) there is none: an empty key would address the bucket
// itself, whose listing must not be read as a vault.
func (p *S3Provider) Legacy() Backend {
	if strings.TrimSpace(p.LegacyKey) == "" {
		return noLegacy{}
	}
	return p.backend(p.LegacyKey)
}

// noLegacy is a legacy vault that does not exist.
type noLegacy struct{}

func (noLegacy) Load(context.Context) ([]byte, error) { return nil, ErrNotFound }
func (noLegacy) Save(context.Context, []byte) error {
	return errors.New("no legacy vault on this storage")
}
func (noLegacy) Delete(context.Context) error { return nil }
func (noLegacy) Describe() string             { return "none" }

// RetireLegacy deletes the legacy object. The caller has already saved the
// copy under users/<email>/.
func (p *S3Provider) RetireLegacy(ctx context.Context) error {
	if strings.TrimSpace(p.LegacyKey) == "" {
		return nil
	}
	return p.backend(p.LegacyKey).Delete(ctx)
}

func (p *S3Provider) RemoveUser(ctx context.Context, id string) error {
	if err := validUserID(id); err != nil {
		return err
	}
	pre := p.prefix() + "users/" + id + "/"
	keys, err := p.backend("").List(ctx, pre)
	if err != nil {
		return err
	}
	for _, k := range keys {
		if !strings.HasPrefix(k, pre) {
			continue
		}
		if err := p.backend(k).Delete(ctx); err != nil {
			return err
		}
	}
	return nil
}
