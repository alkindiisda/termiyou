package app

import (
	"net"
	"strconv"
	"testing"

	"termiyou/internal/store"
)

func TestHostStatusUpDown(t *testing.T) {
	e := newEnv(t)
	host, port, _ := net.SplitHostPort(e.addr)
	p, _ := strconv.Atoi(port)
	var up, down, jump store.Host
	e.do("POST", "/api/hosts", map[string]any{"label": "up", "address": host, "port": p, "username": "u"}, &up)
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	_, cp, _ := net.SplitHostPort(ln.Addr().String())
	ln.Close()
	cpn, _ := strconv.Atoi(cp)
	e.do("POST", "/api/hosts", map[string]any{"label": "down", "address": host, "port": cpn, "username": "u"}, &down)
	e.do("POST", "/api/hosts", map[string]any{"label": "jump", "address": host, "port": cpn, "username": "u", "jumpHostId": up.ID}, &jump)

	var res []hostStatus
	if c := e.do("POST", "/api/hoststatus", map[string]any{}, &res); c != 200 {
		t.Fatalf("status: %d", c)
	}
	got := map[string]hostStatus{}
	for _, r := range res {
		got[r.ID] = r
	}
	if r := got[up.ID]; r.Up == nil || !*r.Up {
		t.Errorf("up host: %+v", r)
	}
	if r := got[down.ID]; r.Up == nil || *r.Up || r.Error == "" {
		t.Errorf("down host: %+v", r)
	}
	if r := got[jump.ID]; r.Up != nil {
		t.Errorf("jump host should be unknown: %+v", r)
	}
	res = nil
	e.do("POST", "/api/hoststatus", map[string]any{"hostIds": []string{up.ID}}, &res)
	if len(res) != 1 || res[0].ID != up.ID {
		t.Errorf("filter: %+v", res)
	}
}

func TestParseStats(t *testing.T) {
	s := parseStats("up=3700.55\nload=0.50 1.25 2.00\ncpus=4\nmemtotal=1000\nmemavail=250\ndisktotal=2000\ndiskused=500\n")
	if s.Uptime != 3700 || s.Load1 != 0.5 || s.Load5 != 1.25 || s.Load15 != 2 || s.CPUs != 4 ||
		s.MemTotal != 1000*1024 || s.MemUsed != 750*1024 || s.DiskPct != 25 {
		t.Errorf("linux: %+v", s)
	}
	m := parseStats("up=\nload=\nuptimecmd=10:00  up 1 day, load averages: 1.10 1.20 1.30\ncpus=8\n")
	if m.Load1 != 1.1 || m.Load15 != 1.3 || m.CPUs != 8 || m.MemTotal != 0 || m.Uptime != 0 {
		t.Errorf("bsd: %+v", m)
	}
	if z := parseStats("garbage"); z != (hostStats{}) {
		t.Errorf("garbage: %+v", z)
	}
}

func TestHostStatsPrompts(t *testing.T) {
	e := newEnv(t)
	host, port, _ := net.SplitHostPort(e.addr)
	p, _ := strconv.Atoi(port)
	var h store.Host
	e.do("POST", "/api/hosts", map[string]any{"label": "t", "address": host, "port": p, "username": "u"}, &h)
	var r1 map[string]any
	if c := e.do("POST", "/api/hoststats", map[string]any{"hostId": h.ID}, &r1); c != 409 || r1["code"] != "hostkey" {
		t.Fatalf("expected hostkey 409, got %d %v", c, r1)
	}
	fp := r1["hostkey"].(map[string]any)["fingerprint"].(string)
	var st hostStats
	if c := e.do("POST", "/api/hoststats", map[string]any{"hostId": h.ID, "accept": []string{fp}, "password": "p"}, &st); c != 200 {
		t.Fatalf("stats: %d", c)
	}
}
