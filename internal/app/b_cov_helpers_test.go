package app

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"termiyou/internal/store"
)

var errBCovInjected = errors.New("injected storage failure")

// bcovProv wraps a FileProvider and fails Load or Save of the chosen objects
// while the matching flag is set.
type bcovProv struct {
	*store.FileProvider
	keysLoad, keysSave   atomic.Bool
	vaultLoad, vaultSave atomic.Bool
	indexSave, indexLoad atomic.Bool
	legacyLoad           atomic.Bool
	removeUser           atomic.Bool
	keysLoadNth          atomic.Int32 // fail the Nth keys load from now (1 = next)
}

type bcovBackend struct {
	store.Backend
	load, save *atomic.Bool
	nth        *atomic.Int32
}

func (b *bcovBackend) loadFails() bool {
	if b.load.Load() {
		return true
	}
	return b.nth != nil && b.nth.Load() > 0 && b.nth.Add(-1) == 0
}

func (b *bcovBackend) Load(ctx context.Context) ([]byte, error) {
	if b.loadFails() {
		return nil, errBCovInjected
	}
	return b.Backend.Load(ctx)
}

func (b *bcovBackend) Save(ctx context.Context, data []byte) error {
	if b.save.Load() {
		return errBCovInjected
	}
	return b.Backend.Save(ctx, data)
}

func (b *bcovBackend) LoadVersion(ctx context.Context, have string) ([]byte, string, bool, error) {
	if b.loadFails() {
		return nil, "", false, errBCovInjected
	}
	return b.Backend.(store.VersionedBackend).LoadVersion(ctx, have)
}

func (b *bcovBackend) SaveVersion(ctx context.Context, data []byte, expect string) (string, error) {
	if b.save.Load() {
		return "", errBCovInjected
	}
	return b.Backend.(store.VersionedBackend).SaveVersion(ctx, data, expect)
}

var bcovNever atomic.Bool

func (p *bcovProv) Index() store.Backend {
	return &bcovBackend{Backend: p.FileProvider.Index(), load: &p.indexLoad, save: &p.indexSave}
}

func (p *bcovProv) Vault(email string) store.Backend {
	return &bcovBackend{Backend: p.FileProvider.Vault(email), load: &p.vaultLoad, save: &p.vaultSave}
}

func (p *bcovProv) Keys(email string) store.Backend {
	return &bcovBackend{Backend: p.FileProvider.Keys(email), load: &p.keysLoad, save: &p.keysSave, nth: &p.keysLoadNth}
}

func (p *bcovProv) Legacy() store.Backend {
	return &bcovBackend{Backend: p.FileProvider.Legacy(), load: &p.legacyLoad, save: &bcovNever}
}

func (p *bcovProv) RemoveUser(ctx context.Context, email string) error {
	if p.removeUser.Load() {
		return errBCovInjected
	}
	return p.FileProvider.RemoveUser(ctx, email)
}

// bcovServer starts a test server on a failure-injecting provider.
func bcovServer(t *testing.T, mod func(*Config)) (*tenv, *bcovProv) {
	t.Helper()
	var fp *bcovProv
	e := newTestServer(t, func(c *Config) {
		fp = &bcovProv{FileProvider: c.Provider.(*store.FileProvider)}
		c.Provider = fp
		if mod != nil {
			mod(c)
		}
	})
	return e, fp
}

func bcovContains(t *testing.T, body map[string]any, key, want string) {
	t.Helper()
	s, _ := body[key].(string)
	if !strings.Contains(s, want) {
		t.Fatalf("%s = %q, want substring %q (body %v)", key, s, want, body)
	}
}
