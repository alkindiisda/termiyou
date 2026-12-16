package app

import (
	"context"
	"crypto/rand"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"termiyou/internal/store"
)

// Friends: an app synced to a bucket behaves like a server on that bucket
// (shared users.json, data in users/<email>/). The bucket owner can also give
// people access without sharing the bucket key: inviting a friend adds their
// account to users.json, as a sign-up on a server would, and creates an IAM
// user whose key opens only users/<email>/. The invite (QR, link or file,
// protected by a one-time password) carries the bucket settings with that
// key, so the friend never types S3 details. Their app then uses the folder
// as their own account, with their own email and encryption key.
//
// The IAM credentials and the friend list are kept only in the bucket owner's
// encrypted vault. Disabling or deleting a friend in Settings, Users also
// revokes their key, as does Remove in the Friends list.

// maxFriends caps the friends of one account.
const maxFriends = 100

func (s *Server) registerFriendRoutes() {
	m := s.mux
	m.HandleFunc("GET /api/sync/friends", s.handleFriendsGet)
	m.HandleFunc("POST /api/sync/friends/iam", s.handleFriendsIAMSet)
	m.HandleFunc("DELETE /api/sync/friends/iam", s.handleFriendsIAMClear)
	m.HandleFunc("POST /api/sync/friends", s.handleFriendInvite)
	m.HandleFunc("DELETE /api/sync/friends/{email}", s.handleFriendRemove)
}

// friendView is a friend as shown to the administrator.
type friendView struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Folder    string    `json:"folder"`
	IAMUser   string    `json:"iamUser"`
	CreatedAt time.Time `json:"createdAt"`
}

func viewOf(f store.Friend) friendView {
	return friendView{ID: f.ID, Email: f.Email, Folder: f.Folder, IAMUser: f.IAMUser, CreatedAt: f.CreatedAt}
}

// friendsAdmin checks that this app syncs with the whole bucket (not a folder
// limited key) on Amazon S3 and that the caller is the administrator. It
// returns the bucket settings in use.
func (s *Server) friendsAdmin(w http.ResponseWriter, r *http.Request) (*account, store.S3Settings, bool) {
	a, ok := s.syncAdmin(w, r)
	if !ok {
		return nil, store.S3Settings{}, false
	}
	st := s.syncSettings()
	if st == nil {
		writeCode(w, http.StatusConflict, "disabled", "turn sync on first")
		return nil, store.S3Settings{}, false
	}
	if st.Account != "" {
		writeCode(w, http.StatusConflict, "folderkey", "this device's key opens only your own folder; the bucket owner invites friends")
		return nil, store.S3Settings{}, false
	}
	if st.Endpoint != "" && s.cfg.IAMEndpoint == "" {
		// Friends' keys are made with AWS IAM. An IAM endpoint in the config
		// (an IAM-compatible service, or tests) allows other S3 endpoints.
		writeCode(w, http.StatusConflict, "notaws", store.ErrFriendsNeedAWS.Error())
		return nil, store.S3Settings{}, false
	}
	return a, *st, true
}

// friendState reads the IAM credentials and friend list from the vault.
func (a *account) friendState() (*store.FriendAdmin, []store.Friend) {
	var adm *store.FriendAdmin
	var list []store.Friend
	a.store.Read(func(v *store.Vault) {
		if v.FriendAdmin != nil {
			c := *v.FriendAdmin
			adm = &c
		}
		list = append([]store.Friend(nil), v.Friends...)
	})
	return adm, list
}

func friendsJSON(adm *store.FriendAdmin, list []store.Friend) map[string]any {
	views := make([]friendView, 0, len(list))
	for _, f := range list {
		views = append(views, viewOf(f))
	}
	iam := map[string]any{"configured": adm != nil}
	if adm != nil {
		iam["accessKey"] = maskKey(adm.AccessKey)
		iam["boundary"] = adm.Boundary
	}
	return map[string]any{"iam": iam, "friends": views}
}

// maskKey shows only the end of an access key id.
func maskKey(k string) string {
	if len(k) <= 4 {
		return "****"
	}
	return "****" + k[len(k)-4:]
}

func (s *Server) handleFriendsGet(w http.ResponseWriter, r *http.Request) {
	a, _, ok := s.friendsAdmin(w, r)
	if !ok {
		return
	}
	adm, list := a.friendState()
	writeJSON(w, 200, friendsJSON(adm, list))
}

// handleFriendsIAMSet checks IAM credentials (they must be able to list the
// friend users) and saves them in the administrator's vault.
func (s *Server) handleFriendsIAMSet(w http.ResponseWriter, r *http.Request) {
	a, _, ok := s.friendsAdmin(w, r)
	if !ok {
		return
	}
	var req store.FriendAdmin
	if err := readJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	if err := req.Normalize(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if _, err := s.iamClient(req).ListUserNames(ctx, store.FriendIAMPath); err != nil {
		writeCode(w, http.StatusBadGateway, "iam", "these IAM credentials do not work: "+err.Error())
		return
	}
	req.UpdatedAt = time.Now().UTC()
	if err := a.store.Update(func(v *store.Vault) error {
		v.FriendAdmin = &req
		return nil
	}); err != nil {
		writeError(w, err)
		return
	}
	adm, list := a.friendState()
	writeJSON(w, 200, friendsJSON(adm, list))
}

func (s *Server) handleFriendsIAMClear(w http.ResponseWriter, r *http.Request) {
	a, _, ok := s.friendsAdmin(w, r)
	if !ok {
		return
	}
	if err := a.store.Update(func(v *store.Vault) error {
		v.FriendAdmin = nil
		return nil
	}); err != nil {
		writeError(w, err)
		return
	}
	adm, list := a.friendState()
	writeJSON(w, 200, friendsJSON(adm, list))
}

// iamClient returns the IAM client for the credentials, pointed at the test
// endpoint when one is configured.
func (s *Server) iamClient(adm store.FriendAdmin) *store.IAMClient {
	c := adm.Client()
	c.Endpoint = s.cfg.IAMEndpoint
	return c
}

// newInvitePassword returns 120 random bits as six dash separated groups of
// four base32 characters.
func newInvitePassword() string {
	s := rand.Text()[:24]
	parts := make([]string, 0, 6)
	for i := 0; i < len(s); i += 4 {
		parts = append(parts, s[i:i+4])
	}
	return strings.Join(parts, "-")
}

// handleFriendInvite gives an account a key for its own folder and returns the
// invite code with its password (shown once). A new email gets an account in
// users.json, like a sign-up on a server; an existing user account (for
// example one whose key was revoked) gets a new key and is enabled again.
func (s *Server) handleFriendInvite(w http.ResponseWriter, r *http.Request) {
	a, st, ok := s.friendsAdmin(w, r)
	if !ok {
		return
	}
	var req struct {
		Email string `json:"email"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	email := store.NormalizeEmail(req.Email)
	if err := store.ValidateEmail(email); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	adm, list := a.friendState()
	if adm == nil {
		writeCode(w, http.StatusConflict, "noiam", "add IAM credentials first")
		return
	}
	if len(list) >= maxFriends {
		writeErr(w, http.StatusConflict, "too many friends")
		return
	}
	for _, f := range list {
		if f.Email == email {
			writeCode(w, http.StatusConflict, "exists", "this friend already has a key; remove it first to send a new invite")
			return
		}
	}
	s.refreshIndex()
	u, existed := s.index.ByEmail(email)
	if existed && u.Role != store.RoleUser {
		writeCode(w, http.StatusConflict, "admin", "an administrator account cannot be a friend")
		return
	}
	if !existed {
		var err error
		if u, err = s.index.Create(email, store.RoleUser); err != nil {
			writeError(w, err)
			return
		}
	}
	undo := func() {
		if !existed {
			_ = s.index.Rollback(u.ID)
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	c := s.iamClient(*adm)
	f, fst, err := store.ProvisionFriend(ctx, c, st, u.ID, email, adm.Boundary)
	if err != nil {
		undo()
		writeCode(w, http.StatusBadGateway, "iam", err.Error())
		return
	}
	pass := newInvitePassword()
	code, err := store.EncryptJoin(store.JoinPayload{Email: email, S3: fst, Invite: true}, pass)
	if err == nil {
		err = a.store.Update(func(v *store.Vault) error {
			v.Friends = append(v.Friends, f)
			return nil
		})
	}
	if err == nil && u.Disabled {
		err = s.index.SetDisabled(u.ID, false)
	}
	if err != nil {
		// Do not leave a key or account behind that nothing refers to.
		_ = store.RevokeFriend(context.WithoutCancel(ctx), c, f)
		undo()
		writeError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 201, map[string]any{"code": code, "password": pass, "friend": viewOf(f)})
}

// revokeFriendKey removes the IAM key of the friend with this email, if the
// administrator a invited one, and drops it from the friend list. It reports
// whether there was one. The account itself is not touched.
func (s *Server) revokeFriendKey(ctx context.Context, a *account, email string) (bool, error) {
	adm, list := a.friendState()
	var f *store.Friend
	for i := range list {
		if list[i].Email == email {
			f = &list[i]
		}
	}
	if f == nil {
		return false, nil
	}
	if adm == nil {
		return true, &httpError{http.StatusConflict, "add IAM credentials in Settings, Sync, Friends first, they are needed to revoke this friend's key"}
	}
	if err := store.RevokeFriend(ctx, s.iamClient(*adm), *f); err != nil {
		return true, &httpError{http.StatusBadGateway, "could not revoke the friend's key: " + err.Error()}
	}
	return true, a.store.Update(func(v *store.Vault) error {
		kept := v.Friends[:0]
		for _, x := range v.Friends {
			if x.Email != email {
				kept = append(kept, x)
			}
		}
		v.Friends = kept
		return nil
	})
}

// handleFriendRemove revokes a friend's key and disables their account, like
// Disable in Settings, Users. Their folder stays; deleting the account in
// Settings, Users removes it.
func (s *Server) handleFriendRemove(w http.ResponseWriter, r *http.Request) {
	a, _, ok := s.friendsAdmin(w, r)
	if !ok {
		return
	}
	email := store.NormalizeEmail(r.PathValue("email"))
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	found, err := s.revokeFriendKey(ctx, a, email)
	if err != nil {
		writeError(w, err)
		return
	}
	if !found {
		writeErr(w, http.StatusNotFound, "friend not found")
		return
	}
	if u, ok := s.index.ByEmail(email); ok {
		if err := s.index.SetDisabled(u.ID, true); err != nil {
			log.Printf("disable %s after revoking the key: %v", email, err)
		}
		s.dropUser(u.ID)
	}
	adm, list := a.friendState()
	writeJSON(w, 200, friendsJSON(adm, list))
}

// joinInvite moves this device onto a friend's folder from an invite. On a new
// install the friend then signs up (first time) or logs in (their account
// already has data). A device with an account can join only with that same
// email and an empty folder: its account is copied there.
func (s *Server) joinInvite(w http.ResponseWriter, r *http.Request, fresh bool, p store.JoinPayload) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	if !fresh {
		for _, u := range s.index.List() {
			if u.Email != p.Email {
				writeCode(w, http.StatusConflict, "otheraccount",
					"this invite is for "+p.Email+"; open it on a new install or on a device with that account only")
				return
			}
		}
	}
	rp := p.S3.Provider()
	if err := rp.Probe(ctx); err != nil {
		writeCode(w, http.StatusBadGateway, "unreachable",
			"the invite's key does not work yet (new keys can take a minute to start working), or it was revoked: "+err.Error())
		return
	}
	has, err := store.HasData(ctx, rp)
	if err != nil {
		writeCode(w, http.StatusBadGateway, "unreachable", err.Error())
		return
	}
	if has && !fresh {
		writeCode(w, http.StatusConflict, "remote-has-data",
			"your account already has data in the bucket: open the invite on a new install, or use Connect a device with a code from your other device")
		return
	}
	if !has {
		if err := store.CopyProviderNew(ctx, s.live().AppSync.Local, rp); err != nil {
			if errors.Is(err, store.ErrConflict) {
				writeCode(w, http.StatusConflict, "remote-has-data", "this invite was just used by another device")
				return
			}
			writeCode(w, http.StatusBadGateway, "copy", "could not set up your folder: "+err.Error())
			return
		}
	}
	if err := s.activateSync(p.S3); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok": true, "relogin": true, "invite": true, "email": p.Email,
		"fresh": s.index.Count() == 0, "sync": s.syncState(),
	})
}
