package app

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sync"
	"time"

	"termiyou/internal/store"
)

// AppSync turns on the /api/sync endpoints. It is meant for the built-in
// server of the desktop and mobile apps, which start on local files and can
// switch to an S3 bucket at run time. Config.Provider must be Switch.
type AppSync struct {
	// Switch is the provider the server uses; it is moved between Local and
	// the bucket.
	Switch *store.SwitchProvider
	// Local is the file provider that holds the local copy.
	Local store.Provider
	// File persists the bucket settings (including the keys) privately.
	File *store.SyncFile
	// Initial is set when the app starts with sync already on.
	Initial *store.S3Settings
	// StartupError is shown as the sync error when the app had to start on
	// the local copy although sync is on.
	StartupError string
	// Interval is how often changes from other devices are picked up. Zero
	// means 30 seconds.
	Interval time.Duration
}

// appSyncState is the run-time state of the app sync.
type appSyncState struct {
	op sync.Mutex // serialises enable, stop and join

	mu       sync.Mutex // guards the fields below
	settings *store.S3Settings
	lastSync time.Time
	lastErr  string
	syncing  bool
	cancel   chan struct{} // closes the running loop
}

func (s *Server) initAppSync() error {
	c := s.cfg.AppSync
	if c == nil {
		return nil
	}
	if c.Switch == nil || c.Local == nil || c.File == nil || store.Provider(c.Switch) != s.cfg.Provider {
		return errors.New("app sync needs a switchable provider")
	}
	s.sy.lastErr = c.StartupError
	if c.Initial != nil {
		cp := *c.Initial
		s.sy.settings = &cp
		s.sy.lastSync = time.Now()
		s.startAppSyncLoop()
	}
	return nil
}

// syncSettings returns a copy of the bucket settings in use, or nil.
func (s *Server) syncSettings() *store.S3Settings {
	s.sy.mu.Lock()
	defer s.sy.mu.Unlock()
	if s.sy.settings == nil {
		return nil
	}
	c := *s.sy.settings
	return &c
}

// remoteRec returns the recordings store of the provider in use, or nil when
// recordings stay on local disk.
func (s *Server) remoteRec() store.RemoteRecordings {
	p := s.cfg.Provider
	if sp, ok := p.(*store.SwitchProvider); ok {
		p = sp.Current()
	}
	r, _ := p.(store.RemoteRecordings)
	return r
}

func (s *Server) startAppSyncLoop() {
	interval := s.cfg.AppSync.Interval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	stop := make(chan struct{})
	s.sy.mu.Lock()
	old := s.sy.cancel
	s.sy.cancel = stop
	s.sy.mu.Unlock()
	if old != nil {
		close(old)
	}
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-s.stop:
				return
			case <-t.C:
				_ = s.appSyncOnce()
			}
		}
	}()
}

func (s *Server) stopAppSyncLoop() {
	s.sy.mu.Lock()
	old := s.sy.cancel
	s.sy.cancel = nil
	s.sy.mu.Unlock()
	if old != nil {
		close(old)
	}
}

// appSyncOnce picks up changes from other devices and records the outcome.
func (s *Server) appSyncOnce() error {
	s.sy.mu.Lock()
	s.sy.syncing = true
	s.sy.mu.Unlock()
	err := s.syncOnce()
	s.sy.mu.Lock()
	s.sy.syncing = false
	if err != nil {
		s.sy.lastErr = err.Error()
	} else {
		s.sy.lastErr = ""
		s.sy.lastSync = time.Now()
	}
	s.sy.mu.Unlock()
	return err
}

// dropAllUsers ends every session and closes every open account, so stores
// are opened again on the provider now in use.
func (s *Server) dropAllUsers() {
	ids := map[string]bool{}
	s.mu.Lock()
	for id := range s.running {
		ids[id] = true
	}
	for _, ss := range s.sessions {
		ids[ss.userID] = true
	}
	s.mu.Unlock()
	for id := range ids {
		s.dropUser(id)
	}
}

// activateSync saves the settings, moves the server to the bucket and signs
// everyone out.
func (s *Server) activateSync(st store.S3Settings) error {
	c := s.cfg.AppSync
	if err := c.File.Save(st); err != nil {
		return err
	}
	c.Switch.Set(st.Provider())
	cp := st
	s.sy.mu.Lock()
	s.sy.settings = &cp
	s.sy.lastSync = time.Now()
	s.sy.lastErr = ""
	s.sy.mu.Unlock()
	s.dropAllUsers()
	s.refreshIndex()
	s.startAppSyncLoop()
	return nil
}

// deactivateSync moves the server back to the local copy and signs everyone out.
func (s *Server) deactivateSync() error {
	c := s.cfg.AppSync
	if err := c.File.Clear(); err != nil {
		return err
	}
	c.Switch.Set(c.Local)
	s.stopAppSyncLoop()
	s.sy.mu.Lock()
	s.sy.settings = nil
	s.sy.lastErr = ""
	s.sy.syncing = false
	s.sy.mu.Unlock()
	s.dropAllUsers()
	s.refreshIndex()
	return nil
}

// syncAdmin checks that app sync exists and the caller is the administrator.
func (s *Server) syncAdmin(w http.ResponseWriter, r *http.Request) (*account, bool) {
	if s.live().AppSync == nil {
		writeErr(w, http.StatusNotFound, "sync is not available on this server")
		return nil, false
	}
	a := accountFrom(r)
	if a == nil || !a.isAdmin() {
		writeErr(w, http.StatusForbidden, "only the administrator can change sync")
		return nil, false
	}
	return a, true
}

// syncJoinActor decides who may use the join routes. They sit outside the
// session check so a fresh install can join, which is allowed only when the
// server has no account at all. Otherwise the caller must be the administrator.
// It returns the signed-in administrator, or nil with fresh true.
func (s *Server) syncJoinActor(w http.ResponseWriter, r *http.Request) (a *account, fresh bool, ok bool) {
	if s.live().AppSync == nil {
		writeErr(w, http.StatusNotFound, "sync is not available on this server")
		return nil, false, false
	}
	if a, _ := s.sessionFor(r); a != nil {
		if !a.isAdmin() {
			writeErr(w, http.StatusForbidden, "only the administrator can change sync")
			return nil, false, false
		}
		return a, false, true
	}
	if s.index.Count() == 0 {
		return nil, true, true
	}
	writeCode(w, http.StatusUnauthorized, "login", "login required")
	return nil, false, false
}

// syncView is the state shown to the user. It never holds a secret.
type syncView struct {
	Available bool   `json:"available"`
	Enabled   bool   `json:"enabled"`
	Provider  string `json:"provider,omitempty"` // "local" or "s3"
	Service   string `json:"service,omitempty"`
	Bucket    string `json:"bucket,omitempty"`
	Prefix    string `json:"prefix,omitempty"`
	Endpoint  string `json:"endpoint,omitempty"` // host only
	Region    string `json:"region,omitempty"`
	PathStyle bool   `json:"pathStyle,omitempty"`
	// Account is set when this device's key opens only that account's folder.
	Account  string     `json:"account,omitempty"`
	LastSync *time.Time `json:"lastSync,omitempty"`
	Error    string     `json:"error,omitempty"`
	Syncing  bool       `json:"syncing"`
}

func (s *Server) syncState() syncView {
	v := syncView{Available: true, Provider: "local"}
	s.sy.mu.Lock()
	defer s.sy.mu.Unlock()
	v.Error, v.Syncing = s.sy.lastErr, s.sy.syncing
	if st := s.sy.settings; st != nil {
		v.Enabled, v.Provider = true, "s3"
		v.Service, v.Bucket, v.Prefix, v.Region, v.PathStyle = st.Service(), st.Bucket, st.Prefix, st.Region, st.PathStyle
		v.Account = st.Account
		if u, err := url.Parse(st.Endpoint); err == nil {
			v.Endpoint = u.Host
		}
		if !s.sy.lastSync.IsZero() {
			t := s.sy.lastSync
			v.LastSync = &t
		}
	}
	return v
}

func (s *Server) handleSyncGet(w http.ResponseWriter, r *http.Request) {
	if s.live().AppSync == nil {
		writeJSON(w, 200, syncView{})
		return
	}
	if _, ok := s.syncAdmin(w, r); !ok {
		return
	}
	writeJSON(w, 200, s.syncState())
}

// readSettings reads and validates bucket settings from a request body.
func readSettings(r *http.Request) (store.S3Settings, error) {
	var st store.S3Settings
	if err := readJSON(r, &st); err != nil {
		return st, err
	}
	if err := st.Normalize(); err != nil {
		return st, badRequest(err.Error())
	}
	return st, nil
}

// handleSyncTest reads, writes (conditionally) and deletes a probe object. An
// empty body tests the settings in use.
func (s *Server) handleSyncTest(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.syncAdmin(w, r); !ok {
		return
	}
	var st store.S3Settings
	if saved := s.syncSettings(); saved != nil && r.ContentLength == 0 {
		st = *saved
	} else {
		var err error
		if st, err = readSettings(r); err != nil {
			writeError(w, err)
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := s.probeSettings(ctx, &st, accountFrom(r)); err != nil {
		writeCode(w, http.StatusBadGateway, "unreachable", err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "service": st.Service(), "bucket": st.Bucket, "folder": st.Prefix, "account": st.Account})
}

// handleSyncEnable copies this device's accounts to an empty bucket and moves
// the server onto it. A bucket that already holds data is joined instead.
func (s *Server) handleSyncEnable(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.syncAdmin(w, r); !ok {
		return
	}
	st, err := readSettings(r)
	if err != nil {
		writeError(w, err)
		return
	}
	s.sy.op.Lock()
	defer s.sy.op.Unlock()
	if s.syncSettings() != nil {
		writeCode(w, http.StatusConflict, "enabled", "sync is already on, turn it off first")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	if err := s.probeSettings(ctx, &st, accountFrom(r)); err != nil {
		writeCode(w, http.StatusBadGateway, "unreachable", err.Error())
		return
	}
	rp := st.Provider()
	has, err := store.HasData(ctx, rp)
	if err != nil {
		writeCode(w, http.StatusBadGateway, "unreachable", err.Error())
		return
	}
	if has {
		// The bucket already has accounts: this device joins it like another
		// server would, and its own accounts are added as new accounts there.
		// An email that already has an account in the bucket must be joined
		// with a code from a device that uses it (Connect a device, Merge).
		if st.Account != "" {
			writeCode(w, http.StatusConflict, "remote-has-data",
				"your account already has data in the bucket: use Connect a device with a code from your other device")
			return
		}
		if err := store.AddAccounts(ctx, s.live().AppSync.Local, rp); err != nil {
			if errors.Is(err, store.ErrAccountInBucket) || errors.Is(err, store.ErrConflict) {
				writeCode(w, http.StatusConflict, "remote-has-data",
					"your email already has an account in this bucket: use Connect a device with a code from a device that uses it, to merge both")
				return
			}
			writeCode(w, http.StatusBadGateway, "copy", "could not add this device's account to the bucket: "+err.Error())
			return
		}
		if err := s.activateSync(st); err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "relogin": true, "joined": true, "sync": s.syncState()})
		return
	}
	if err := store.CopyProviderNew(ctx, s.live().AppSync.Local, rp); err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeCode(w, http.StatusConflict, "remote-has-data",
				"another device just filled this bucket and folder: join it with a code from that device, or pick an empty folder")
			return
		}
		writeCode(w, http.StatusBadGateway, "copy", "could not upload this device's data: "+err.Error())
		return
	}
	if err := s.activateSync(st); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "relogin": true, "sync": s.syncState()})
}

// handleSyncNow checks the bucket for changes made by other devices.
func (s *Server) handleSyncNow(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.syncAdmin(w, r); !ok {
		return
	}
	if s.syncSettings() == nil {
		writeCode(w, http.StatusConflict, "disabled", "sync is not on")
		return
	}
	if err := s.appSyncOnce(); err != nil {
		writeCode(w, http.StatusBadGateway, "unreachable", err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "sync": s.syncState()})
}

// handleSyncStop turns sync off and keeps a local copy of the current data.
func (s *Server) handleSyncStop(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.syncAdmin(w, r); !ok {
		return
	}
	s.sy.op.Lock()
	defer s.sy.op.Unlock()
	if s.syncSettings() == nil {
		writeCode(w, http.StatusConflict, "disabled", "sync is not on")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	c := s.live().AppSync
	if err := store.CopyProviderKeep(ctx, c.Switch.Current(), c.Local); err != nil {
		writeCode(w, http.StatusBadGateway, "copy", "could not keep a local copy, sync stays on: "+err.Error())
		return
	}
	if err := s.deactivateSync(); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "relogin": true, "sync": s.syncState()})
}

// handleSyncJoinCode returns an encrypted code that lets another device join.
// The account key must be typed again (the apps fill it from the biometric
// store after a successful biometric check).
func (s *Server) handleSyncJoinCode(w http.ResponseWriter, r *http.Request) {
	a, ok := s.syncAdmin(w, r)
	if !ok {
		return
	}
	var req struct {
		Key string `json:"key"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	st := s.syncSettings()
	if st == nil {
		writeCode(w, http.StatusConflict, "disabled", "turn sync on first")
		return
	}
	name := "acct:" + a.email
	if wait := s.admit(name, clientIP(r), true); wait > 0 {
		writeThrottled(w, wait)
		return
	}
	keys, err := s.loadKeys(a.email)
	if err != nil {
		writeError(w, err)
		return
	}
	if _, err := keys.UnlockWithKey(req.Key); err != nil {
		if errors.Is(err, store.ErrBadKey) {
			time.Sleep(s.failDelay)
			writeCode(w, http.StatusUnauthorized, "badkey", "the key is wrong")
		} else {
			writeError(w, err)
		}
		return
	}
	s.forgive(name, clientIP(r), true)
	code, err := store.EncryptJoin(store.JoinPayload{Email: a.email, S3: *st}, req.Key)
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]string{"code": code})
}

// openJoinCode decrypts a join code, counting wrong keys against a limiter.
func (s *Server) openJoinCode(w http.ResponseWriter, r *http.Request, code, key string) (store.JoinPayload, bool) {
	if wait := s.admit("join", clientIP(r), true); wait > 0 {
		writeThrottled(w, wait)
		return store.JoinPayload{}, false
	}
	p, err := store.DecryptJoin(code, key)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrBadJoinKey):
			time.Sleep(s.failDelay)
			writeCode(w, http.StatusUnauthorized, "badkey", err.Error())
		case errors.Is(err, store.ErrBadJoinCode):
			writeCode(w, http.StatusBadRequest, "badcode", err.Error())
		default:
			writeError(w, err)
		}
		return store.JoinPayload{}, false
	}
	s.forgive("join", clientIP(r), true)
	return p, true
}

// handleSyncJoinPreview shows what a join code points to, without applying it.
func (s *Server) handleSyncJoinPreview(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.syncJoinActor(w, r); !ok {
		return
	}
	var req struct {
		Code string `json:"code"`
		Key  string `json:"key"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	p, ok := s.openJoinCode(w, r, req.Code, req.Key)
	if !ok {
		return
	}
	res := map[string]any{"bucket": p.S3.Bucket, "service": p.S3.Service(), "folder": p.S3.Prefix}
	if p.Invite {
		res["invite"], res["email"] = true, p.Email
	}
	writeJSON(w, 200, res)
}

// handleSyncJoin applies a join code. Mode "merge" adds this device's data to
// the account in the bucket, "remote" uses the bucket's data as it is. Either
// way nothing is deleted from the bucket, and an encrypted backup of this
// device's vault is returned (and no change is made if it cannot be made).
func (s *Server) handleSyncJoin(w http.ResponseWriter, r *http.Request) {
	a, fresh, ok := s.syncJoinActor(w, r)
	if !ok {
		return
	}
	var req struct {
		Code string `json:"code"`
		Key  string `json:"key"`
		Mode string `json:"mode"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	if fresh {
		// Nothing local to merge or back up.
		req.Mode = "remote"
	}
	if req.Mode != "merge" && req.Mode != "remote" {
		writeErr(w, http.StatusBadRequest, "mode must be merge or remote")
		return
	}
	s.sy.op.Lock()
	defer s.sy.op.Unlock()
	if s.syncSettings() != nil {
		writeCode(w, http.StatusConflict, "enabled", "sync is already on, turn it off first")
		return
	}
	if fresh && s.index.Count() != 0 {
		writeCode(w, http.StatusUnauthorized, "login", "login required")
		return
	}
	p, ok := s.openJoinCode(w, r, req.Code, req.Key)
	if !ok {
		return
	}
	if p.Invite {
		s.joinInvite(w, r, fresh, p)
		return
	}
	if !fresh && store.NormalizeEmail(p.Email) != store.NormalizeEmail(a.email) {
		writeCode(w, http.StatusConflict, "otheraccount",
			"this code is for another account than the one you are signed in to; sign in to that account (or use a new install) to join")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	rp := p.S3.Provider()
	ix, err := store.OpenIndex(ctx, rp.Index())
	if err != nil {
		writeCode(w, http.StatusBadGateway, "unreachable", err.Error())
		return
	}
	u, found := ix.ByEmail(p.Email)
	if !found || u.Disabled {
		writeCode(w, http.StatusNotFound, "noaccount", "the account of this code was not found in the bucket")
		return
	}
	keys, err := store.LoadKeys(ctx, rp.Keys(u.Email))
	if err != nil {
		writeCode(w, http.StatusBadGateway, "unreachable", err.Error())
		return
	}
	master, err := keys.UnlockWithKey(req.Key)
	if err != nil {
		if errors.Is(err, store.ErrBadKey) {
			time.Sleep(s.failDelay)
			writeCode(w, http.StatusUnauthorized, "badkey", "this key does not open the account in the bucket")
		} else {
			writeError(w, err)
		}
		return
	}
	var backup []byte
	if !fresh {
		var err error
		backup, err = a.store.Export()
		if err != nil {
			writeError(w, err)
			return
		}
	}
	if req.Mode == "merge" {
		var local *store.Vault
		a.store.Read(func(v *store.Vault) { local = store.CloneVault(v) })
		remote, err := store.Open(ctx, rp.Vault(u.Email), master)
		if err != nil {
			writeError(w, err)
			return
		}
		err = remote.Update(func(v *store.Vault) error {
			*v = *store.Merge(local, v)
			return nil
		})
		if err != nil {
			writeError(w, err)
			return
		}
	}
	if err := s.activateSync(p.S3); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok": true, "relogin": true, "email": u.Email, "backup": string(backup), "fresh": fresh, "sync": s.syncState(),
	})
}

// probeSettings checks that st reaches the bucket. A key that only opens the
// caller's own folder (users/<email>/, as a friend of the bucket owner gets)
// is detected by trying that folder, and st.Account is then set to the
// caller's email so the app uses that folder as its account, like a server.
func (s *Server) probeSettings(ctx context.Context, st *store.S3Settings, a *account) error {
	err := st.Provider().Probe(ctx)
	if err == nil || st.Account != "" || a == nil {
		return err
	}
	scoped := *st
	scoped.Account = a.email
	if scoped.Provider().Probe(ctx) != nil {
		return err
	}
	*st = scoped
	return nil
}
