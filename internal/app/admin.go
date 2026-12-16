package app

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"time"

	"termiyou/internal/store"
)

type adminUserView struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Role      string    `json:"role"`
	Disabled  bool      `json:"disabled"`
	CreatedAt time.Time `json:"createdAt"`
	Online    bool      `json:"online"`
}

// adminOnly returns the calling admin, or writes a 403 and returns nil.
func adminOnly(w http.ResponseWriter, r *http.Request) *account {
	a := accountFrom(r)
	if a == nil || !a.isAdmin() {
		writeErr(w, http.StatusForbidden, "admin only")
		return nil
	}
	return a
}

func (s *Server) handleAdminUsers(w http.ResponseWriter, r *http.Request) {
	if adminOnly(w, r) == nil {
		return
	}
	s.refreshIndex()
	users := s.index.List()
	out := make([]adminUserView, 0, len(users))
	for _, u := range users {
		out = append(out, adminUserView{
			ID: u.ID, Email: u.Email, Role: u.Role, Disabled: u.Disabled,
			CreatedAt: u.CreatedAt, Online: s.isOnline(u.ID),
		})
	}
	writeJSON(w, 200, out)
}

func adminErr(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrUserNotFound) {
		writeErr(w, http.StatusNotFound, "user not found")
		return
	}
	writeErr(w, http.StatusBadRequest, err.Error())
}

func (s *Server) handleAdminDisable(w http.ResponseWriter, r *http.Request) {
	me := adminOnly(w, r)
	if me == nil {
		return
	}
	id := r.PathValue("id")
	if id == me.id {
		writeErr(w, http.StatusBadRequest, "you cannot disable your own account")
		return
	}
	if !s.revokeForAccount(w, r, me, id) {
		return
	}
	if err := s.index.SetDisabled(id, true); err != nil {
		adminErr(w, err)
		return
	}
	s.dropUser(id)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleAdminEnable(w http.ResponseWriter, r *http.Request) {
	if adminOnly(w, r) == nil {
		return
	}
	if err := s.index.SetDisabled(r.PathValue("id"), false); err != nil {
		adminErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// handleAdminDelete removes an account with its vault, keys and recordings.
func (s *Server) handleAdminDelete(w http.ResponseWriter, r *http.Request) {
	me := adminOnly(w, r)
	if me == nil {
		return
	}
	id := r.PathValue("id")
	if id == me.id {
		writeErr(w, http.StatusBadRequest, "you cannot delete your own account")
		return
	}
	target, found := s.index.ByID(id)
	if !found {
		adminErr(w, store.ErrUserNotFound)
		return
	}
	if !s.revokeForAccount(w, r, me, id) {
		return
	}
	if err := s.index.Delete(id); err != nil {
		adminErr(w, err)
		return
	}
	s.dropUser(id)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := s.cfg.Provider.RemoveUser(ctx, target.Email); err != nil {
		log.Printf("delete user %s: %v", target.Email, err)
		writeErr(w, http.StatusInternalServerError, "account removed but its stored data could not be deleted: "+err.Error())
		return
	}
	if dir := s.recDir(target.Email); dir != "" {
		if err := os.RemoveAll(dir); err != nil {
			log.Printf("delete recordings of %s: %v", target.Email, err)
		}
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// revokeForAccount revokes the folder key of the account id when it is a
// friend the administrator me invited, so a disabled or deleted friend is cut
// off at once. It writes the error and returns false when that fails.
func (s *Server) revokeForAccount(w http.ResponseWriter, r *http.Request, me *account, id string) bool {
	u, ok := s.index.ByID(id)
	if !ok {
		return true
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	if _, err := s.revokeFriendKey(ctx, me, u.Email); err != nil {
		writeError(w, err)
		return false
	}
	return true
}
