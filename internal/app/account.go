package app

import (
	"context"
	"errors"
	"log"
	"net/http"
	"sync"
	"time"

	"termiyou/internal/store"
)

// account is the runtime of one signed-in user. It exists while at least one
// session of that user is open. The master secret lives only in memory here.
type account struct {
	s      *Server
	id     string
	email  string
	role   string
	master string
	store  *store.Store
	fwd    *forwardManager
	sftp   *sftpManager
	xfer   *transferManager
	guest  *guestState
	recDir string

	sessions int // open sessions, guarded by Server.mu

	done      chan struct{}
	closeOnce sync.Once
}

var errAccountGone = errors.New("account no longer exists or is disabled")

func newAccount(s *Server, u store.User, master string, st *store.Store) *account {
	a := &account{
		s: s, id: u.ID, email: u.Email, role: u.Role, master: master, store: st,
		xfer: &transferManager{}, guest: newGuestState(), recDir: s.recDir(u.Email),
		done: make(chan struct{}),
	}
	a.fwd = newForwardManager(a)
	a.sftp = newSFTPManager()
	a.sftp.onClose = a.sftpClosed
	return a
}

type userView struct {
	ID           string `json:"id"`
	Email        string `json:"email"`
	Role         string `json:"role"`
	ServerAccess bool   `json:"serverAccess"`
	LocalSFTP    bool   `json:"localSftp"`
}

func (a *account) view() userView {
	return userView{ID: a.id, Email: a.email, Role: a.role, ServerAccess: a.serverAccess(), LocalSFTP: a.localSFTP()}
}

func (a *account) isAdmin() bool { return a.role == store.RoleAdmin }

// serverAccess reports whether the account may use the server machine itself:
// the local file system (SFTP "local") and port forwarding.
func (a *account) serverAccess() bool { return a.isAdmin() || a.s.live().UserServerAccess }

// localSFTP reports whether the account may browse the server's file system.
func (a *account) localSFTP() bool { return a.s.live().LocalSFTP && a.serverAccess() }

const localSFTPOffMsg = "the Local SFTP pane is disabled on this server (set TERMIYOU_LOCAL_PEERS=1 on the server to enable it)"

const serverAccessMsg = "this account may not use the server's local files or port forwarding (ask an administrator)"

// start runs the work that needs the open vault.
func (a *account) start() {
	a.migrateRecordings()
	a.pruneRecordings()
	a.autoStartForwards()
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-a.done:
				return
			case <-t.C:
				a.sweepShares()
			}
		}
	}()
}

// close stops everything the account runs: forwards, SFTP sessions, terminals
// and guest sessions. It is safe to call more than once.
func (a *account) close() {
	a.closeOnce.Do(func() {
		close(a.done)
		a.fwd.StopAll()
		a.sftp.stop()
		a.xfer.cancelAll()
		a.guest.closeAll()
	})
}

// autoStartForwards starts rules flagged autoStart. Hosts whose key is not yet
// trusted are skipped and reported in the forward status. Accounts without
// server access never start forwards.
func (a *account) autoStartForwards() {
	if !a.serverAccess() {
		return
	}
	var list []store.Forward
	a.store.Read(func(v *store.Vault) {
		for _, f := range v.Forwards {
			if f.AutoStart {
				list = append(list, f)
			}
		}
	})
	for _, f := range list {
		go func(f store.Forward) {
			if err := a.fwd.Start(f, &restPrompter{}); err != nil {
				log.Printf("autostart forward %q: %v", f.Label, err)
			}
		}(f)
	}
}

// ---- sessions ----

const sessionCookie = "termiyou_session"

// sessionFor returns the account and cookie token of a request's session.
func (s *Server) sessionFor(r *http.Request) (*account, string) {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return nil, ""
	}
	s.mu.Lock()
	sess := s.sessions[c.Value]
	if sess == nil {
		s.mu.Unlock()
		return nil, ""
	}
	now := time.Now()
	expired := now.After(sess.expires) || now.Sub(sess.last) > sessionIdle
	if !expired {
		sess.last = now
	}
	a := s.running[sess.userID]
	s.mu.Unlock()
	if expired {
		s.endSession(c.Value)
		return nil, ""
	}
	if a == nil {
		return nil, ""
	}
	return a, c.Value
}

// startSession opens the account runtime if needed and registers a session.
// master is the verified master secret of the user.
func (s *Server) startSession(u store.User, master string) (string, *account, error) {
	// One lock per user: opening one slow vault does not block other logins.
	ul := s.userLock(u.ID)
	ul.Lock()
	defer ul.Unlock()
	s.janitorOnce.Do(func() { go s.janitor() })
	tok := randomToken(32)
	var fresh *account
	for {
		s.mu.Lock()
		a := s.running[u.ID]
		isNew := false
		if a == nil && fresh != nil {
			a, isNew = fresh, true
			s.running[u.ID] = a
		}
		if a != nil {
			// Checked under s.mu: dropUser runs after the index change, so a
			// login racing with disable or delete cannot leave a runtime behind.
			if cur, ok := s.index.ByID(u.ID); !ok || cur.Disabled {
				if isNew {
					delete(s.running, u.ID)
				}
				s.mu.Unlock()
				if fresh != nil {
					fresh.close()
				}
				return "", nil, errAccountGone
			}
			a.sessions++
			now := time.Now()
			s.sessions[tok] = &session{userID: u.ID, expires: now.Add(sessionLifetime), last: now}
			s.mu.Unlock()
			if isNew {
				a.start()
			}
			return tok, a, nil
		}
		s.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		st, err := store.Open(ctx, s.cfg.Provider.Vault(u.Email), master)
		cancel()
		if err != nil {
			return "", nil, err
		}
		fresh = newAccount(s, u, master, st)
	}
}

// endSession drops one session and closes the account runtime after the last.
func (s *Server) endSession(token string) {
	s.mu.Lock()
	sess := s.sessions[token]
	if sess == nil {
		s.mu.Unlock()
		return
	}
	delete(s.sessions, token)
	var closing *account
	if a := s.running[sess.userID]; a != nil {
		a.sessions--
		if a.sessions <= 0 {
			delete(s.running, sess.userID)
			closing = a
		}
	}
	s.mu.Unlock()
	if closing != nil {
		closing.close()
	}
}

func (s *Server) userLock(id string) *sync.Mutex {
	v, _ := s.userLocks.LoadOrStore(id, &sync.Mutex{})
	return v.(*sync.Mutex)
}

// endPresented ends the session whose cookie the request carries, if any, so a
// fresh login in the same browser does not leave the old session behind.
func (s *Server) endPresented(r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil && c.Value != "" {
		s.endSession(c.Value)
	}
}

// dropOtherSessions ends every session of a user except keep. The runtime
// stays open because keep still counts.
func (s *Server) dropOtherSessions(id, keep string) {
	s.mu.Lock()
	n := 0
	for tok, ss := range s.sessions {
		if ss.userID == id && tok != keep {
			delete(s.sessions, tok)
			n++
		}
	}
	if a := s.running[id]; a != nil {
		a.sessions -= n
	}
	s.mu.Unlock()
}

// dropUser ends every session of a user and closes the runtime.
func (s *Server) dropUser(id string) {
	s.mu.Lock()
	for tok, ss := range s.sessions {
		if ss.userID == id {
			delete(s.sessions, tok)
		}
	}
	a := s.running[id]
	delete(s.running, id)
	s.mu.Unlock()
	if a != nil {
		a.close()
	}
}

func (s *Server) runningAccount(id string) *account {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running[id]
}

func (s *Server) isOnline(id string) bool { return s.runningAccount(id) != nil }

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, tok string) {
	// No MaxAge: a session cookie, dropped when the browser is closed.
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: tok, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https",
	})
}

// janitor removes expired sessions and stale limiter entries.
func (s *Server) janitor() {
	t := time.NewTicker(5 * time.Minute)
	defer t.Stop()
	for range t.C {
		s.expireSessions()
		s.glim.startIP.sweep(time.Hour)
		s.glim.verifyBad.sweep(time.Hour)
		s.signupLim.sweep(time.Hour)
		s.mailLim.sweep(time.Hour)
		s.pkOptions.sweep(time.Minute)
		s.pkChal.sweep()
		s.sweepFails()
	}
}

// sweepFails drops lockout counters that have been idle for an hour.
func (s *Server) sweepFails() {
	s.failMu.Lock()
	defer s.failMu.Unlock()
	for k, f := range s.fails {
		if time.Since(f.last) > time.Hour && time.Now().After(f.until) {
			delete(s.fails, k)
		}
	}
}

func (s *Server) expireSessions() {
	now := time.Now()
	var dead []string
	s.mu.Lock()
	for tok, ss := range s.sessions {
		if now.After(ss.expires) || now.Sub(ss.last) > sessionIdle {
			dead = append(dead, tok)
		}
	}
	s.mu.Unlock()
	for _, tok := range dead {
		s.endSession(tok)
	}
}

// ---- brute-force limits ----

// admit counts a key attempt before it is checked, so parallel guesses cannot
// skip the limit. It returns the time the caller must wait, or 0 when the
// attempt may proceed.
func (s *Server) admit(name, ip string, known bool) time.Duration {
	s.failMu.Lock()
	defer s.failMu.Unlock()
	get := func(k string) *failState {
		f := s.fails[k]
		if f == nil {
			f = &failState{}
			s.fails[k] = f
		}
		return f
	}
	// A strict counter per (name, client IP) so one client cannot lock the
	// real user out, and a looser ceiling per name so many addresses cannot
	// guess without bound. Unknown names are counted per client IP only.
	if !known {
		name = "?"
	}
	fp := get(name + "|" + ip)
	var fc *failState
	if known {
		fc = get("~" + name)
	}
	wait := time.Until(fp.until)
	if fc != nil {
		if w := time.Until(fc.until); w > wait {
			wait = w
		}
	}
	if wait > 0 {
		return wait
	}
	fp.hit(s.failLimit, s.lockBase)
	if fc != nil {
		fc.hit(s.failLimit*6, s.lockBase)
	}
	return 0
}

// forgive clears the counters of a name after a correct key.
func (s *Server) forgive(name, ip string, known bool) {
	s.failMu.Lock()
	defer s.failMu.Unlock()
	if known {
		delete(s.fails, name+"|"+ip)
		delete(s.fails, "~"+name)
	}
}

func writeThrottled(w http.ResponseWriter, wait time.Duration) {
	secs := int(wait.Seconds()) + 1
	w.Header().Set("Retry-After", itoa(secs))
	writeCode(w, http.StatusTooManyRequests, "throttled", "too many wrong keys, try again in "+itoa(secs)+" seconds")
}

// initDummy prepares a keys file used to spend the same scrypt time for names
// that do not exist.
func (s *Server) initDummy() {
	s.dummyOnce.Do(func() {
		if k, _, _, err := store.CreateKeys("dummy-key-for-timing"); err == nil {
			s.dummyKeys = k
		}
	})
}

func (s *Server) dummyUnlock(secret string) {
	s.initDummy()
	if s.dummyKeys == nil {
		return
	}
	if secret == "" {
		secret = "x"
	}
	_, _ = s.dummyKeys.UnlockWithKey(secret)
}
