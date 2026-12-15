package app

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"termiyou/internal/recording"
	"termiyou/internal/store"
)

// History ids are 32 hex characters; anything else is never mapped to a path.
var recordingIDRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

const recordingExt = ".cast"

// recordingPath maps a history id to its file in the account's own recordings
// directory. The account master secret encrypts every file.
func (a *account) recordingPath(id string) (string, bool) {
	if a.recDir == "" || a.master == "" || !recordingIDRe.MatchString(id) {
		return "", false
	}
	return filepath.Join(a.recDir, id+recordingExt), true
}

// startRecording opens a recorder for a session, or returns nil when recording
// is disabled or cannot be started.
func (a *account) startRecording(histID, title string, cols, rows int) *recording.Recorder {
	return a.startRecordingOpt(histID, title, cols, rows, false)
}

// startRecordingOpt is startRecording; force records even when the owner has
// turned session recording off (used for guest sessions).
func (a *account) startRecordingOpt(histID, title string, cols, rows int, force bool) *recording.Recorder {
	on := force
	if !on {
		a.store.Read(func(v *store.Vault) { on = v.Settings.RecordSessions })
	}
	if !on {
		return nil
	}
	path, ok := a.recordingPath(histID)
	if !ok {
		return nil
	}
	rec, err := recording.Open(path, a.master, cols, rows, title, recording.MaxBytes)
	if err != nil {
		log.Printf("recording %s: %v", histID, err)
		return nil
	}
	return rec
}

// setRecording marks a history entry as having a recording file.
func (a *account) setRecording(id string, size int64) {
	_ = a.store.Update(func(v *store.Vault) error {
		for i := range v.History {
			if v.History[i].ID == id {
				v.History[i].Recorded = true
				v.History[i].RecordingBytes = size
			}
		}
		return nil
	})
}

func (a *account) knownHistory(id string) (found bool) {
	a.store.Read(func(v *store.Vault) {
		for _, h := range v.History {
			if h.ID == id {
				found = true
			}
		}
	})
	return
}

// uploadRecording copies a finished recording to the shared storage. The file
// is already encrypted with the account master, so it is uploaded as it is.
// It retries with backoff and blocks until done, so callers run it before the
// history entry is flagged as recorded and other instances never see the flag
// without the object (unless every attempt failed, which is logged; the local
// copy stays playable).
func (a *account) uploadRecording(id string) {
	remote := a.s.remoteRec()
	if remote == nil {
		return
	}
	path, ok := a.recordingPath(id)
	if !ok {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		log.Printf("upload recording %s: %v", id, err)
		return
	}
	obj := remote.RecordingObject(a.email, id)
	delay := time.Second
	for try := 1; try <= 4; try++ {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		err = obj.Save(ctx, data)
		cancel()
		if err == nil {
			return
		}
		log.Printf("upload recording %s (attempt %d of 4): %v", id, try, err)
		if try < 4 {
			time.Sleep(delay)
			delay *= 3
		}
	}
}

// fetchRecording downloads a recording that is not in the local cache and
// stores it there (temp file, then rename). It returns os.ErrNotExist when the
// shared storage does not have it either.
func (a *account) fetchRecording(id, path string) error {
	remote := a.s.remoteRec()
	if remote == nil {
		return os.ErrNotExist
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	data, err := remote.RecordingObject(a.email, id).Load(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return os.ErrNotExist
	}
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// deleteRemoteRecording removes the shared copy of a recording. A missing
// object is not an error.
func (a *account) deleteRemoteRecording(id string) error {
	remote := a.s.remoteRec()
	if remote == nil || !recordingIDRe.MatchString(id) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	return remote.RecordingObject(a.email, id).Delete(ctx)
}

func (s *Server) handleRecordingGet(w http.ResponseWriter, r *http.Request) {
	a := accountFrom(r)
	id := r.PathValue("id")
	path, ok := a.recordingPath(id)
	if !ok || !a.knownHistory(id) {
		writeErr(w, http.StatusNotFound, "recording not found")
		return
	}
	data, err := recording.ReadFile(path, a.master)
	if errors.Is(err, os.ErrNotExist) {
		// Not in the local cache: another instance may have recorded it.
		if err = a.fetchRecording(id, path); err == nil {
			data, err = recording.ReadFile(path, a.master)
		}
	}
	if errors.Is(err, os.ErrNotExist) {
		writeErr(w, http.StatusNotFound, "recording not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

func (s *Server) handleRecordingDelete(w http.ResponseWriter, r *http.Request) {
	a := accountFrom(r)
	id := r.PathValue("id")
	path, ok := a.recordingPath(id)
	if !ok || !a.knownHistory(id) {
		writeErr(w, http.StatusNotFound, "recording not found")
		return
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := a.deleteRemoteRecording(id); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	err := a.store.Update(func(v *store.Vault) error {
		for i := range v.History {
			if v.History[i].ID == id {
				v.History[i].Recorded = false
				v.History[i].RecordingBytes = 0
			}
		}
		return nil
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// migrateRecordings encrypts any plaintext recordings left by older versions.
func (a *account) migrateRecordings() {
	if a.recDir == "" || a.master == "" {
		return
	}
	n, err := recording.MigrateDir(a.recDir, a.master)
	if err != nil {
		log.Printf("recordings migration: %v", err)
	}
	if n > 0 {
		log.Printf("encrypted %d existing plaintext recording(s)", n)
	}
}

// pruneRecordings removes orphaned recording files and applies the retention
// setting, in the local cache and in the shared storage.
func (a *account) pruneRecordings() {
	dir := a.recDir
	if dir == "" {
		return
	}
	var expired []string
	known := map[string]bool{}
	a.store.Read(func(v *store.Vault) {
		days := v.Settings.RecordingRetentionDays
		cutoff := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
		for _, h := range v.History {
			known[h.ID] = true
			if days > 0 && h.Recorded && h.EndedAt != nil && h.StartedAt.Before(cutoff) {
				expired = append(expired, h.ID)
			}
		}
	})
	entries, err := os.ReadDir(dir)
	if err == nil {
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, recordingExt) {
				continue
			}
			if id := strings.TrimSuffix(name, recordingExt); !recordingIDRe.MatchString(id) || !known[id] {
				_ = os.Remove(filepath.Join(dir, name))
			}
		}
	}
	a.pruneRemote(known, expired)
	if len(expired) == 0 {
		return
	}
	for _, id := range expired {
		if path, ok := a.recordingPath(id); ok {
			_ = os.Remove(path)
		}
	}
	_ = a.store.Update(func(v *store.Vault) error {
		for i := range v.History {
			for _, id := range expired {
				if v.History[i].ID == id {
					v.History[i].Recorded = false
					v.History[i].RecordingBytes = 0
				}
			}
		}
		return nil
	})
}

// pruneRemote deletes the shared copies of expired recordings and of
// recordings whose history entry no longer exists. The vault is refreshed
// first so an entry written by another instance is not mistaken for an orphan;
// if that fails, only expired recordings are removed.
func (a *account) pruneRemote(known map[string]bool, expired []string) {
	remote := a.s.remoteRec()
	if remote == nil {
		return
	}
	for _, id := range expired {
		if err := a.deleteRemoteRecording(id); err != nil {
			log.Printf("delete remote recording %s: %v", id, err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if changed, err := a.store.Refresh(ctx); err != nil {
		return
	} else if changed {
		known = map[string]bool{}
		a.store.Read(func(v *store.Vault) {
			for _, h := range v.History {
				known[h.ID] = true
			}
		})
	}
	ids, err := remote.ListRecordings(ctx, a.email)
	if err != nil {
		log.Printf("list remote recordings: %v", err)
		return
	}
	for _, id := range ids {
		if !known[id] {
			if err := a.deleteRemoteRecording(id); err != nil {
				log.Printf("delete remote recording %s: %v", id, err)
			}
		}
	}
}
