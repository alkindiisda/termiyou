package app

import "testing"

func TestLocalSFTPDisabled(t *testing.T) {
	e := newTestServer(t, func(c *Config) { c.LocalSFTP = false })
	c, _ := e.signupCode("admin", unlockKey)
	code, body := bcall(t, c, "POST", e.ts.URL+"/api/sftp/open", map[string]any{"hostId": "local"})
	if code != 403 {
		t.Fatalf("local sftp must be off by default: %d %v", code, body)
	}
	if _, info := bcall(t, c, "GET", e.ts.URL+"/api/info", nil); info["user"].(map[string]any)["localSftp"] != false {
		t.Fatalf("user view must report localSftp=false: %v", info["user"])
	}

	on := newTestServer(t, nil) // test default enables it
	c, _ = on.signupCode("admin", unlockKey)
	if _, info := bcall(t, c, "GET", on.ts.URL+"/api/info", nil); info["user"].(map[string]any)["localSftp"] != true {
		t.Fatalf("admin with LocalSFTP must see localSftp=true: %v", info["user"])
	}
	if code, body := bcall(t, c, "POST", on.ts.URL+"/api/sftp/open", map[string]any{"hostId": "local"}); code != 200 {
		t.Fatalf("local sftp enabled: %d %v", code, body)
	}
}
