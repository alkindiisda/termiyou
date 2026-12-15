package app

import (
	"context"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"termiyou/internal/store"
)

type hostStatus struct {
	ID    string `json:"id"`
	Up    *bool  `json:"up"` // nil when unknown (host is reached through a jump host)
	MS    int64  `json:"ms,omitempty"`
	Error string `json:"error,omitempty"`
}

// handleHostStatus checks plain TCP reachability of saved hosts. No SSH
// authentication is attempted.
func (s *Server) handleHostStatus(w http.ResponseWriter, r *http.Request) {
	var req struct {
		HostIDs []string `json:"hostIds"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	want := map[string]bool{}
	for _, id := range req.HostIDs {
		want[id] = true
	}
	var hosts []store.Host
	accountFrom(r).store.Read(func(v *store.Vault) {
		for _, h := range v.Hosts {
			if len(want) == 0 || want[h.ID] {
				hosts = append(hosts, store.Host{Meta: h.Meta, Address: h.Address, Port: h.Port, JumpHostID: h.JumpHostID})
			}
		}
	})
	out := make([]hostStatus, len(hosts))
	sem := make(chan struct{}, 16)
	var wg sync.WaitGroup
	for i, h := range hosts {
		out[i].ID = h.ID
		if h.JumpHostID != "" {
			out[i].Error = "via jump host"
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, h store.Host) {
			defer wg.Done()
			defer func() { <-sem }()
			out[i] = checkTCP(r.Context(), h)
		}(i, h)
	}
	wg.Wait()
	writeJSON(w, 200, out)
}

func checkTCP(ctx context.Context, h store.Host) hostStatus {
	st := hostStatus{ID: h.ID}
	port := h.Port
	if port == 0 {
		port = 22
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	start := time.Now()
	var d net.Dialer
	c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(h.Address, strconv.Itoa(port)))
	up := err == nil
	st.Up = &up
	if err != nil {
		if ctx.Err() != nil {
			st.Error = "timeout"
		} else {
			st.Error = "unreachable"
		}
		return st
	}
	c.Close()
	st.MS = time.Since(start).Milliseconds()
	return st
}

// statsScript is a fixed read-only POSIX script; missing sources are skipped.
const statsScript = `echo "up=$(cut -d' ' -f1 /proc/uptime 2>/dev/null)"
echo "load=$(cut -d' ' -f1-3 /proc/loadavg 2>/dev/null)"
echo "uptimecmd=$(uptime 2>/dev/null)"
echo "cpus=$(nproc 2>/dev/null || getconf _NPROCESSORS_ONLN 2>/dev/null)"
awk '/^MemTotal:/{print "memtotal="$2} /^MemAvailable:/{print "memavail="$2}' /proc/meminfo 2>/dev/null
df -P -k / 2>/dev/null | awk 'NR==2{print "disktotal="$2; print "diskused="$3}'
true`

type hostStats struct {
	Uptime    int64   `json:"uptime"` // seconds
	Load1     float64 `json:"load1"`
	Load5     float64 `json:"load5"`
	Load15    float64 `json:"load15"`
	CPUs      int     `json:"cpus"`
	MemUsed   int64   `json:"memUsed"` // bytes
	MemTotal  int64   `json:"memTotal"`
	DiskUsed  int64   `json:"diskUsed"`
	DiskTotal int64   `json:"diskTotal"`
	DiskPct   int     `json:"diskPct"`
}

func parseStats(out string) hostStats {
	var s hostStats
	kv := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			kv[k] = strings.TrimSpace(v)
		}
	}
	if f, err := strconv.ParseFloat(kv["up"], 64); err == nil {
		s.Uptime = int64(f)
	}
	loads := strings.Fields(kv["load"])
	if len(loads) < 3 {
		// BSD/macOS: "... load averages: 1.2 1.3 1.4" or "load average: 1.2, 1.3, 1.4"
		if _, after, ok := strings.Cut(kv["uptimecmd"], "load average"); ok {
			after = strings.TrimLeft(after, "s: ")
			loads = strings.Fields(strings.ReplaceAll(after, ",", " "))
		}
	}
	if len(loads) >= 3 {
		s.Load1, _ = strconv.ParseFloat(loads[0], 64)
		s.Load5, _ = strconv.ParseFloat(loads[1], 64)
		s.Load15, _ = strconv.ParseFloat(loads[2], 64)
	}
	s.CPUs, _ = strconv.Atoi(kv["cpus"])
	kb := func(k string) int64 { n, _ := strconv.ParseInt(kv[k], 10, 64); return n * 1024 }
	s.MemTotal = kb("memtotal")
	if s.MemTotal > 0 {
		s.MemUsed = s.MemTotal - kb("memavail")
		if s.MemUsed < 0 {
			s.MemUsed = 0
		}
	}
	s.DiskTotal, s.DiskUsed = kb("disktotal"), kb("diskused")
	if s.DiskTotal > 0 {
		s.DiskPct = int(s.DiskUsed * 100 / s.DiskTotal)
	}
	return s
}

// handleHostStats runs statsScript on a host and returns parsed figures.
func (s *Server) handleHostStats(w http.ResponseWriter, r *http.Request) {
	var req struct {
		HostID string `json:"hostId"`
		sshReq
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	out, _, ok := accountFrom(r).runCommand(ctx, req.HostID, statsScript, req.sshReq, w)
	if !ok {
		return
	}
	writeJSON(w, 200, parseStats(out))
}
