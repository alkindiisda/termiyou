package app

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"time"

	"termiyou/internal/store"
)

const (
	maxShareHours   = 168 // 7 days
	defaultShareHrs = 24
	maxActiveShares = 50

	maxInvitesPerHour    = 20  // invitation emails per account per hour
	maxInvitesAllPerHour = 200 // invitation emails server wide per hour
)

const sharingNotConfigured = "guest sharing is not configured: an administrator must set RESEND_API_KEY, TERMIYOU_MAIL_FROM and TERMIYOU_PUBLIC_URL on the server"

// NormalizePublicURL validates the public URL setting: https, except for loopback
// hosts used in development. The result has no trailing slash.
func NormalizePublicURL(raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "", errors.New("public URL must be an absolute http(s) URL")
	}
	if u.Scheme != "https" && !loopbackHost(u.Host) {
		return "", errors.New("public URL must use https unless the host is loopback")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("public URL must not have a query or fragment")
	}
	return u.String(), nil
}

func (s *Server) sharingEnabled() bool {
	return s.live().Mailer != nil && s.live().PublicURL != ""
}

type shareView struct {
	ID         string     `json:"id"`
	HostID     string     `json:"hostId"`
	HostLabel  string     `json:"hostLabel"`
	GuestEmail string     `json:"guestEmail"`
	Terminal   bool       `json:"terminal"`
	SFTP       string     `json:"sftp"`
	CreatedAt  time.Time  `json:"createdAt"`
	ExpiresAt  time.Time  `json:"expiresAt"`
	RedeemedAt *time.Time `json:"redeemedAt,omitempty"`
	RevokedAt  *time.Time `json:"revokedAt,omitempty"`
	Status     string     `json:"status"` // pending, active, expired, revoked
	Connected  bool       `json:"connected"`
}

func shareStatus(sh store.Share, now time.Time) string {
	switch {
	case sh.RevokedAt != nil:
		return "revoked"
	case !now.Before(sh.ExpiresAt):
		return "expired"
	case sh.RedeemedAt != nil:
		return "active"
	}
	return "pending"
}

func (s *Server) registerShareRoutes() {
	m := s.mux
	m.HandleFunc("GET /api/shares", s.handleSharesList)
	m.HandleFunc("POST /api/shares", s.handleShareCreate)
	m.HandleFunc("POST /api/shares/{id}/revoke", s.handleShareRevoke)
	m.HandleFunc("DELETE /api/shares/{id}", s.handleShareDelete)
}

func (s *Server) handleSharesList(w http.ResponseWriter, r *http.Request) {
	a := accountFrom(r)
	now := time.Now()
	out := []shareView{}
	a.store.Read(func(v *store.Vault) {
		for _, sh := range v.Shares {
			label := ""
			if h := findByID(v.Hosts, sh.HostID); h != nil {
				label = h.Label
			}
			out = append(out, shareView{
				ID: sh.ID, HostID: sh.HostID, HostLabel: label, GuestEmail: sh.GuestEmail,
				Terminal: sh.Terminal, SFTP: sh.SFTP, CreatedAt: sh.CreatedAt, ExpiresAt: sh.ExpiresAt,
				RedeemedAt: sh.RedeemedAt, RevokedAt: sh.RevokedAt, Status: shareStatus(sh, now),
			})
		}
	})
	for i := range out {
		out[i].Connected = a.guest.liveCount(out[i].ID) > 0 || a.sftp.shareCount(out[i].ID) > 0
	}
	writeJSON(w, 200, out)
}

func (s *Server) handleShareCreate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		HostID        string `json:"hostId"`
		Email         string `json:"email"`
		DurationHours int    `json:"durationHours"`
		Terminal      bool   `json:"terminal"`
		SFTP          string `json:"sftp"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	if !s.sharingEnabled() {
		writeErr(w, http.StatusBadRequest, sharingNotConfigured)
		return
	}
	req.Email = strings.TrimSpace(req.Email)
	addr, err := mail.ParseAddress(req.Email)
	if err != nil || addr.Name != "" || addr.Address != req.Email || strings.ContainsAny(req.Email, "\r\n<>,;") {
		writeErr(w, http.StatusBadRequest, "enter a valid guest email address")
		return
	}
	if req.DurationHours == 0 {
		req.DurationHours = defaultShareHrs
	}
	if req.DurationHours < 1 || req.DurationHours > maxShareHours {
		writeErr(w, http.StatusBadRequest, "duration must be between 1 hour and 7 days (168 hours)")
		return
	}
	if req.SFTP != "" && req.SFTP != "ro" && req.SFTP != "rw" {
		writeErr(w, http.StatusBadRequest, "sftp must be empty, ro or rw")
		return
	}
	if !req.Terminal && req.SFTP == "" {
		writeErr(w, http.StatusBadRequest, "choose terminal and/or SFTP access")
		return
	}
	if req.HostID == "" || req.HostID == "local" {
		writeErr(w, http.StatusBadRequest, "choose a saved host; the local machine cannot be shared")
		return
	}
	a := accountFrom(r)
	if _, ok := a.hostByID(req.HostID); !ok {
		writeErr(w, http.StatusNotFound, "host not found")
		return
	}

	// Deleting a share frees an active slot, so cap the invitation volume too.
	if !s.mailLim.allow("u:"+a.id, maxInvitesPerHour, time.Hour) ||
		!s.mailLim.allow("all", maxInvitesAllPerHour, time.Hour) {
		writeErr(w, http.StatusTooManyRequests, "too many invitations sent recently, try again later")
		return
	}

	// The token starts with the owner id so guest routes can find the owner.
	token := a.id + "." + randomToken(32)
	now := time.Now().UTC()
	sh := store.Share{
		Meta:       store.Meta{ID: store.NewID(), CreatedAt: now, UpdatedAt: now},
		HostID:     req.HostID,
		GuestEmail: req.Email,
		Terminal:   req.Terminal,
		SFTP:       req.SFTP,
		TokenHash:  sha256Hex(token),
		ExpiresAt:  now.Add(time.Duration(req.DurationHours) * time.Hour),
	}
	err = a.store.Update(func(v *store.Vault) error {
		active := 0
		for _, x := range v.Shares {
			if shareUsable(x, now) {
				active++
			}
		}
		if active >= maxActiveShares {
			return badRequest("too many active shares; revoke some first")
		}
		v.Shares = append(v.Shares, sh)
		return nil
	})
	if err != nil {
		writeError(w, err)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := s.live().Mailer.Send(ctx, inviteMail(sh, s.live().PublicURL+"/g/"+token)); err != nil {
		log.Printf("share invitation email failed: %v", err)
		_ = a.store.Update(func(v *store.Vault) error {
			for i := range v.Shares {
				if v.Shares[i].ID == sh.ID {
					v.Shares = append(v.Shares[:i:i], v.Shares[i+1:]...)
					return nil
				}
			}
			return nil
		})
		writeErr(w, http.StatusBadGateway, "could not send the invitation email")
		return
	}
	writeJSON(w, 201, shareView{
		ID: sh.ID, HostID: sh.HostID, GuestEmail: sh.GuestEmail, Terminal: sh.Terminal, SFTP: sh.SFTP,
		CreatedAt: sh.CreatedAt, ExpiresAt: sh.ExpiresAt, Status: "pending",
	})
}

// inviteMail holds the link and the expiry only: no host address, user name or
// credentials.
func inviteMail(sh store.Share, link string) Mail {
	exp := sh.ExpiresAt.UTC().Format("Mon, 02 Jan 2006 15:04 MST")
	var what []string
	if sh.Terminal {
		what = append(what, "a terminal")
	}
	switch sh.SFTP {
	case "ro":
		what = append(what, "read-only file access")
	case "rw":
		what = append(what, "file access (read and write)")
	}
	access := strings.Join(what, " and ")
	text := fmt.Sprintf("You have been invited to a temporary session with %s through Termiyou.\n\n"+
		"Open this link (it works once): %s\n\n"+
		"A verification code will be sent to this email address when you open the link.\n"+
		"The invitation expires on %s.\n", access, link, exp)
	htm := fmt.Sprintf("<p>You have been invited to a temporary session with %s through Termiyou.</p>"+
		"<p><a href=\"%s\">Open the invitation</a> (the link works once).</p>"+
		"<p>A verification code will be sent to this email address when you open the link.</p>"+
		"<p>The invitation expires on %s.</p>",
		html.EscapeString(access), html.EscapeString(link), html.EscapeString(exp))
	return Mail{To: sh.GuestEmail, Subject: "You have been invited to a Termiyou session", HTML: htm, Text: text}
}

func (s *Server) handleShareRevoke(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := accountFrom(r).revokeShare(id); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *account) revokeShare(id string) error {
	err := a.store.Update(func(v *store.Vault) error {
		for i := range v.Shares {
			if v.Shares[i].ID == id {
				if v.Shares[i].RevokedAt == nil {
					now := time.Now().UTC()
					v.Shares[i].RevokedAt = &now
					v.Shares[i].UpdatedAt = now
				}
				return nil
			}
		}
		return &httpError{http.StatusNotFound, "share not found"}
	})
	if err != nil {
		return err
	}
	a.closeShareLive(id)
	return nil
}

func (s *Server) handleShareDelete(w http.ResponseWriter, r *http.Request) {
	a := accountFrom(r)
	id := r.PathValue("id")
	if err := a.revokeShare(id); err != nil {
		writeError(w, err)
		return
	}
	err := a.store.Update(func(v *store.Vault) error {
		for i := range v.Shares {
			if v.Shares[i].ID == id {
				v.Shares = append(v.Shares[:i:i], v.Shares[i+1:]...)
				break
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
