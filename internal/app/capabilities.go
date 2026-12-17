package app

import "strings"

// capabilities tells the UI which features this server can offer, so it can
// hide or explain the ones that are not set up. a is the signed-in account, or
// nil. Everyone gets the two flags; only administrators also get what is
// missing and where data is stored. It never contains a secret.
func (s *Server) capabilities(a *account) map[string]any {
	cfg := s.live()
	caps := map[string]any{
		"emailVerification": s.emailVerifyEnabled(),
		"guestSharing":      s.sharingEnabled(),
	}
	// The apps unlock with biometrics, so they do not offer passkeys.
	if cfg.AppSync != nil {
		caps["passkeys"] = false
	}
	// A device with no account yet may join a synced vault (see syncJoinActor).
	if cfg.AppSync != nil && s.index.Count() == 0 {
		caps["joinFresh"] = true
	}
	// On a synced app every account can add its own devices: the device
	// already holds the bucket settings that the code carries.
	if a != nil && cfg.AppSync != nil && s.syncSettings() != nil {
		caps["addDevice"] = true
	}
	if a == nil || !a.isAdmin() {
		return caps
	}
	missing := []string{}
	if cfg.Mailer == nil {
		missing = append(missing, "email")
	}
	if cfg.PublicURL == "" {
		missing = append(missing, "publicUrl")
	}
	if cfg.Password == "" {
		missing = append(missing, "sitePassword")
	}
	caps["missing"] = missing
	desc := cfg.Provider.Describe()
	kind := "file"
	if strings.HasPrefix(desc, "s3://") {
		kind = "s3"
	}
	caps["storage"] = map[string]string{"kind": kind, "description": desc}
	caps["syncAvailable"] = cfg.AppSync != nil
	target := ""
	if st := s.syncSettings(); st != nil {
		target = st.Provider().Describe()
	}
	caps["syncTarget"] = target
	return caps
}
