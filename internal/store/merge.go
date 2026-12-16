package store

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"
)

// CloneVault returns a deep copy of v (nil gives a new default vault).
func CloneVault(v *Vault) *Vault {
	if v == nil {
		return NewVault()
	}
	data, err := json.Marshal(v)
	if err != nil {
		return NewVault()
	}
	c := &Vault{}
	if err := json.Unmarshal(data, c); err != nil {
		return NewVault()
	}
	c.normalize()
	return c
}

// Merge combines the vault of this device (local) with the vault found in
// shared storage (remote) and returns the result. Neither input is changed.
//
// Nothing is ever deleted. Entries with the same id are resolved by the newer
// UpdatedAt (local wins a tie). Entries with different ids that describe the
// same thing are treated as one, and references to the dropped id are
// rewritten:
//
//   - hosts: address, port and user name
//   - SSH keys: fingerprint
//   - identities, snippets, groups, port forwards: label
//   - shares: token hash
//   - known hosts: host and fingerprint. A host with a different key of the
//     same type on each side keeps both entries, flagged Conflict.
//   - history: id; entries are combined and ordered by start time
//   - command history: command and host; the higher count and the later
//     last-used time win
//
// Settings and the workspace (open tabs, SFTP panes) come from remote, so a
// device that joins does not overwrite the saved workspace of the others. The
// local workspace is used only when remote has none.
// Merging the result with the same remote again changes nothing.
func Merge(local, remote *Vault) *Vault {
	if remote == nil {
		return CloneVault(local)
	}
	if local == nil {
		return CloneVault(remote)
	}
	l, r := CloneVault(local), CloneVault(remote)
	out := l
	remap := map[string]string{}

	out.Keys = mergeList(l.Keys, r.Keys, func(k *Key) string { return lowerKey(k.Fingerprint) }, remap)
	out.Identities = mergeList(l.Identities, r.Identities, func(i *Identity) string { return lowerKey(i.Label) }, remap)
	out.Snippets = mergeList(l.Snippets, r.Snippets, func(s *Snippet) string { return lowerKey(s.Label) }, remap)
	out.Groups = mergeList(l.Groups, r.Groups, func(g *Group) string { return lowerKey(g.Label) }, remap)
	out.Hosts = mergeList(l.Hosts, r.Hosts, hostKey, remap)
	out.Forwards = mergeList(l.Forwards, r.Forwards, func(f *Forward) string { return lowerKey(f.Label) }, remap)
	out.Shares = mergeList(l.Shares, r.Shares, func(s *Share) string { return strings.TrimSpace(s.TokenHash) }, remap)
	out.KnownHosts = mergeList(l.KnownHosts, r.KnownHosts, func(k *KnownHost) string {
		if k.Host == "" || k.Fingerprint == "" {
			return ""
		}
		return k.Host + "|" + k.Fingerprint
	}, remap)
	flagKnownHostConflicts(out.KnownHosts)
	out.History = mergeList(l.History, r.History, func(*HistoryEntry) string { return "" }, remap)
	sort.SliceStable(out.History, func(i, j int) bool { return out.History[i].StartedAt.Before(out.History[j].StartedAt) })

	out.Commands = mergeCommands(l.Commands, r.Commands, remap)
	out.Friends = mergeFriends(l.Friends, r.Friends)
	if out.FriendAdmin == nil {
		out.FriendAdmin = r.FriendAdmin
	}
	out.Settings = r.Settings
	if len(r.Workspace.Tabs) > 0 || len(r.Workspace.SFTP) > 0 {
		out.Workspace = r.Workspace
	}
	if r.Version > out.Version {
		out.Version = r.Version
	}
	applyRemap(out, remap)
	out.normalize()
	return out
}

func lowerKey(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

func hostKey(h *Host) string {
	addr := lowerKey(h.Address)
	if addr == "" {
		return ""
	}
	port := h.Port
	if port == 0 {
		port = 22
	}
	return addr + "|" + strconv.Itoa(port) + "|" + strings.TrimSpace(h.Username)
}

// mergeList adds the remote items to a copy of local. key returns the natural
// key of an item ("" means id only). When a remote item matches a local one
// by id or key, the one edited last wins and keeps the local id; the remote id
// is recorded in remap so references can follow.
func mergeList[T any, P interface {
	*T
	M() *Meta
}](local, remote []T, key func(P) string, remap map[string]string) []T {
	out := append([]T(nil), local...)
	byID := make(map[string]int, len(out))
	byKey := map[string]int{}
	for i := range out {
		p := P(&out[i])
		byID[p.M().ID] = i
		if k := key(p); k != "" {
			if _, dup := byKey[k]; !dup {
				byKey[k] = i
			}
		}
	}
	for i := range remote {
		item := remote[i]
		rp := P(&item)
		idx, found := byID[rp.M().ID]
		if !found {
			if k := key(rp); k != "" {
				idx, found = byKey[k]
			}
		}
		if !found {
			out = append(out, item)
			idx = len(out) - 1
			byID[rp.M().ID] = idx
			if k := key(rp); k != "" {
				if _, dup := byKey[k]; !dup {
					byKey[k] = idx
				}
			}
			continue
		}
		cur := P(&out[idx])
		if rp.M().ID != cur.M().ID {
			remap[rp.M().ID] = cur.M().ID
		}
		if rp.M().UpdatedAt.After(cur.M().UpdatedAt) {
			id, created := cur.M().ID, cur.M().CreatedAt
			out[idx] = item
			np := P(&out[idx])
			np.M().ID = id
			if !created.IsZero() && (np.M().CreatedAt.IsZero() || created.Before(np.M().CreatedAt)) {
				np.M().CreatedAt = created
			}
		}
	}
	return out
}

// flagKnownHostConflicts marks every entry whose host has another entry with
// the same key type but a different fingerprint.
func flagKnownHostConflicts(list []KnownHost) {
	seen := map[string]string{} // host|type -> first fingerprint
	bad := map[string]bool{}
	for _, k := range list {
		g := k.Host + "|" + k.KeyType
		if fp, ok := seen[g]; !ok {
			seen[g] = k.Fingerprint
		} else if fp != k.Fingerprint {
			bad[g] = true
		}
	}
	for i := range list {
		list[i].Conflict = bad[list[i].Host+"|"+list[i].KeyType]
	}
}

func mergeCommands(local, remote []CommandEntry, remap map[string]string) []CommandEntry {
	type ck struct{ cmd, host string }
	out := append([]CommandEntry(nil), local...)
	idx := make(map[ck]int, len(out))
	for i, c := range out {
		idx[ck{c.Command, c.HostID}] = i
	}
	for _, c := range remote {
		if to, ok := remap[c.HostID]; ok {
			c.HostID = to
		}
		i, ok := idx[ck{c.Command, c.HostID}]
		if !ok {
			idx[ck{c.Command, c.HostID}] = len(out)
			out = append(out, c)
			continue
		}
		if c.Count > out[i].Count {
			out[i].Count = c.Count
		}
		if c.LastUsed.After(out[i].LastUsed) {
			out[i].LastUsed = c.LastUsed
		}
	}
	if len(out) > MaxCommands {
		sort.SliceStable(out, func(i, j int) bool { return out[i].LastUsed.After(out[j].LastUsed) })
		out = out[:MaxCommands]
	}
	return out
}

// applyRemap rewrites references to ids that were merged into another entry.
func applyRemap(v *Vault, remap map[string]string) {
	if len(remap) == 0 {
		return
	}
	fix := func(id *string) {
		if to, ok := remap[*id]; ok {
			*id = to
		}
	}
	for i := range v.Hosts {
		h := &v.Hosts[i]
		fix(&h.KeyID)
		fix(&h.IdentityID)
		fix(&h.GroupID)
		fix(&h.JumpHostID)
		fix(&h.StartupSnippetID)
	}
	for i := range v.Groups {
		g := &v.Groups[i]
		fix(&g.ParentID)
		fix(&g.KeyID)
		fix(&g.IdentityID)
	}
	for i := range v.Identities {
		fix(&v.Identities[i].KeyID)
	}
	for i := range v.Forwards {
		fix(&v.Forwards[i].HostID)
	}
	for i := range v.Shares {
		fix(&v.Shares[i].HostID)
	}
	for i := range v.History {
		fix(&v.History[i].HostID)
	}
	for i := range v.Commands {
		fix(&v.Commands[i].HostID)
	}
}
