package app

import "testing"

func TestInfoReportsVersion(t *testing.T) {
	for _, tc := range []struct{ set, want string }{{"v1.2.3", "v1.2.3"}, {"  ", "dev"}, {"", "dev"}} {
		e := newTestServer(t, func(c *Config) { c.Version = tc.set })
		c := e.signup(adminName, unlockKey)
		var info map[string]any
		if code := e.doAs(c, "GET", "/api/info", nil, &info); code != 200 || info["version"] != tc.want {
			t.Fatalf("version %q: %d %v", tc.set, code, info["version"])
		}
	}
}
