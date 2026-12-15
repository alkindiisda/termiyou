package store

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
)

// plainBackend has no versions, to exercise the SwitchProvider fallbacks.
type plainBackend struct {
	data    []byte
	stale   int
	saveErr error
}

func (b *plainBackend) Load(context.Context) ([]byte, error) { return b.data, nil }
func (b *plainBackend) Save(_ context.Context, d []byte) error {
	b.data = d
	return b.saveErr
}
func (b *plainBackend) Describe() string { return "plain" }
func (b *plainBackend) RemoveStale()     { b.stale++ }

func TestSwitchProviderForwardsAndSwitches(t *testing.T) {
	ctx := context.Background()
	uid := "user@example.com"
	dirA, dirB := t.TempDir(), t.TempDir()
	a, err := NewFileProvider(dirA, filepath.Join(dirA, "legacy.json"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewFileProvider(dirB, filepath.Join(dirB, "legacy.json"))
	if err != nil {
		t.Fatal(err)
	}
	sp := NewSwitchProvider(a)
	if sp.Current() != Provider(a) || sp.Describe() != a.Describe() {
		t.Fatalf("current provider: %s", sp.Describe())
	}

	// A backend taken before a switch writes to the provider in use after it.
	vault := sp.Vault(uid)
	if err := vault.Save(ctx, []byte("one")); err != nil {
		t.Fatal(err)
	}
	if got, _ := a.Vault(uid).Load(ctx); !bytes.Equal(got, []byte("one")) {
		t.Fatalf("A vault: %q", got)
	}
	sp.Set(b)
	if err := vault.Save(ctx, []byte("two")); err != nil {
		t.Fatal(err)
	}
	if got, _ := b.Vault(uid).Load(ctx); !bytes.Equal(got, []byte("two")) {
		t.Fatalf("B vault after switch: %q", got)
	}
	if got, _ := a.Vault(uid).Load(ctx); !bytes.Equal(got, []byte("one")) {
		t.Fatalf("A vault must not change after switch: %q", got)
	}
	if vault.Describe() != b.Vault(uid).Describe() {
		t.Fatalf("describe: %s", vault.Describe())
	}

	// Index, Keys and Legacy resolve through the current provider.
	if err := sp.Index().Save(ctx, []byte("idx")); err != nil {
		t.Fatal(err)
	}
	if err := sp.Keys(uid).Save(ctx, []byte("keys")); err != nil {
		t.Fatal(err)
	}
	if got, _ := b.Index().Load(ctx); !bytes.Equal(got, []byte("idx")) {
		t.Fatalf("index: %q", got)
	}
	if got, _ := b.Keys(uid).Load(ctx); !bytes.Equal(got, []byte("keys")) {
		t.Fatalf("keys: %q", got)
	}
	if sp.Legacy().Describe() != b.Legacy().Describe() {
		t.Fatalf("legacy: %s", sp.Legacy().Describe())
	}

	// Versioned backends keep their versions through the switch.
	data, ver, changed, err := sp.Vault(uid).(VersionedBackend).LoadVersion(ctx, "")
	if err != nil || !changed || !bytes.Equal(data, []byte("two")) {
		t.Fatalf("LoadVersion: %q %q %v %v", data, ver, changed, err)
	}
	if _, err := sp.Vault(uid).(VersionedBackend).SaveVersion(ctx, []byte("three"), ver); err != nil {
		t.Fatalf("SaveVersion: %v", err)
	}
	sp.Vault(uid).(interface{ RemoveStale() }).RemoveStale()

	if err := sp.RetireLegacy(ctx); err != nil {
		t.Fatalf("RetireLegacy: %v", err)
	}
	if err := sp.RemoveUser(ctx, uid); err != nil {
		t.Fatalf("RemoveUser: %v", err)
	}
	if got, _ := b.Vault(uid).Load(ctx); len(got) != 0 {
		t.Fatalf("user vault must be removed: %q", got)
	}
}

func TestSwitchBackendWithoutVersions(t *testing.T) {
	ctx := context.Background()
	pb := &plainBackend{data: []byte("x")}
	sb := &switchBackend{get: func() Backend { return pb }}

	data, ver, changed, err := sb.LoadVersion(ctx, "anything")
	if err != nil || ver != "" || !changed || string(data) != "x" {
		t.Fatalf("plain LoadVersion must always report a change: %q %q %v %v", data, ver, changed, err)
	}
	if _, err := sb.SaveVersion(ctx, []byte("y"), ""); err != nil || string(pb.data) != "y" {
		t.Fatalf("plain SaveVersion: %v %q", err, pb.data)
	}
	sb.RemoveStale()
	if pb.stale != 1 {
		t.Fatalf("RemoveStale must reach the backend: %d", pb.stale)
	}
	if sb.Describe() != "plain" {
		t.Fatalf("describe: %s", sb.Describe())
	}
	// A backend without RemoveStale is a no-op, not a panic.
	(&switchBackend{get: func() Backend { return badBackend{} }}).RemoveStale()
}
