package store

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
)

// condS3 is a path-style S3 server with ETags and conditional requests:
// If-None-Match on GET (304) and on PUT ("*"), If-Match on PUT (412). With
// noCond set it answers 501 NotImplemented to any conditional request, like
// S3-compatible services that lack them.
type condS3 struct {
	mu        sync.Mutex
	objs      map[string][]byte
	noCond    bool
	condPuts  int
	lastCond  string // Authorization header of the last conditional PUT
	notModded int    // GETs answered with 304
}

func newCondS3() *condS3 { return &condS3{objs: map[string][]byte{}} }

func condETag(b []byte) string {
	s := md5.Sum(b)
	return `"` + hex.EncodeToString(s[:]) + `"`
}

func (f *condS3) keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for k := range f.objs {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (f *condS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") {
		http.Error(w, "unsigned", http.StatusForbidden)
		return
	}
	key := strings.TrimPrefix(r.URL.Path, "/bkt/")
	ifMatch, ifNone := r.Header.Get("If-Match"), r.Header.Get("If-None-Match")
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.noCond && (ifMatch != "" || ifNone != "") {
		w.WriteHeader(http.StatusNotImplemented)
		_, _ = io.WriteString(w, "<Error><Code>NotImplemented</Code></Error>")
		return
	}
	switch r.Method {
	case http.MethodPut:
		b, _ := io.ReadAll(r.Body)
		cur, exists := f.objs[key]
		if ifNone == "*" && exists {
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		if ifMatch != "" && (!exists || (ifMatch != "*" && ifMatch != condETag(cur))) {
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		if ifMatch != "" || ifNone != "" {
			f.condPuts++
			f.lastCond = r.Header.Get("Authorization")
		}
		f.objs[key] = b
		w.Header().Set("ETag", condETag(b))
	case http.MethodDelete:
		delete(f.objs, key)
		w.WriteHeader(http.StatusNoContent)
	case http.MethodGet:
		if key == "" {
			prefix := r.URL.Query().Get("prefix")
			var res struct {
				XMLName  xml.Name `xml:"ListBucketResult"`
				Contents []struct {
					Key string
				}
				IsTruncated bool
			}
			for k := range f.objs {
				if strings.HasPrefix(k, prefix) {
					res.Contents = append(res.Contents, struct{ Key string }{k})
				}
			}
			_ = xml.NewEncoder(w).Encode(res)
			return
		}
		b, ok := f.objs[key]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("ETag", condETag(b))
		if ifNone != "" && ifNone == condETag(b) {
			f.notModded++
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write(b)
	}
}

func newCondProvider(t *testing.T) (*condS3, *S3Provider) {
	t.Helper()
	fake := newCondS3()
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	return fake, &S3Provider{
		Base: S3Backend{
			Bucket: "bkt", Region: "us-east-1", Endpoint: srv.URL, PathStyle: true,
			AccessKey: "ak", SecretKey: "sk", Client: srv.Client(),
		},
		Prefix:    "termiyou/",
		LegacyKey: "termiyou/vault.json",
	}
}

func addHost(id, label string) func(v *Vault) error {
	return func(v *Vault) error {
		v.Hosts = append(v.Hosts, Host{Meta: Meta{ID: id}, Label: label})
		return nil
	}
}

func hostIDs(s *Store) string {
	var ids []string
	s.Read(func(v *Vault) {
		for _, h := range v.Hosts {
			ids = append(ids, h.ID)
		}
	})
	sort.Strings(ids)
	return strings.Join(ids, ",")
}

func TestStoreNoLostUpdate(t *testing.T) {
	_, p := newCondProvider(t)
	ctx := context.Background()
	const email = "a@example.com"
	a, err := Open(ctx, p.Vault(email), "master-secret")
	if err != nil {
		t.Fatal(err)
	}
	b, err := Open(ctx, p.Vault(email), "master-secret")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Update(addHost("h1", "one")); err != nil {
		t.Fatal(err)
	}
	// B never reloaded: its Update must refresh first and keep A's host.
	if err := b.Update(addHost("h2", "two")); err != nil {
		t.Fatal(err)
	}
	if got := hostIDs(b); got != "h1,h2" {
		t.Fatalf("B hosts %q, want h1,h2", got)
	}
	if got := hostIDs(a); got != "h1" {
		t.Fatalf("A hosts before refresh %q, want h1", got)
	}
	changed, err := a.Refresh(ctx)
	if err != nil || !changed {
		t.Fatalf("A refresh: changed=%v err=%v", changed, err)
	}
	if got := hostIDs(a); got != "h1,h2" {
		t.Fatalf("A hosts after refresh %q", got)
	}
	if a.Version() == "" || a.Version() != b.Version() {
		t.Fatalf("versions differ: %q %q", a.Version(), b.Version())
	}
	if changed, err := a.Refresh(ctx); err != nil || changed {
		t.Fatalf("second refresh: changed=%v err=%v", changed, err)
	}
}

// hookBackend runs hook once, just before the first conditional save, to
// simulate another instance writing in between.
type hookBackend struct {
	VersionedBackend
	hook func()
	once sync.Once
}

func (h *hookBackend) SaveVersion(ctx context.Context, data []byte, expect string) (string, error) {
	h.once.Do(h.hook)
	return h.VersionedBackend.SaveVersion(ctx, data, expect)
}

func TestStoreRetriesOnConflict(t *testing.T) {
	_, p := newCondProvider(t)
	ctx := context.Background()
	const email = "a@example.com"
	other, err := Open(ctx, p.Vault(email), "master-secret")
	if err != nil {
		t.Fatal(err)
	}
	hb := &hookBackend{VersionedBackend: p.Vault(email).(VersionedBackend)}
	hb.hook = func() {
		if err := other.Update(addHost("h2", "two")); err != nil {
			t.Error(err)
		}
	}
	a, err := Open(ctx, hb, "master-secret")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Update(addHost("h1", "one")); err != nil {
		t.Fatal(err)
	}
	if got := hostIDs(a); got != "h1,h2" {
		t.Fatalf("hosts after conflict retry %q, want h1,h2", got)
	}
	c, err := Open(ctx, p.Vault(email), "master-secret")
	if err != nil {
		t.Fatal(err)
	}
	if got := hostIDs(c); got != "h1,h2" {
		t.Fatalf("stored hosts %q, want h1,h2", got)
	}
}

func TestStoreFallbackWithoutConditionalWrites(t *testing.T) {
	fake, p := newCondProvider(t)
	fake.noCond = true
	ctx := context.Background()
	const email = "a@example.com"
	a, err := Open(ctx, p.Vault(email), "master-secret")
	if err != nil {
		t.Fatal(err)
	}
	b, err := Open(ctx, p.Vault(email), "master-secret")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Update(addHost("h1", "one")); err != nil {
		t.Fatalf("update without conditional writes: %v", err)
	}
	if err := b.Update(addHost("h2", "two")); err != nil {
		t.Fatal(err)
	}
	if !p.Base.Caps.noCond.Load() {
		t.Error("the provider should remember that conditional requests are unsupported")
	}
	if fake.condPuts != 0 {
		t.Errorf("conditional PUTs accepted by a service that rejects them: %d", fake.condPuts)
	}
	if got := hostIDs(b); got != "h1,h2" {
		t.Fatalf("hosts %q, want h1,h2", got)
	}
}

func TestConditionalHeadersAreSigned(t *testing.T) {
	fake, p := newCondProvider(t)
	ctx := context.Background()
	if _, err := Open(ctx, p.Vault("a@example.com"), "master-secret"); err != nil {
		t.Fatal(err)
	}
	s, _ := Open(ctx, p.Vault("a@example.com"), "master-secret")
	if err := s.Update(addHost("h1", "one")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fake.lastCond, "if-none-match") {
		t.Errorf("create should send a signed If-None-Match, got %q", fake.lastCond)
	}
	if err := s.Update(addHost("h2", "two")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fake.lastCond, "if-match") {
		t.Errorf("update should send a signed If-Match, got %q", fake.lastCond)
	}
	if fake.notModded == 0 {
		t.Error("expected at least one 304 from a conditional GET")
	}
}

func TestIndexTwoInstances(t *testing.T) {
	_, p := newCondProvider(t)
	ctx := context.Background()
	one, err := OpenIndex(ctx, p.Index())
	if err != nil {
		t.Fatal(err)
	}
	two, err := OpenIndex(ctx, p.Index())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := one.Create("a@example.com", RoleAdmin); err != nil {
		t.Fatal(err)
	}
	// Instance two has not refreshed and creates another account.
	if _, err := two.Create("b@example.com", RoleUser); err != nil {
		t.Fatal(err)
	}
	if two.Count() != 2 {
		t.Fatalf("instance two sees %d accounts, want 2", two.Count())
	}
	if err := one.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if one.Count() != 2 {
		t.Fatalf("instance one sees %d accounts after refresh, want 2", one.Count())
	}
	// The same email on two instances is a duplicate.
	if _, err := one.Create("c@example.com", RoleUser); err != nil {
		t.Fatal(err)
	}
	if _, err := two.Create("c@example.com", RoleUser); !errors.Is(err, ErrUserExists) {
		t.Fatalf("duplicate across instances: %v", err)
	}
	// A disable done on one instance shows on the other after Refresh.
	u, _ := one.ByEmail("b@example.com")
	if err := one.SetDisabled(u.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := two.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := two.ByEmail("b@example.com"); !got.Disabled {
		t.Error("disable not visible on the other instance")
	}
}

func TestIndexConcurrentCreates(t *testing.T) {
	_, p := newCondProvider(t)
	ctx := context.Background()
	ixs := make([]*Index, 4)
	for i := range ixs {
		ix, err := OpenIndex(ctx, p.Index())
		if err != nil {
			t.Fatal(err)
		}
		ixs[i] = ix
	}
	var wg sync.WaitGroup
	for i, ix := range ixs {
		wg.Add(1)
		go func(i int, ix *Index) {
			defer wg.Done()
			email := string(rune('a'+i)) + "@example.com"
			if _, err := ix.Create(email, RoleUser); err != nil {
				t.Errorf("create %s: %v", email, err)
			}
		}(i, ix)
	}
	wg.Wait()
	final, err := OpenIndex(ctx, p.Index())
	if err != nil {
		t.Fatal(err)
	}
	if final.Count() != 4 {
		t.Fatalf("stored %d accounts, want 4 (a signup was lost)", final.Count())
	}
}

func TestKeysConditionalWrite(t *testing.T) {
	_, p := newCondProvider(t)
	ctx := context.Background()
	const email = "a@example.com"
	keys, master, _, err := CreateKeys("first key 123456")
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveKeys(ctx, p.Keys(email), keys); err != nil {
		t.Fatal(err)
	}
	k1, err := LoadKeys(ctx, p.Keys(email))
	if err != nil {
		t.Fatal(err)
	}
	k2, err := LoadKeys(ctx, p.Keys(email))
	if err != nil {
		t.Fatal(err)
	}
	if err := k1.RewrapKey(master, "second key 123456"); err != nil {
		t.Fatal(err)
	}
	if err := SaveKeys(ctx, p.Keys(email), k1); err != nil {
		t.Fatal(err)
	}
	if _, err := k2.RewrapRecovery(master); err != nil {
		t.Fatal(err)
	}
	if err := SaveKeys(ctx, p.Keys(email), k2); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale keys save: %v, want ErrConflict", err)
	}
	// The stored file is still the one k1 wrote.
	cur, err := LoadKeys(ctx, p.Keys(email))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cur.UnlockWithKey("second key 123456"); err != nil {
		t.Errorf("key change was lost: %v", err)
	}
}

func TestFileBackendVersions(t *testing.T) {
	ctx := context.Background()
	b := &FileBackend{Path: filepath.Join(t.TempDir(), "sub", "x.json")}
	if _, _, _, err := b.LoadVersion(ctx, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing file: %v", err)
	}
	v1, err := b.SaveVersion(ctx, []byte("one"), "")
	if err != nil || v1 == "" {
		t.Fatalf("create: %q %v", v1, err)
	}
	if _, err := b.SaveVersion(ctx, []byte("again"), ""); !errors.Is(err, ErrConflict) {
		t.Fatalf("create over existing file: %v, want ErrConflict", err)
	}
	if data, _, changed, err := b.LoadVersion(ctx, v1); err != nil || changed || data != nil {
		t.Fatalf("unchanged load: %q changed=%v err=%v", data, changed, err)
	}
	v2, err := b.SaveVersion(ctx, []byte("second, longer"), v1)
	if err != nil || v2 == v1 {
		t.Fatalf("update: %q %v", v2, err)
	}
	if _, err := b.SaveVersion(ctx, []byte("stale"), v1); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale update: %v, want ErrConflict", err)
	}
	data, ver, changed, err := b.LoadVersion(ctx, v1)
	if err != nil || !changed || string(data) != "second, longer" || ver != v2 {
		t.Fatalf("changed load: %q %q changed=%v err=%v", data, ver, changed, err)
	}
}

func TestRemoteRecordings(t *testing.T) {
	fake, p := newCondProvider(t)
	ctx := context.Background()
	const email = "a@example.com"
	id := strings.Repeat("ab", 16)
	obj := p.RecordingObject(email, id)
	if _, err := obj.Load(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing recording: %v", err)
	}
	if err := obj.Save(ctx, []byte("cast-bytes")); err != nil {
		t.Fatal(err)
	}
	want := "termiyou/users/a@example.com/recordings/" + id + ".cast"
	if got := fake.keys(); len(got) != 1 || got[0] != want {
		t.Fatalf("object keys %v, want %s", got, want)
	}
	if data, err := obj.Load(ctx); err != nil || string(data) != "cast-bytes" {
		t.Fatalf("load: %q %v", data, err)
	}
	ids, err := p.ListRecordings(ctx, email)
	if err != nil || len(ids) != 1 || ids[0] != id {
		t.Fatalf("list: %v %v", ids, err)
	}
	if err := obj.Delete(ctx); err != nil {
		t.Fatal(err)
	}
	if len(fake.keys()) != 0 {
		t.Fatalf("object not deleted: %v", fake.keys())
	}
	for _, bad := range []string{"../x", "zz", strings.Repeat("A", 32), ""} {
		if err := p.RecordingObject(email, bad).Save(ctx, []byte("x")); !errors.Is(err, ErrBadUserID) {
			t.Errorf("id %q: %v, want ErrBadUserID", bad, err)
		}
	}
	if err := p.RecordingObject("../x@example.com", id).Save(ctx, []byte("x")); !errors.Is(err, ErrBadUserID) {
		t.Errorf("bad email: %v", err)
	}
	// Removing the account removes its recordings too.
	_ = p.RecordingObject(email, id).Save(ctx, []byte("x"))
	if err := p.RemoveUser(ctx, email); err != nil {
		t.Fatal(err)
	}
	if len(fake.keys()) != 0 {
		t.Fatalf("RemoveUser left objects: %v", fake.keys())
	}
}
