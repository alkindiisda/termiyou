package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"termiyou/internal/store"
)

const (
	bcovRecA = "0123456789abcdef0123456789abcdef"
	bcovRecB = "fedcba9876543210fedcba9876543210"
	bcovRecC = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

// bcovS3Instance starts a server on the shared S3 provider without a
// background sync loop, so tests decide when a vault is refreshed.
func bcovS3Instance(t *testing.T, prov store.Provider) *tenv {
	t.Helper()
	e := newTestServerAt(t, t.TempDir(), func(c *Config) { c.Provider = prov })
	t.Cleanup(e.srv.Close)
	return e
}

func bcovAddHistory(t *testing.T, a *account, entries ...store.HistoryEntry) {
	t.Helper()
	err := a.store.Update(func(v *store.Vault) error {
		v.History = append(v.History, entries...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func bcovHistory(a *account, id string) (h store.HistoryEntry, ok bool) {
	a.store.Read(func(v *store.Vault) {
		for _, x := range v.History {
			if x.ID == id {
				h, ok = x, true
			}
		}
	})
	return
}

func TestBCovRemoteRecordingFlow(t *testing.T) {
	fake, fault, prov := bcovFaultProvider(t)
	e := bcovS3Instance(t, prov)
	e.c = e.signup(adminName, unlockKey)
	a := e.account(adminName)
	remote := e.srv.remoteRec()
	if remote == nil {
		t.Fatal("expected remote recordings")
	}
	path, ok := a.recordingPath(bcovRecA)
	if !ok {
		t.Fatal("recordingPath")
	}
	if _, ok := a.recordingPath("../x"); ok {
		t.Fatal("invalid id must be refused")
	}

	// uploadRecording: missing local file, invalid id, then success after a retry.
	a.uploadRecording(bcovRecA)
	a.uploadRecording("bad id")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("not a real recording"), 0o600); err != nil {
		t.Fatal(err)
	}
	fault.fail("PUT", "recordings", 500)
	go func() {
		time.Sleep(300 * time.Millisecond)
		fault.clear()
	}()
	a.uploadRecording(bcovRecA)
	keys := 0
	for k := range fake.objs {
		if strings.Contains(k, bcovRecA) {
			keys++
		}
	}
	if keys != 1 {
		t.Fatalf("recording not uploaded after the retry: %d objects", keys)
	}

	// fetchRecording: unknown remote object, remote error, and success.
	other := filepath.Join(filepath.Dir(path), bcovRecB+recordingExt)
	if err := a.fetchRecording(bcovRecB, other); !os.IsNotExist(err) {
		t.Fatalf("missing remote: %v", err)
	}
	fault.fail("GET", "recordings", 500)
	if err := a.fetchRecording(bcovRecA, other); err == nil || os.IsNotExist(err) {
		t.Fatalf("remote failure: %v", err)
	}
	fault.clear()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := a.fetchRecording(bcovRecA, path); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != "not a real recording" {
		t.Fatalf("fetched data: %q", b)
	}
	// Local write failures: parent is a file; temp path is a directory; target is a directory.
	blocker := filepath.Join(e.root, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.fetchRecording(bcovRecA, filepath.Join(blocker, "sub", "x.rec")); err == nil {
		t.Fatal("mkdir under a file must fail")
	}
	tmpDir := filepath.Join(e.root, "t1.rec")
	if err := os.MkdirAll(tmpDir+".tmp", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := a.fetchRecording(bcovRecA, tmpDir); err == nil {
		t.Fatal("unwritable temp file must fail")
	}
	dst := filepath.Join(e.root, "t2.rec")
	if err := os.MkdirAll(filepath.Join(dst, "child"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := a.fetchRecording(bcovRecA, dst); err == nil {
		t.Fatal("rename onto a directory must fail")
	}
	if _, err := os.Stat(dst + ".tmp"); err == nil {
		t.Fatal("temp file must be cleaned up")
	}

	// Deleting remote copies: invalid ids are ignored, errors are returned.
	if err := a.deleteRemoteRecording("bad id"); err != nil {
		t.Fatal(err)
	}
	fault.fail("DELETE", "recordings", 500)
	if err := a.deleteRemoteRecording(bcovRecA); err == nil {
		t.Fatal("delete error must be returned")
	}
	fault.clear()

	// Handlers: a history entry whose file is garbage, then delete failures.
	now := time.Now()
	bcovAddHistory(t, a, store.HistoryEntry{Meta: store.Meta{ID: bcovRecA}, Recorded: true, StartedAt: now})
	var out map[string]any
	if c := e.do("GET", "/api/recordings/"+bcovRecA, nil, &out); c != 500 {
		t.Fatalf("garbage recording: %d %v", c, out)
	}
	fault.fail("DELETE", "recordings", 500)
	if c := e.do("DELETE", "/api/recordings/"+bcovRecA, nil, &out); c != 500 {
		t.Fatalf("remote delete failure: %d %v", c, out)
	}
	fault.clear()
	// A local file that cannot be removed.
	_ = os.Remove(path) // the failed delete already removed the local file
	if err := os.MkdirAll(filepath.Join(path, "child"), 0o700); err != nil {
		t.Fatal(err)
	}
	if c := e.do("DELETE", "/api/recordings/"+bcovRecA, nil, &out); c != 500 {
		t.Fatalf("local remove failure: %d %v", c, out)
	}
	_ = os.RemoveAll(path)
	if c := e.do("DELETE", "/api/recordings/"+bcovRecA, nil, &out); c != 200 {
		t.Fatalf("delete: %d %v", c, out)
	}
	if c := e.do("DELETE", "/api/recordings/"+bcovRecC, nil, &out); c != 404 {
		t.Fatalf("delete unknown: %d", c)
	}
}

func TestBCovRecordingDeleteStoreFailure(t *testing.T) {
	e, fp := bcovServer(t, nil)
	e.c = e.signup(adminName, unlockKey)
	a := e.account(adminName)
	bcovAddHistory(t, a, store.HistoryEntry{Meta: store.Meta{ID: bcovRecA}, Recorded: true, StartedAt: time.Now()})
	fp.vaultSave.Store(true)
	if c := e.do("DELETE", "/api/recordings/"+bcovRecA, nil, nil); c != 500 {
		t.Fatalf("delete with failing vault write: %d", c)
	}
	fp.vaultSave.Store(false)
	// With local storage only there is no remote copy to fetch.
	path, _ := a.recordingPath(bcovRecA)
	if err := a.fetchRecording(bcovRecA, path); !os.IsNotExist(err) {
		t.Fatalf("fetch without remote: %v", err)
	}
	a.uploadRecording(bcovRecA) // no remote: no-op
	if err := a.deleteRemoteRecording(bcovRecA); err != nil {
		t.Fatal(err)
	}
	a.pruneRemote(map[string]bool{}, nil)
	if c := e.do("GET", "/api/recordings/"+bcovRecA, nil, nil); c != 404 {
		t.Fatalf("recording without a file: %d", c)
	}
}

func TestBCovStartRecordingFailures(t *testing.T) {
	e := newEnv(t)
	a := e.account(adminName)
	if err := a.store.Update(func(v *store.Vault) error { v.Settings.RecordSessions = false; return nil }); err != nil {
		t.Fatal(err)
	}
	if rec := a.startRecordingOpt(bcovRecA, "t", 80, 24, false); rec != nil {
		t.Fatal("recording is off in the settings")
	}
	// A guest session records regardless of the setting.
	if rec := a.startRecordingOpt(bcovRecB, "t", 80, 24, true); rec == nil {
		t.Fatal("forced recording must open")
	} else if _, err := rec.Close(); err != nil {
		t.Fatal(err)
	}
	if rec := a.startRecordingOpt("bad id", "t", 80, 24, true); rec != nil {
		t.Fatal("invalid id must not record")
	}
	// The recordings directory is a file: the recorder cannot be opened.
	if err := os.RemoveAll(a.recDir); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(a.recDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a.recDir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if rec := a.startRecordingOpt(bcovRecA, "t", 80, 24, true); rec != nil {
		t.Fatal("unopenable recorder must yield nil")
	}
	a.migrateRecordings() // reading a file as a directory only logs
	a.pruneRecordings()
}

func TestBCovPruneRecordingsRetention(t *testing.T) {
	e := newEnv(t)
	a := e.account(adminName)
	if err := os.MkdirAll(a.recDir, 0o700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-72 * time.Hour)
	ended := old.Add(time.Minute)
	bcovAddHistory(t, a,
		store.HistoryEntry{Meta: store.Meta{ID: bcovRecA}, Recorded: true, RecordingBytes: 5, StartedAt: old, EndedAt: &ended},
		store.HistoryEntry{Meta: store.Meta{ID: bcovRecB}, Recorded: true, RecordingBytes: 5, StartedAt: time.Now()},
	)
	if err := a.store.Update(func(v *store.Vault) error { v.Settings.RecordingRetentionDays = 1; return nil }); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{bcovRecA, bcovRecB, bcovRecC} {
		if err := os.WriteFile(filepath.Join(a.recDir, id+recordingExt), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(a.recDir, "dir"+recordingExt), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a.recDir, "note.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.pruneRecordings()
	exists := func(name string) bool { _, err := os.Stat(filepath.Join(a.recDir, name)); return err == nil }
	if exists(bcovRecA+recordingExt) || exists(bcovRecC+recordingExt) {
		t.Fatal("expired and orphaned recordings must go")
	}
	if !exists(bcovRecB+recordingExt) || !exists("note.txt") || !exists("dir"+recordingExt) {
		t.Fatal("current recording and foreign files must stay")
	}
	h, _ := bcovHistory(a, bcovRecA)
	if h.Recorded || h.RecordingBytes != 0 {
		t.Fatalf("expired entry must be unflagged: %+v", h)
	}
	if h, _ := bcovHistory(a, bcovRecB); !h.Recorded {
		t.Fatal("current entry must stay flagged")
	}
}

func TestBCovPruneRemote(t *testing.T) {
	fake, fault, prov := bcovFaultProvider(t)
	x := bcovS3Instance(t, prov)
	x.c = x.signup(adminName, unlockKey)
	ax := x.account(adminName)
	remote := x.srv.remoteRec()
	save := func(id string) {
		t.Helper()
		if err := remote.RecordingObject(ax.email, id).Save(t.Context(), []byte("data")); err != nil {
			t.Fatal(err)
		}
	}
	has := func(id string) bool {
		for k := range fake.objs {
			if strings.Contains(k, id) {
				return true
			}
		}
		return false
	}
	// A second instance records something X does not know yet.
	y := bcovS3Instance(t, prov)
	var code int
	y.c, code, _ = y.login(adminName, unlockKey)
	if code != 200 {
		t.Fatalf("login on Y: %d", code)
	}
	ay := y.account(adminName)
	bcovAddHistory(t, ay, store.HistoryEntry{Meta: store.Meta{ID: bcovRecB}, Recorded: true, StartedAt: time.Now()})
	save(bcovRecA) // orphan: no history anywhere
	save(bcovRecB) // belongs to Y's new entry
	save(bcovRecC) // expired entry of X
	known := func() map[string]bool {
		m := map[string]bool{}
		ax.store.Read(func(v *store.Vault) {
			for _, h := range v.History {
				m[h.ID] = true
			}
		})
		return m
	}
	fault.fail("GET", "prefix=", 500)
	ax.pruneRemote(known(), nil) // the listing fails: only logged
	fault.clear()
	ax.pruneRemote(known(), []string{bcovRecC})
	if has(bcovRecA) || has(bcovRecC) {
		t.Fatal("orphan and expired remote recordings must be deleted")
	}
	if !has(bcovRecB) {
		t.Fatal("a recording of another instance's entry must stay")
	}
	// A failing refresh leaves orphans alone.
	save(bcovRecA)
	fault.fail("GET", "vault.json", 500)
	ax.pruneRemote(known(), nil)
	fault.clear()
	if !has(bcovRecA) {
		t.Fatal("without a refreshed vault nothing but expired recordings may go")
	}
	// Failing deletes are logged and do not stop the run.
	fault.fail("DELETE", "recordings", 500)
	ax.pruneRemote(known(), []string{bcovRecA})
	fault.clear()
}

func TestBCovSyncOnceFailures(t *testing.T) {
	e, fp := bcovServer(t, nil)
	e.c = e.signup(adminName, unlockKey)
	fp.vaultLoad.Store(true)
	if err := e.srv.syncOnce(); err == nil {
		t.Fatal("a failing vault refresh must be reported")
	}
	fp.vaultLoad.Store(false)
	fp.indexLoad.Store(true)
	if err := e.srv.syncOnce(); err == nil {
		t.Fatal("a failing index refresh must be reported")
	}
	e.srv.refreshIndex() // only logs
	fp.indexLoad.Store(false)
	if err := e.srv.syncOnce(); err != nil {
		t.Fatal(err)
	}
}

func TestBCovSyncOnceDeletedElsewhere(t *testing.T) {
	_, _, prov := bcovFaultProvider(t)
	x := bcovS3Instance(t, prov)
	x.c = x.signup(adminName, unlockKey)
	x.signup("bob@example.com", bobKey)
	y := bcovS3Instance(t, prov)
	bc, code, _ := y.login("bob@example.com", bobKey)
	if code != 200 {
		t.Fatalf("login on Y: %d", code)
	}
	ab := y.account("bob@example.com")
	if err := os.MkdirAll(ab.recDir, 0o700); err != nil {
		t.Fatal(err)
	}
	bob, _ := x.srv.index.ByEmail("bob@example.com")
	if c := x.do("DELETE", "/api/admin/users/"+bob.ID, nil, nil); c != 200 {
		t.Fatalf("delete on X: %d", c)
	}
	_ = y.srv.syncOnce()
	if y.srv.runningAccount(bob.ID) != nil {
		t.Fatal("the deleted account must be closed on Y")
	}
	if _, err := os.Stat(ab.recDir); !os.IsNotExist(err) {
		t.Fatalf("recordings cache must be removed: %v", err)
	}
	if c := y.doAs(bc, "GET", "/api/hosts", nil, nil); c != 401 {
		t.Fatalf("session of the deleted account: %d", c)
	}
}
