package app

import (
	"net/http"
	"sort"
	"strings"
	"time"

	"termiyou/internal/store"
)

const maxCommandsPerPost = 200

type commandIn struct {
	Command string `json:"command"`
	HostID  string `json:"hostId"`
}

type commandsReq struct {
	commandIn
	Commands []commandIn `json:"commands"`
}

// addCommands merges commands into the list: duplicates bump Count and
// LastUsed, and the least recently used entries are dropped past the cap.
func addCommands(v *store.Vault, in []commandIn, now time.Time) {
	for _, c := range in {
		idx := -1
		for i := range v.Commands {
			if v.Commands[i].Command == c.Command {
				idx = i
				break
			}
		}
		if idx >= 0 {
			e := &v.Commands[idx]
			e.Count++
			e.LastUsed = now
			if c.HostID != "" {
				e.HostID = c.HostID
			}
			continue
		}
		v.Commands = append(v.Commands, store.CommandEntry{Command: c.Command, HostID: c.HostID, Count: 1, LastUsed: now})
	}
	if len(v.Commands) > store.MaxCommands {
		sort.SliceStable(v.Commands, func(i, j int) bool { return v.Commands[i].LastUsed.After(v.Commands[j].LastUsed) })
		v.Commands = v.Commands[:store.MaxCommands]
	}
}

func (s *Server) handleCommandsPost(w http.ResponseWriter, r *http.Request) {
	var req commandsReq
	if err := readJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	in := req.Commands
	if req.Command != "" {
		in = append(in, req.commandIn)
	}
	if len(in) == 0 {
		writeError(w, badRequest("no commands"))
		return
	}
	if len(in) > maxCommandsPerPost {
		writeError(w, badRequest("too many commands"))
		return
	}
	clean := make([]commandIn, 0, len(in))
	for _, c := range in {
		c.Command = strings.TrimSpace(c.Command)
		if c.Command == "" {
			writeError(w, badRequest("command is empty"))
			return
		}
		if len(c.Command) > store.MaxCommandLen {
			// Skip the oversized entry instead of failing the whole batch.
			if len(in) == 1 {
				writeError(w, badRequest("command too long"))
				return
			}
			continue
		}
		if len(c.HostID) > store.MaxWorkspaceStr {
			writeError(w, badRequest("hostId too long"))
			return
		}
		clean = append(clean, c)
	}
	var out []store.CommandEntry
	err := accountFrom(r).store.Update(func(v *store.Vault) error {
		addCommands(v, clean, time.Now().UTC())
		out = append([]store.CommandEntry{}, v.Commands...)
		return nil
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, out)
}
