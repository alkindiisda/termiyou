package app

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"termiyou/internal/store"
)

// Config controls web access.
type Config struct {
	// Password, when set, requires a site login before anything else
	// (sign-up, login and the API), see POST /api/auth/site.
	Password string
	// Provider stores the account index and every user's vault and keys.
	Provider store.Provider
	// RecordingsDir returns the directory for an account's session recordings,
	// given the account's email (its folder name). Nil, or an empty result,
	// disables recording for that account.
	RecordingsDir func(email string) string
	// LegacyRecordingsDir holds the recordings of the single-user version. Its
	// files move into the first account's recordings directory on migration.
	LegacyRecordingsDir string
	// SignupClosed disables sign-up. The very first account (created from the
	// computer running Termiyou) is always allowed.
	SignupClosed bool
	// MaxUsers caps the number of accounts. Zero or less means no cap.
	MaxUsers int
	// UserServerAccess lets non-admin accounts use the server's local files
	// (SFTP "local") and port forwarding. Admins always can.
	UserServerAccess bool
	// LocalSFTP enables the "Local" SFTP pane, which
	// browses the server's own file system. Off by default; when on it still
	// needs server access (admins, or users with UserServerAccess).
	LocalSFTP bool
	// Mailer sends guest invitations and codes. Nil disables guest sharing.
	Mailer Mailer
	// PublicURL is the https base URL used in guest invitation links.
	PublicURL string
	// AllowedHosts turns on the Host header check when
	// no Password is set: only these names, loopback names, IP addresses and the
	// PublicURL host are accepted. Empty means any Host is accepted.
	AllowedHosts []string
	// SyncInterval is how often the account list and every open vault are
	// checked for changes made by other instances sharing the same S3 bucket.
	// Zero disables the background sync.
	SyncInterval time.Duration
	// AppSync enables the /api/sync endpoints, which let the app's
	// administrator move the server onto an S3 bucket at run time. Only the
	// apps' built-in server sets it. Provider must then be AppSync.Switch.
	AppSync *AppSync
	// Version is the build version shown in Settings ("dev" when unset).
	Version string
	// IAMEndpoint overrides the AWS IAM endpoint used to manage friends (tests).
	IAMEndpoint string
}

const (
	sessionLifetime = 30 * 24 * time.Hour
	// sessionIdle ends a session that made no request for this long, so a
	// closed browser does not keep the account runtime and master open.
	sessionIdle = 12 * time.Hour
)

// session maps a browser cookie to an account. It lives in memory only.
type session struct {
	userID  string
	expires time.Time
	last    time.Time // last request, guarded by Server.mu
}

// failState counts consecutive wrong keys and the resulting lockout.
type failState struct {
	count int
	until time.Time
	last  time.Time
}

// hit counts an attempt. Once limit attempts are reached, further attempts are
// refused for base, doubling per additional attempt up to 15 minutes.
func (f *failState) hit(limit int, base time.Duration) {
	f.count++
	f.last = time.Now()
	if f.count < limit {
		return
	}
	d := base
	for i := limit; i < f.count && d < 15*time.Minute; i++ {
		d *= 2
	}
	if d > 15*time.Minute {
		d = 15 * time.Minute
	}
	f.until = time.Now().Add(d)
}

// guestLimits are the per-client-IP guest limiters. They are server wide
// because a guest request does not reveal which account owns the token.
type guestLimits struct {
	startIP   hitLimiter // /start requests per client IP
	verifyBad hitLimiter // failed verifications per client IP
}

type Server struct {
	cfg      Config
	index    *store.Index
	mux      *http.ServeMux
	static   fs.FS
	upgrader websocket.Upgrader
	hostSet  map[string]bool
	cfgMu    sync.RWMutex // guards cfg and hostSet reads via live and liveHosts

	authMu sync.Mutex
	tokens map[string]time.Time // site password tokens

	mu       sync.Mutex // guards sessions, running and account.sessions
	sessions map[string]*session
	running  map[string]*account

	userLocks sync.Map   // user id -> *sync.Mutex, serialises opening one runtime
	signupMu  sync.Mutex // serialises sign-ups
	keysMu    sync.Mutex // serialises keys.json rewrites
	pkOptions hitLimiter // passkey option lookups per client IP

	// Single-use WebAuthn challenges, per instance like sessions.
	pkChal pkChallenges

	// Key brute-force lockout, guarded by failMu: a counter per (name, client
	// IP) and a looser one per name, see admit.
	failMu    sync.Mutex
	fails     map[string]*failState
	failLimit int
	lockBase  time.Duration
	failDelay time.Duration // pause before answering a wrong key

	mailLim      hitLimiter // guest invitations per account and overall
	signupLim    hitLimiter // sign-ups per client IP and overall
	signupIPMax  int
	signupAllMax int
	glim         guestLimits
	signupVerify signupVerifier // sign-up email codes

	dummyOnce   sync.Once
	dummyKeys   *store.KeysFile
	janitorOnce sync.Once

	sy        appSyncState  // app sync, see syncconfig.go
	stop      chan struct{} // closed by Close
	closeOnce sync.Once
}

// New creates the server and loads the account index.
func New(cfg Config, static fs.FS) (*Server, error) {
	if cfg.Provider == nil {
		return nil, errors.New("no storage provider configured")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ix, err := store.OpenIndex(ctx, cfg.Provider.Index())
	if err != nil {
		return nil, err
	}
	s := &Server{
		cfg:          cfg,
		index:        ix,
		mux:          http.NewServeMux(),
		static:       static,
		tokens:       map[string]time.Time{},
		sessions:     map[string]*session{},
		running:      map[string]*account{},
		fails:        map[string]*failState{},
		signupVerify: signupVerifier{pending: map[string]*signupPending{}},
		hostSet:      buildHostSet(cfg),

		failLimit:    5,
		lockBase:     30 * time.Second,
		failDelay:    700 * time.Millisecond,
		signupIPMax:  10,
		signupAllMax: 100,
		stop:         make(chan struct{}),
	}
	s.upgrader = websocket.Upgrader{
		ReadBufferSize:  32 << 10,
		WriteBufferSize: 32 << 10,
		CheckOrigin:     sameOrigin,
	}
	if err := s.initAppSync(); err != nil {
		return nil, err
	}
	go s.initDummy()
	s.routes()
	if cfg.SyncInterval > 0 {
		go s.syncLoop(cfg.SyncInterval)
	}
	return s, nil
}

// live returns a copy of the configuration.
func (s *Server) live() Config {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg
}

func (s *Server) liveHosts() map[string]bool {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.hostSet
}

// Close stops the background sync. It does not close sessions.
func (s *Server) Close() { s.closeOnce.Do(func() { close(s.stop) }) }

// UserCount returns the number of accounts.
func (s *Server) UserCount() int { return s.index.Count() }

// recDir returns the recordings directory of an account (by email), or ""
// when disabled.
func (s *Server) recDir(email string) string {
	if s.cfg.RecordingsDir == nil {
		return ""
	}
	return s.cfg.RecordingsDir(email)
}

type httpError struct {
	code int
	msg  string
}

func (e *httpError) Error() string { return e.msg }

func badRequest(msg string) error { return &httpError{http.StatusBadRequest, msg} }

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func writeCode(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]string{"error": msg, "code": code})
}

func writeError(w http.ResponseWriter, err error) {
	var he *httpError
	if errors.As(err, &he) {
		writeErr(w, he.code, he.msg)
		return
	}
	writeErr(w, http.StatusInternalServerError, err.Error())
}

func readJSON(r *http.Request, v any) error {
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<20)).Decode(v); err != nil {
		return badRequest("invalid JSON: " + err.Error())
	}
	return nil
}

func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	return err == nil && strings.EqualFold(u.Host, r.Host)
}

// hostName returns the lower-case host part of a Host header or URL host.
func hostName(hostport string) string {
	h, _, err := net.SplitHostPort(hostport)
	if err != nil {
		h = hostport
	}
	return strings.ToLower(strings.Trim(h, "[]"))
}

func buildHostSet(cfg Config) map[string]bool {
	set := map[string]bool{}
	for _, h := range cfg.AllowedHosts {
		if h = hostName(strings.TrimSpace(h)); h != "" {
			set[h] = true
		}
	}
	if u, err := url.Parse(cfg.PublicURL); err == nil && u.Host != "" {
		set[hostName(u.Host)] = true
	}
	return set
}

// hostAllowed accepts loopback names, IP literals (DNS rebinding needs a
// domain name) and the configured public or allowed host names.
func (s *Server) hostAllowed(hostport string) bool {
	if loopbackHost(hostport) {
		return true
	}
	h := hostName(hostport)
	return net.ParseIP(h) != nil || s.liveHosts()[h]
}

func loopbackHost(hostport string) bool {
	h, _, err := net.SplitHostPort(hostport)
	if err != nil {
		h = hostport
	}
	h = strings.Trim(h, "[]")
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// publicAuthPath lists the routes that work without a user session.
func publicAuthPath(p string) bool {
	switch p {
	case "/api/sync/join-preview", "/api/sync/join":
		// The handlers allow a fresh install (no account) or the administrator.
		return true
	case "/api/auth", "/api/auth/site", "/api/auth/signup", "/api/auth/signup/code", "/api/auth/signup/verify", "/api/auth/login", "/api/auth/passkey/options", "/api/auth/passkey/login", "/api/auth/recover", "/api/auth/logout":
		return true
	}
	return false
}

type accountKey struct{}

// accountFrom returns the account a request runs as. The middleware sets it
// for every route that needs a session, and the guest wrappers set it to the
// share owner.
func accountFrom(r *http.Request) *account {
	a, _ := r.Context().Value(accountKey{}).(*account)
	return a
}

// Handler wraps the mux with host, site password, CSRF and session checks.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// With allowed hosts and no password, reject Host headers that
		// are not loopback, an IP address or a configured name (DNS rebinding).
		if s.live().Password == "" && len(s.live().AllowedHosts) > 0 && !s.hostAllowed(r.Host) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		p := r.URL.Path
		switch p {
		case "/sw.js":
			// Browsers must always revalidate the service worker script.
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
		case "/manifest.webmanifest":
			w.Header().Set("Content-Type", "application/manifest+json")
			w.Header().Set("Cache-Control", "no-cache")
		}
		if strings.HasPrefix(p, "/api/guest/") || strings.HasPrefix(p, "/ws/guest/") || strings.HasPrefix(p, "/g/") {
			// Guest routes use their own cookie, checked on every request by
			// the handlers. The owner session grants nothing here and the
			// guest cookie is not accepted anywhere else.
			if strings.HasPrefix(p, "/api/") {
				w.Header().Set("Cache-Control", "no-store")
				if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get("X-Termiyou") == "" {
					writeErr(w, http.StatusForbidden, "missing X-Termiyou header")
					return
				}
			}
			if strings.HasPrefix(p, "/ws/") && !sameOrigin(r) {
				writeErr(w, http.StatusForbidden, "cross-origin websocket rejected")
				return
			}
			s.mux.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/ws/") {
			if s.live().Password != "" && p != "/api/auth" && p != "/api/auth/site" && !s.authed(r) {
				writeCode(w, http.StatusUnauthorized, "auth", "login required")
				return
			}
			if strings.HasPrefix(p, "/api/") && r.Method != http.MethodGet && r.Method != http.MethodHead &&
				r.Header.Get("X-Termiyou") == "" {
				writeErr(w, http.StatusForbidden, "missing X-Termiyou header")
				return
			}
			if strings.HasPrefix(p, "/ws/") && !sameOrigin(r) {
				writeErr(w, http.StatusForbidden, "cross-origin websocket rejected")
				return
			}
			if !publicAuthPath(p) {
				a, _ := s.sessionFor(r)
				if a == nil {
					writeCode(w, http.StatusUnauthorized, "login", "login required")
					return
				}
				r = r.WithContext(context.WithValue(r.Context(), accountKey{}, a))
			}
		}
		s.mux.ServeHTTP(w, r)
	})
}

// ---- site password ----

const siteCookie = "termiyou_site"

func (s *Server) authed(r *http.Request) bool {
	if s.live().Password == "" {
		return true
	}
	c, err := r.Cookie(siteCookie)
	if err != nil {
		return false
	}
	s.authMu.Lock()
	defer s.authMu.Unlock()
	exp, ok := s.tokens[c.Value]
	if !ok || time.Now().After(exp) {
		delete(s.tokens, c.Value)
		return false
	}
	return true
}

// handleSite checks the optional site password.
func (s *Server) handleSite(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	a := sha256.Sum256([]byte(req.Password))
	b := sha256.Sum256([]byte(s.live().Password))
	if s.live().Password == "" || subtle.ConstantTimeCompare(a[:], b[:]) != 1 {
		time.Sleep(s.failDelay)
		writeErr(w, http.StatusUnauthorized, "invalid password")
		return
	}
	tok := randomToken(32)
	s.authMu.Lock()
	s.tokens[tok] = time.Now().Add(sessionLifetime)
	s.authMu.Unlock()
	http.SetCookie(w, &http.Cookie{
		Name: siteCookie, Value: tok, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, MaxAge: 30 * 24 * 3600, Secure: r.TLS != nil,
	})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// ---- routes ----

func (s *Server) routes() {
	m := s.mux
	m.HandleFunc("GET /api/auth", s.handleAuthStatus)
	m.HandleFunc("POST /api/auth/site", s.handleSite)
	m.HandleFunc("POST /api/auth/signup", s.handleSignup)
	m.HandleFunc("POST /api/auth/signup/code", s.handleSignupCode)
	m.HandleFunc("POST /api/auth/signup/verify", s.handleSignupVerify)
	m.HandleFunc("POST /api/auth/login", s.handleLogin)
	m.HandleFunc("POST /api/auth/recover", s.handleRecover)
	m.HandleFunc("POST /api/auth/logout", s.handleLogout)
	m.HandleFunc("POST /api/account/key", s.handleAccountKey)
	m.HandleFunc("POST /api/account/recovery", s.handleAccountRecovery)
	m.HandleFunc("GET /api/sync", s.handleSyncGet)
	m.HandleFunc("POST /api/sync/test", s.handleSyncTest)
	m.HandleFunc("POST /api/sync/enable", s.handleSyncEnable)
	m.HandleFunc("POST /api/sync/now", s.handleSyncNow)
	m.HandleFunc("POST /api/sync/stop", s.handleSyncStop)
	m.HandleFunc("POST /api/sync/join-code", s.handleSyncJoinCode)
	m.HandleFunc("POST /api/sync/join-preview", s.handleSyncJoinPreview)
	m.HandleFunc("POST /api/sync/join", s.handleSyncJoin)
	s.registerFriendRoutes()
	m.HandleFunc("POST /api/auth/passkey/options", s.handlePasskeyOptions)
	m.HandleFunc("POST /api/auth/passkey/login", s.handlePasskeyLogin)
	m.HandleFunc("POST /api/account/passkeys/options", s.handlePasskeyRegOptions)
	m.HandleFunc("GET /api/account/passkeys", s.handlePasskeyList)
	m.HandleFunc("POST /api/account/passkeys", s.handlePasskeyAdd)
	m.HandleFunc("DELETE /api/account/passkeys/{id}", s.handlePasskeyDelete)

	m.HandleFunc("GET /api/admin/users", s.handleAdminUsers)
	m.HandleFunc("POST /api/admin/users/{id}/disable", s.handleAdminDisable)
	m.HandleFunc("POST /api/admin/users/{id}/enable", s.handleAdminEnable)
	m.HandleFunc("DELETE /api/admin/users/{id}", s.handleAdminDelete)

	registerCRUD(s, "hosts", func(v *store.Vault) *[]store.Host { return &v.Hosts }, prepHost)
	registerCRUD(s, "groups", func(v *store.Vault) *[]store.Group { return &v.Groups }, prepGroup)
	registerCRUD(s, "keys", func(v *store.Vault) *[]store.Key { return &v.Keys }, prepKey)
	registerCRUD(s, "identities", func(v *store.Vault) *[]store.Identity { return &v.Identities }, nil)
	registerCRUD(s, "snippets", func(v *store.Vault) *[]store.Snippet { return &v.Snippets }, nil)
	registerCRUD(s, "forwards", func(v *store.Vault) *[]store.Forward { return &v.Forwards }, prepForward)
	registerCRUD(s, "knownhosts", func(v *store.Vault) *[]store.KnownHost { return &v.KnownHosts }, nil)
	registerCRUD(s, "history", func(v *store.Vault) *[]store.HistoryEntry { return &v.History }, nil)

	m.HandleFunc("DELETE /api/history", func(w http.ResponseWriter, r *http.Request) {
		a := accountFrom(r)
		err := a.store.Update(func(v *store.Vault) error { v.History = []store.HistoryEntry{}; return nil })
		if err != nil {
			writeError(w, err)
			return
		}
		a.pruneRecordings()
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
	m.HandleFunc("GET /api/recordings/{id}", s.handleRecordingGet)
	m.HandleFunc("DELETE /api/recordings/{id}", s.handleRecordingDelete)

	m.HandleFunc("GET /api/settings", func(w http.ResponseWriter, r *http.Request) {
		accountFrom(r).store.Read(func(v *store.Vault) { writeJSON(w, 200, v.Settings) })
	})
	m.HandleFunc("PUT /api/settings", func(w http.ResponseWriter, r *http.Request) {
		var st store.Settings
		if err := readJSON(r, &st); err != nil {
			writeError(w, err)
			return
		}
		if err := accountFrom(r).store.Update(func(v *store.Vault) error { v.Settings = st; return nil }); err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, 200, st)
	})

	m.HandleFunc("GET /api/commands", func(w http.ResponseWriter, r *http.Request) {
		accountFrom(r).store.Read(func(v *store.Vault) { writeJSON(w, 200, v.Commands) })
	})
	m.HandleFunc("POST /api/commands", s.handleCommandsPost)
	m.HandleFunc("DELETE /api/commands", func(w http.ResponseWriter, r *http.Request) {
		err := accountFrom(r).store.Update(func(v *store.Vault) error { v.Commands = []store.CommandEntry{}; return nil })
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	})

	m.HandleFunc("GET /api/workspace", func(w http.ResponseWriter, r *http.Request) {
		accountFrom(r).store.Read(func(v *store.Vault) { writeJSON(w, 200, v.Workspace) })
	})
	m.HandleFunc("PUT /api/workspace", func(w http.ResponseWriter, r *http.Request) {
		var ws store.Workspace
		if err := readJSON(r, &ws); err != nil {
			writeError(w, err)
			return
		}
		if err := validateWorkspace(&ws); err != nil {
			writeError(w, err)
			return
		}
		if err := accountFrom(r).store.Update(func(v *store.Vault) error { v.Workspace = ws; return nil }); err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, 200, ws)
	})

	m.HandleFunc("GET /api/info", func(w http.ResponseWriter, r *http.Request) {
		a := accountFrom(r)
		info := a.store.Info()
		info["authRequired"] = s.live().Password != ""
		info["user"] = a.view()
		info["capabilities"] = s.capabilities(a)
		info["version"] = s.version()
		writeJSON(w, 200, info)
	})
	m.HandleFunc("GET /api/vault/export", func(w http.ResponseWriter, r *http.Request) {
		data, err := accountFrom(r).store.Export()
		if err != nil {
			writeError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Disposition", `attachment; filename="termiyou-vault.encrypted.json"`)
		_, _ = w.Write(data)
	})
	m.HandleFunc("POST /api/vault/import", func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(io.LimitReader(r.Body, 64<<20))
		if err != nil {
			writeError(w, err)
			return
		}
		if err := accountFrom(r).store.Import(data); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
	m.HandleFunc("GET /api/vault/version", func(w http.ResponseWriter, r *http.Request) {
		st := accountFrom(r).store
		// A cheap check against the backend, at most every few seconds.
		if _, err := st.RefreshIfOlder(r.Context(), 5*time.Second); err != nil {
			log.Printf("vault refresh: %v", err)
		}
		writeJSON(w, 200, map[string]string{"version": st.Version()})
	})
	m.HandleFunc("POST /api/vault/reload", func(w http.ResponseWriter, r *http.Request) {
		if err := accountFrom(r).store.Reload(r.Context()); err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	})

	m.HandleFunc("POST /api/keys/generate", s.handleKeyGenerate)
	m.HandleFunc("POST /api/keys/{id}/export", s.handleKeyExport)
	m.HandleFunc("POST /api/exec", s.handleExec)
	m.HandleFunc("POST /api/hoststatus", s.handleHostStatus)
	m.HandleFunc("POST /api/hoststats", s.handleHostStats)

	m.HandleFunc("GET /api/forwards/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, accountFrom(r).fwd.Status())
	})
	m.HandleFunc("POST /api/forwards/{id}/start", s.handleForwardStart)
	m.HandleFunc("POST /api/forwards/{id}/stop", func(w http.ResponseWriter, r *http.Request) {
		a := accountFrom(r)
		a.fwd.Stop(r.PathValue("id"))
		writeJSON(w, 200, a.fwd.Status())
	})

	m.HandleFunc("POST /api/sftp/open", s.handleSFTPOpen)
	m.HandleFunc("POST /api/sftp/close", s.handleSFTPClose)
	m.HandleFunc("GET /api/sftp/list", s.handleSFTPList)
	m.HandleFunc("GET /api/sftp/download", s.handleSFTPDownload)
	m.HandleFunc("GET /api/sftp/read", s.handleSFTPRead)
	m.HandleFunc("POST /api/sftp/write", s.handleSFTPWrite)
	m.HandleFunc("POST /api/sftp/upload", s.handleSFTPUpload)
	m.HandleFunc("POST /api/sftp/mkdir", s.handleSFTPMkdir)
	m.HandleFunc("POST /api/sftp/rename", s.handleSFTPRename)
	m.HandleFunc("POST /api/sftp/delete", s.handleSFTPDelete)
	m.HandleFunc("POST /api/sftp/chmod", s.handleSFTPChmod)
	m.HandleFunc("POST /api/sftp/transfer", s.handleSFTPTransfer)
	m.HandleFunc("GET /api/sftp/transfers", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, accountFrom(r).xfer.Snapshot())
	})
	m.HandleFunc("POST /api/sftp/transfers/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		a := accountFrom(r)
		a.xfer.Cancel(r.PathValue("id"))
		writeJSON(w, 200, a.xfer.Snapshot())
	})
	m.HandleFunc("POST /api/sftp/transfers/clear", func(w http.ResponseWriter, r *http.Request) {
		a := accountFrom(r)
		a.xfer.ClearFinished()
		writeJSON(w, 200, a.xfer.Snapshot())
	})

	m.HandleFunc("GET /ws/terminal", s.handleTerminal)

	s.registerShareRoutes()
	s.registerGuestRoutes()

	m.Handle("GET /", http.FileServerFS(s.static))
}

// registerCRUD wires list/create/update/delete endpoints for a vault collection.
func registerCRUD[T any, PT interface {
	*T
	M() *store.Meta
}](s *Server, name string, sel func(*store.Vault) *[]T, prep func(v *store.Vault, item PT) error) {
	s.mux.HandleFunc("GET /api/"+name, func(w http.ResponseWriter, r *http.Request) {
		accountFrom(r).store.Read(func(v *store.Vault) { writeJSON(w, 200, *sel(v)) })
	})
	s.mux.HandleFunc("POST /api/"+name, func(w http.ResponseWriter, r *http.Request) {
		var item T
		if err := readJSON(r, &item); err != nil {
			writeError(w, err)
			return
		}
		p := PT(&item)
		now := time.Now().UTC()
		*p.M() = store.Meta{ID: store.NewID(), CreatedAt: now, UpdatedAt: now}
		err := accountFrom(r).store.Update(func(v *store.Vault) error {
			if prep != nil {
				if err := prep(v, p); err != nil {
					return err
				}
			}
			*sel(v) = append(*sel(v), item)
			return nil
		})
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, 201, item)
	})
	s.mux.HandleFunc("PUT /api/"+name+"/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var item T
		if err := readJSON(r, &item); err != nil {
			writeError(w, err)
			return
		}
		p := PT(&item)
		err := accountFrom(r).store.Update(func(v *store.Vault) error {
			list := *sel(v)
			for i := range list {
				old := PT(&list[i]).M()
				if old.ID != id {
					continue
				}
				*p.M() = store.Meta{ID: id, CreatedAt: old.CreatedAt, UpdatedAt: time.Now().UTC()}
				if prep != nil {
					if err := prep(v, p); err != nil {
						return err
					}
				}
				list[i] = item
				return nil
			}
			return &httpError{404, name + " item not found"}
		})
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, 200, item)
	})
	s.mux.HandleFunc("DELETE /api/"+name+"/{id}", func(w http.ResponseWriter, r *http.Request) {
		a := accountFrom(r)
		id := r.PathValue("id")
		if name == "forwards" {
			a.fwd.Stop(id)
		}
		err := a.store.Update(func(v *store.Vault) error {
			list := *sel(v)
			for i := range list {
				if PT(&list[i]).M().ID == id {
					*sel(v) = append(list[:i:i], list[i+1:]...)
					cleanupRefs(v, name, id)
					return nil
				}
			}
			return &httpError{404, name + " item not found"}
		})
		if err != nil {
			writeError(w, err)
			return
		}
		if name == "history" {
			a.pruneRecordings()
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
}

// cleanupRefs clears dangling references after an entity is deleted.
func cleanupRefs(v *store.Vault, kind, id string) {
	switch kind {
	case "groups":
		parent := ""
		for _, g := range v.Groups {
			if g.ID == id {
				parent = g.ParentID
			}
		}
		for i := range v.Hosts {
			if v.Hosts[i].GroupID == id {
				v.Hosts[i].GroupID = parent
			}
		}
		for i := range v.Groups {
			if v.Groups[i].ParentID == id {
				v.Groups[i].ParentID = parent
			}
		}
	case "keys":
		for i := range v.Hosts {
			if v.Hosts[i].KeyID == id {
				v.Hosts[i].KeyID = ""
			}
		}
		for i := range v.Groups {
			if v.Groups[i].KeyID == id {
				v.Groups[i].KeyID = ""
			}
		}
		for i := range v.Identities {
			if v.Identities[i].KeyID == id {
				v.Identities[i].KeyID = ""
			}
		}
	case "identities":
		for i := range v.Hosts {
			if v.Hosts[i].IdentityID == id {
				v.Hosts[i].IdentityID = ""
			}
		}
		for i := range v.Groups {
			if v.Groups[i].IdentityID == id {
				v.Groups[i].IdentityID = ""
			}
		}
	case "snippets":
		for i := range v.Hosts {
			if v.Hosts[i].StartupSnippetID == id {
				v.Hosts[i].StartupSnippetID = ""
			}
		}
	case "hosts":
		for i := range v.Hosts {
			if v.Hosts[i].JumpHostID == id {
				v.Hosts[i].JumpHostID = ""
			}
		}
		kept := v.Forwards[:0]
		for _, f := range v.Forwards {
			if f.HostID != id {
				kept = append(kept, f)
			}
		}
		v.Forwards = kept
	}
}

// validateWorkspace enforces size limits and normalizes nil slices.
func validateWorkspace(ws *store.Workspace) error {
	if ws.Tabs == nil {
		ws.Tabs = []store.WorkspaceTab{}
	}
	if ws.SFTP == nil {
		ws.SFTP = []store.WorkspaceSFTPPane{}
	}
	if len(ws.Tabs) > store.MaxWorkspaceTabs {
		return badRequest("too many tabs")
	}
	if len(ws.SFTP) > 2 {
		return badRequest("too many sftp panes")
	}
	long := func(ss ...string) bool {
		for _, x := range ss {
			if len(x) > store.MaxWorkspaceStr {
				return true
			}
		}
		return false
	}
	for _, t := range ws.Tabs {
		if long(t.HostID, t.Quick, t.Label) {
			return badRequest("tab field too long")
		}
	}
	for _, p := range ws.SFTP {
		if long(p.HostID, p.Path) {
			return badRequest("sftp field too long")
		}
	}
	if ws.Active < 0 || ws.Active >= len(ws.Tabs) {
		ws.Active = 0
	}
	return nil
}

func prepHost(v *store.Vault, h *store.Host) error {
	h.Address = strings.TrimSpace(h.Address)
	if h.Address == "" {
		return badRequest("address is required")
	}
	if h.Label == "" {
		h.Label = h.Address
	}
	if h.Port < 0 || h.Port > 65535 {
		return badRequest("invalid port")
	}
	if h.JumpHostID == h.ID && h.ID != "" {
		return badRequest("a host cannot be its own jump host")
	}
	tags := []string{}
	seen := map[string]bool{}
	for _, t := range h.Tags {
		t = strings.TrimSpace(t)
		if t != "" && !seen[t] {
			seen[t] = true
			tags = append(tags, t)
		}
	}
	h.Tags = tags
	return nil
}

func prepGroup(v *store.Vault, g *store.Group) error {
	if strings.TrimSpace(g.Label) == "" {
		return badRequest("label is required")
	}
	// Reject cycles in the parent chain.
	for pid, n := g.ParentID, 0; pid != ""; n++ {
		if pid == g.ID || n > 64 {
			return badRequest("group cannot be nested inside itself")
		}
		next := ""
		for _, x := range v.Groups {
			if x.ID == pid {
				next = x.ParentID
			}
		}
		pid = next
	}
	return nil
}

func prepForward(v *store.Vault, f *store.Forward) error {
	switch f.Type {
	case "local", "remote", "dynamic":
	default:
		return badRequest("type must be local, remote or dynamic")
	}
	if f.HostID == "" {
		return badRequest("host is required")
	}
	if f.BindPort <= 0 || f.BindPort > 65535 {
		return badRequest("invalid bind port")
	}
	if f.Type != "dynamic" && (f.DestHost == "" || f.DestPort <= 0 || f.DestPort > 65535) {
		return badRequest("destination host and port are required")
	}
	if f.Label == "" {
		f.Label = f.Type + " " + itoa(f.BindPort)
	}
	return nil
}

// version is the build version, or "dev" for a build without one.
func (s *Server) version() string {
	if v := strings.TrimSpace(s.cfg.Version); v != "" {
		return v
	}
	return "dev"
}
