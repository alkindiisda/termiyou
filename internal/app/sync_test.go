package app

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/xml"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"termiyou/internal/store"
)

// syncS3 is a path-style S3 server with ETags and conditional requests.
type syncS3 struct {
	mu   sync.Mutex
	objs map[string][]byte
}

func syncETag(b []byte) string {
	s := md5.Sum(b)
	return `"` + hex.EncodeToString(s[:]) + `"`
}

func (f *syncS3) has(key string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.objs[key]
	return ok
}

func (f *syncS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") {
		http.Error(w, "unsigned", http.StatusForbidden)
		return
	}
	key := strings.TrimPrefix(r.URL.Path, "/bkt/")
	ifMatch, ifNone := r.Header.Get("If-Match"), r.Header.Get("If-None-Match")
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.Method {
	case http.MethodPut:
		b, _ := io.ReadAll(r.Body)
		cur, exists := f.objs[key]
		if (ifNone == "*" && exists) ||
			(ifMatch != "" && (!exists || (ifMatch != "*" && ifMatch != syncETag(cur)))) {
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		f.objs[key] = b
		w.Header().Set("ETag", syncETag(b))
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
		w.Header().Set("ETag", syncETag(b))
		if ifNone != "" && ifNone == syncETag(b) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write(b)
	}
}

// newSyncInstance starts one Termiyou server on the shared S3 provider, as a
// second computer pointing at the same bucket would be. Each instance has its
// own recordings cache directory.
func newSyncInstance(t *testing.T, p store.Provider) *tenv {
	t.Helper()
	e := newTestServerAt(t, t.TempDir(), func(c *Config) {
		c.Provider = p
		c.SyncInterval = 50 * time.Millisecond
	})
	t.Cleanup(e.srv.Close)
	e.addr = startSSHServer(t)
	return e
}

func newSyncProvider(t *testing.T) (*syncS3, *store.S3Provider) {
	t.Helper()
	fake := &syncS3{objs: map[string][]byte{}}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	return fake, &store.S3Provider{
		Base: store.S3Backend{
			Bucket: "bkt", Region: "us-east-1", Endpoint: srv.URL, PathStyle: true,
			AccessKey: "ak", SecretKey: "sk", Client: srv.Client(),
		},
		Prefix:    "termiyou/",
		LegacyKey: "termiyou/vault.json",
	}
}

// eventually polls cond until it holds or five seconds pass.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func hasHost(e *tenv, c *http.Client, label string) bool {
	var hosts []store.Host
	if e.doAs(c, "GET", "/api/hosts", nil, &hosts) != 200 {
		return false
	}
	for _, h := range hosts {
		if h.Label == label {
			return true
		}
	}
	return false
}

func TestSyncAcrossInstances(t *testing.T) {
	fake, prov := newSyncProvider(t)
	a := newSyncInstance(t, prov)
	b := newSyncInstance(t, prov)

	// An account created on A logs in on B with the same key, although B
	// loaded its (empty) account list before the sign-up.
	a.c = a.signup(adminName, unlockKey)
	bc, code, _ := b.login(adminName, unlockKey)
	if code != 200 {
		t.Fatalf("login on B: %d", code)
	}
	b.c = bc
	if _, code, _ := b.login(adminName, "not the right key 1"); code != 401 {
		t.Fatalf("wrong key on B: %d", code)
	}

	// A host added on A shows up on B, and the other way around.
	if c := a.do("POST", "/api/hosts", map[string]any{"label": "from-a", "address": "10.0.0.1", "port": 22, "username": "u"}, nil); c != 201 {
		t.Fatalf("add host on A: %d", c)
	}
	eventually(t, "A's host on B", func() bool { return hasHost(b, b.c, "from-a") })
	if c := b.do("POST", "/api/hosts", map[string]any{"label": "from-b", "address": "10.0.0.2", "port": 22, "username": "u"}, nil); c != 201 {
		t.Fatalf("add host on B: %d", c)
	}
	eventually(t, "B's host on A", func() bool { return hasHost(a, a.c, "from-b") })
	if !hasHost(a, a.c, "from-a") || !hasHost(b, b.c, "from-b") {
		t.Fatal("an update was lost")
	}

	// Simultaneous edits on both instances are merged, none is lost.
	var wg sync.WaitGroup
	for i, e := range []*tenv{a, b} {
		for j := 0; j < 3; j++ {
			wg.Add(1)
			go func(e *tenv, label string) {
				defer wg.Done()
				if c := e.do("POST", "/api/hosts", map[string]any{"label": label, "address": "10.0.1.1", "port": 22, "username": "u"}, nil); c != 201 {
					t.Errorf("add %s: %d", label, c)
				}
			}(e, "par-"+strconv.Itoa(i)+"-"+strconv.Itoa(j))
		}
	}
	wg.Wait()
	for i := 0; i < 2; i++ {
		for j := 0; j < 3; j++ {
			label := "par-" + strconv.Itoa(i) + "-" + strconv.Itoa(j)
			eventually(t, label+" on A", func() bool { return hasHost(a, a.c, label) })
			eventually(t, label+" on B", func() bool { return hasHost(b, b.c, label) })
		}
	}

	// The version endpoint reports the same value on both once they are in sync.
	eventually(t, "equal vault versions", func() bool {
		var va, vb map[string]string
		a.do("GET", "/api/vault/version", nil, &va)
		b.do("GET", "/api/vault/version", nil, &vb)
		return va["version"] != "" && va["version"] == vb["version"]
	})

	// A user disabled on A loses the session on B within a sync tick.
	bobA := a.signup("bob", bobKey)
	bobB, code, _ := b.login("bob", bobKey)
	if code != 200 {
		t.Fatalf("bob login on B: %d", code)
	}
	if c := b.doAs(bobB, "GET", "/api/hosts", nil, nil); c != 200 {
		t.Fatalf("bob on B before disable: %d", c)
	}
	var users []map[string]any
	if c := a.do("GET", "/api/admin/users", nil, &users); c != 200 {
		t.Fatalf("list users: %d", c)
	}
	bobID := ""
	for _, u := range users {
		if u["email"] == em("bob") {
			bobID, _ = u["id"].(string)
		}
	}
	if bobID == "" {
		t.Fatalf("bob not listed: %v", users)
	}
	if c := a.do("POST", "/api/admin/users/"+bobID+"/disable", map[string]any{}, nil); c != 200 {
		t.Fatalf("disable: %d", c)
	}
	eventually(t, "bob's session on B to close", func() bool {
		return b.doAs(bobB, "GET", "/api/hosts", nil, nil) == 401
	})
	if c := a.doAs(bobA, "GET", "/api/hosts", nil, nil); c != 401 {
		t.Fatalf("bob on A after disable: %d", c)
	}
	if _, code, _ := b.login("bob", bobKey); code != 401 {
		t.Fatalf("disabled bob can log in on B: %d", code)
	}

	// A recording made on A is stored in S3 and readable on B.
	host, port, _ := net.SplitHostPort(a.addr)
	pn, _ := strconv.Atoi(port)
	var h store.Host
	if c := a.do("POST", "/api/hosts", map[string]any{"label": "rec", "address": host, "port": pn, "username": "u", "password": "p"}, &h); c != 201 {
		t.Fatalf("create ssh host: %d", c)
	}
	r := &renv{tenv: a, dir: filepath.Join(a.root, "users", adminName, "recordings"), hostID: h.ID}
	_ = r.dir
	id := r.session(t)
	key := "termiyou/users/" + adminName + "/recordings/" + id + ".cast"
	eventually(t, "recording upload", func() bool { return fake.has(key) })
	eventually(t, "recording on B", func() bool {
		code, body := func() (int, []byte) {
			res, err := b.c.Get(b.ts.URL + "/api/recordings/" + id)
			if err != nil {
				return 0, nil
			}
			defer res.Body.Close()
			data, _ := io.ReadAll(res.Body)
			return res.StatusCode, data
		}()
		return code == 200 && strings.Contains(string(body), "echo:abc")
	})

	// Deleting it on B removes the object from S3.
	if c := b.do("DELETE", "/api/recordings/"+id, nil, nil); c != 200 {
		t.Fatalf("delete recording on B: %d", c)
	}
	if fake.has(key) {
		t.Fatal("recording still in S3 after delete")
	}
}
