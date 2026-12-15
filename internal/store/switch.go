package store

import (
	"context"
	"sync"
)

// SwitchProvider forwards to one provider that can be replaced while the
// program runs, so an app can start syncing to a bucket (or stop) without a
// restart.
//
// Index, Vault and Keys return backends that resolve the current provider on
// every call, so a store that was opened before a switch and is still in use by
// a running request writes to the new provider (where a stale version is
// refused) and never to the old one. Callers still close open accounts after a
// switch so stores start from the new provider's data.
type SwitchProvider struct {
	mu  sync.RWMutex
	cur Provider
}

// NewSwitchProvider starts with p.
func NewSwitchProvider(p Provider) *SwitchProvider { return &SwitchProvider{cur: p} }

// Current returns the provider in use.
func (s *SwitchProvider) Current() Provider {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cur
}

// Set makes p the provider in use.
func (s *SwitchProvider) Set(p Provider) {
	s.mu.Lock()
	s.cur = p
	s.mu.Unlock()
}

func (s *SwitchProvider) Index() Backend {
	return &switchBackend{get: func() Backend { return s.Current().Index() }}
}
func (s *SwitchProvider) Vault(email string) Backend {
	return &switchBackend{get: func() Backend { return s.Current().Vault(email) }}
}
func (s *SwitchProvider) Keys(email string) Backend {
	return &switchBackend{get: func() Backend { return s.Current().Keys(email) }}
}
func (s *SwitchProvider) Legacy() Backend            { return s.Current().Legacy() }
func (s *SwitchProvider) Describe() string           { return s.Current().Describe() }
func (s *SwitchProvider) RetireLegacy(ctx context.Context) error {
	return s.Current().RetireLegacy(ctx)
}
func (s *SwitchProvider) RemoveUser(ctx context.Context, email string) error {
	return s.Current().RemoveUser(ctx, email)
}

// switchBackend resolves the real backend on every call. It always offers
// versions: a backend without them is treated as changed on every check.
type switchBackend struct {
	get func() Backend
}

func (b *switchBackend) Load(ctx context.Context) ([]byte, error) { return b.get().Load(ctx) }
func (b *switchBackend) Save(ctx context.Context, data []byte) error {
	return b.get().Save(ctx, data)
}
func (b *switchBackend) Describe() string { return b.get().Describe() }

func (b *switchBackend) RemoveStale() {
	if c, ok := b.get().(interface{ RemoveStale() }); ok {
		c.RemoveStale()
	}
}

func (b *switchBackend) LoadVersion(ctx context.Context, have string) ([]byte, string, bool, error) {
	cur := b.get()
	if vb, ok := cur.(VersionedBackend); ok {
		return vb.LoadVersion(ctx, have)
	}
	data, err := cur.Load(ctx)
	return data, "", true, err
}

func (b *switchBackend) SaveVersion(ctx context.Context, data []byte, expect string) (string, error) {
	cur := b.get()
	if vb, ok := cur.(VersionedBackend); ok {
		return vb.SaveVersion(ctx, data, expect)
	}
	return "", cur.Save(ctx, data)
}
