package app

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"net/http"
	"strings"
	"time"

	"termiyou/internal/store"
)

// Friends: the administrator of a synced app can give other people a folder
// of the same bucket. The app creates an IAM user per friend, limited to that
// folder, and an invite code (QR, link or file) protected by a one-time
// password. The friend's app opens the invite, moves onto the folder and the
// friend signs up there with their own email and key, as on a server. Their
// data is encrypted with their key, and their access key cannot reach any
// other folder. The IAM credentials and the friend list are kept only in the
// administrator's encrypted vault.

// maxFriends caps the friends of one account.
const maxFriends = 100

func (s *Server) registerFriendRoutes() {
	m := s.mux
	m.HandleFunc("GET /api/sync/friends", s.handleFriendsGet)
	m.HandleFunc("POST /api/sync/friends/iam", s.handleFriendsIAMSet)
	m.HandleFunc("DELETE /api/sync/friends/iam", s.handleFriendsIAMClear)
	m.HandleFunc("POST /api/sync/friends", s.handleFriendInvite)
	m.HandleFunc("DELETE /api/sync/friends/{id}", s.handleFriendRemove)
}

// friendView is a friend as shown to the administrator.
type friendView struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Folder    string    `json:"folder"`
	IAMUser   string    `json:"iamUser"`
	CreatedAt time.Time `json:"createdAt"`
}

// friendsAdmin checks that sync is on with a bucket on Amazon S3 and that the
// caller is the administrator. It returns the bucket settings in use.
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
		views = append(views, friendView{ID: f.ID, Email: f.Email, Folder: f.Folder, IAMUser: f.IAMUser, CreatedAt: f.CreatedAt})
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

var invitePassEnc = base32.StdEncoding.WithPadding(base32.NoPadding)

// newInvitePassword returns 120 random bits as six dash separated groups.
func newInvitePassword() (string, error) {
	b := make([]byte, 15)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	s := invitePassEnc.EncodeToString(b)
	parts := make([]string, 0, 6)
	for i := 0; i < len(s); i += 4 {
		parts = append(parts, s[i:i+4])
	}
	return strings.Join(parts, "-"), nil
}

// handleFriendInvite creates a friend's IAM user and folder and returns the
// invite code with its password. The password is shown once.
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
			writeCode(w, http.StatusConflict, "exists", "this friend already has a folder; remove them first to send a new invite")
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	c := s.iamClient(*adm)
	f, fst, err := store.ProvisionFriend(ctx, c, st, email, adm.Boundary)
	if err != nil {
		writeCode(w, http.StatusBadGateway, "iam", err.Error())
		return
	}
	pass, err := newInvitePassword()
	if err == nil {
		var code string
		code, err = store.EncryptJoin(store.JoinPayload{Email: email, S3: fst, Invite: true}, pass)
		if err == nil {
			err = a.store.Update(func(v *store.Vault) error {
				v.Friends = append(v.Friends, f)
				return nil
			})
		}
		if err == nil {
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, 201, map[string]any{
				"code": code, "password": pass,
				"friend": friendView{ID: f.ID, Email: f.Email, Folder: f.Folder, IAMUser: f.IAMUser, CreatedAt: f.CreatedAt},
			})
			return
		}
	}
	_ = store.RevokeFriend(context.WithoutCancel(ctx), c, f)
	writeError(w, err)
}

// handleFriendRemove revokes a friend's access (keys, policy and IAM user)
// and, with ?data=1, deletes their folder.
func (s *Server) handleFriendRemove(w http.ResponseWriter, r *http.Request) {
	a, st, ok := s.friendsAdmin(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	adm, list := a.friendState()
	var f *store.Friend
	for i := range list {
		if list[i].ID == id {
			f = &list[i]
		}
	}
	if f == nil {
		writeErr(w, http.StatusNotFound, "friend not found")
		return
	}
	if adm == nil {
		writeCode(w, http.StatusConflict, "noiam", "add IAM credentials first, they are needed to revoke the friend's key")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	if err := store.RevokeFriend(ctx, s.iamClient(*adm), *f); err != nil {
		writeCode(w, http.StatusBadGateway, "iam", "could not revoke the friend's key: "+err.Error())
		return
	}
	if r.URL.Query().Get("data") == "1" {
		if err := store.DeleteFriendData(ctx, st.Provider(), *f); err != nil {
			writeCode(w, http.StatusBadGateway, "unreachable", "the key is revoked, but the folder could not be deleted: "+err.Error())
			return
		}
	}
	if err := a.store.Update(func(v *store.Vault) error {
		kept := v.Friends[:0]
		for _, x := range v.Friends {
			if x.ID != id {
				kept = append(kept, x)
			}
		}
		v.Friends = kept
		return nil
	}); err != nil {
		writeError(w, err)
		return
	}
	adm, list = a.friendState()
	writeJSON(w, 200, friendsJSON(adm, list))
}

// joinInvite moves this device onto a friend's folder from an invite. The
// folder must be empty: this device's accounts (none on a new install) are
// copied there, and the friend then signs up or logs in as usual.
func (s *Server) joinInvite(w http.ResponseWriter, r *http.Request, p store.JoinPayload) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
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
	if has {
		writeCode(w, http.StatusConflict, "remote-has-data",
			"this invite was already used: on your other device open Settings, Sync, Add a device, and join with that code")
		return
	}
	if err := store.CopyProviderNew(ctx, s.live().AppSync.Local, rp); err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeCode(w, http.StatusConflict, "remote-has-data", "this invite was just used by another device")
			return
		}
		writeCode(w, http.StatusBadGateway, "copy", "could not set up your folder: "+err.Error())
		return
	}
	if err := s.activateSync(p.S3); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok": true, "relogin": true, "invite": true, "email": p.Email, "fresh": s.index.Count() == 0, "sync": s.syncState(),
	})
}
