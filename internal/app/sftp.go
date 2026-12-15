package app

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"termiyou/internal/store"
)

// vfs abstracts the local filesystem and a remote SFTP filesystem.
type vfs interface {
	ReadDir(p string) ([]os.FileInfo, error)
	Stat(p string) (os.FileInfo, error)
	Lstat(p string) (os.FileInfo, error)
	Open(p string) (io.ReadCloser, error)
	Create(p string) (io.WriteCloser, error)
	Mkdir(p string) error
	Remove(p string) error
	Rename(from, to string) error
	Chmod(p string, m os.FileMode) error
	Join(elem ...string) string
	Dir(p string) string
	Base(p string) string
	Abs(p string) string
	Sep() string
	Close() error
}

type localFS struct{}

func (localFS) ReadDir(p string) ([]os.FileInfo, error) {
	ents, err := os.ReadDir(p)
	if err != nil {
		return nil, err
	}
	out := make([]os.FileInfo, 0, len(ents))
	for _, e := range ents {
		if info, err := e.Info(); err == nil {
			out = append(out, info)
		}
	}
	return out, nil
}
func (localFS) Stat(p string) (os.FileInfo, error)   { return os.Stat(p) }
func (localFS) Lstat(p string) (os.FileInfo, error)  { return os.Lstat(p) }
func (localFS) Open(p string) (io.ReadCloser, error) { return os.Open(p) }
func (localFS) Create(p string) (io.WriteCloser, error) {
	return os.Create(p)
}
func (localFS) Mkdir(p string) error                { return os.Mkdir(p, 0o755) }
func (localFS) Remove(p string) error               { return os.Remove(p) }
func (localFS) Rename(a, b string) error            { return os.Rename(a, b) }
func (localFS) Chmod(p string, m os.FileMode) error { return os.Chmod(p, m) }
func (localFS) Join(e ...string) string             { return filepath.Join(e...) }
func (localFS) Dir(p string) string                 { return filepath.Dir(p) }
func (localFS) Base(p string) string                { return filepath.Base(p) }
func (localFS) Sep() string                         { return string(filepath.Separator) }
func (localFS) Close() error                        { return nil }
func (localFS) Abs(p string) string {
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return filepath.Clean(p)
}

type remoteFS struct {
	ssh *ssh.Client
	c   *sftp.Client
}

func (r *remoteFS) ReadDir(p string) ([]os.FileInfo, error) { return r.c.ReadDir(p) }
func (r *remoteFS) Stat(p string) (os.FileInfo, error)      { return r.c.Stat(p) }
func (r *remoteFS) Lstat(p string) (os.FileInfo, error)     { return r.c.Lstat(p) }
func (r *remoteFS) Open(p string) (io.ReadCloser, error)    { return r.c.Open(p) }
func (r *remoteFS) Create(p string) (io.WriteCloser, error) { return r.c.Create(p) }
func (r *remoteFS) Mkdir(p string) error                    { return r.c.Mkdir(p) }
func (r *remoteFS) Rename(a, b string) error                { return r.c.Rename(a, b) }
func (r *remoteFS) Chmod(p string, m os.FileMode) error     { return r.c.Chmod(p, m) }
func (r *remoteFS) Join(e ...string) string                 { return path.Join(e...) }
func (r *remoteFS) Dir(p string) string                     { return path.Dir(p) }
func (r *remoteFS) Base(p string) string                    { return path.Base(p) }
func (r *remoteFS) Sep() string                             { return "/" }
func (r *remoteFS) Abs(p string) string                     { return path.Clean("/" + p) }
func (r *remoteFS) Remove(p string) error {
	err := r.c.Remove(p)
	if err != nil {
		if st, serr := r.c.Lstat(p); serr == nil && st.IsDir() {
			return r.c.RemoveDirectory(p)
		}
	}
	return err
}
func (r *remoteFS) Close() error {
	r.c.Close()
	return r.ssh.Close()
}

type sftpSession struct {
	id    string
	label string
	fs    vfs
	home  string
	last  atomic.Int64
	// shareID is set for sessions opened by a guest; owner sessions leave it empty.
	shareID string
	// histID is the history entry of a guest session, finished on close.
	histID string
}

type sftpManager struct {
	mu sync.Mutex
	m  map[string]*sftpSession
	// onClose runs after a session is closed, for bookkeeping.
	onClose  func(*sftpSession)
	done     chan struct{}
	stopOnce sync.Once
}

func newSFTPManager() *sftpManager {
	m := &sftpManager{m: map[string]*sftpSession{}, done: make(chan struct{})}
	go m.reap()
	return m
}

func (m *sftpManager) reap() {
	t := time.NewTicker(5 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-m.done:
			return
		case <-t.C:
		}
		cutoff := time.Now().Add(-2 * time.Hour).Unix()
		m.mu.Lock()
		for id, s := range m.m {
			if s.last.Load() < cutoff {
				s.fs.Close()
				delete(m.m, id)
				m.closed(s)
			}
		}
		m.mu.Unlock()
	}
}

// stop ends the idle reaper and closes every session.
func (m *sftpManager) stop() {
	m.stopOnce.Do(func() { close(m.done) })
	m.closeWhere(func(*sftpSession) bool { return true })
}

func (m *sftpManager) add(s *sftpSession) {
	s.last.Store(time.Now().Unix())
	m.mu.Lock()
	m.m[s.id] = s
	m.mu.Unlock()
}

func (m *sftpManager) get(id string) (*sftpSession, error) {
	m.mu.Lock()
	s, ok := m.m[id]
	m.mu.Unlock()
	if !ok {
		return nil, &httpError{http.StatusGone, "SFTP session expired, reconnect"}
	}
	s.last.Store(time.Now().Unix())
	return s, nil
}

func (m *sftpManager) close(id string) {
	m.mu.Lock()
	s, ok := m.m[id]
	delete(m.m, id)
	m.mu.Unlock()
	if ok {
		s.fs.Close()
		m.closed(s)
	}
}

func (m *sftpManager) closed(s *sftpSession) {
	if m.onClose != nil {
		m.onClose(s)
	}
}

// closeShare closes every session a guest share opened.
func (m *sftpManager) closeShare(shareID string) {
	m.closeWhere(func(s *sftpSession) bool { return s.shareID == shareID })
}

// closeOrphans closes guest sessions whose share is no longer live.
func (m *sftpManager) closeOrphans(live map[string]bool) {
	m.closeWhere(func(s *sftpSession) bool { return s.shareID != "" && !live[s.shareID] })
}

func (m *sftpManager) closeWhere(match func(*sftpSession) bool) {
	var gone []*sftpSession
	m.mu.Lock()
	for id, s := range m.m {
		if match(s) {
			gone = append(gone, s)
			delete(m.m, id)
		}
	}
	m.mu.Unlock()
	for _, s := range gone {
		s.fs.Close()
		m.closed(s)
	}
}

func (m *sftpManager) shareCount(shareID string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, s := range m.m {
		if s.shareID == shareID {
			n++
		}
	}
	return n
}

type fileEntry struct {
	Name    string    `json:"name"`
	Path    string    `json:"path"`
	Size    int64     `json:"size"`
	Mode    string    `json:"mode"`
	Perm    uint32    `json:"perm"`
	ModTime time.Time `json:"modTime"`
	IsDir   bool      `json:"isDir"`
	IsLink  bool      `json:"isLink"`
}

func safeName(name string) (string, error) {
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))
	if name == "" || name == "." || name == ".." || name == "/" {
		return "", badRequest("invalid file name")
	}
	return name, nil
}

func (s *Server) handleSFTPOpen(w http.ResponseWriter, r *http.Request) {
	var req struct {
		HostID string `json:"hostId"`
		sshReq
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	sess := &sftpSession{id: store.NewID()}
	a := accountFrom(r)
	if req.HostID == "" || req.HostID == "local" {
		if !a.s.live().LocalSFTP {
			writeErr(w, http.StatusForbidden, localSFTPOffMsg)
			return
		}
		if !a.serverAccess() {
			writeErr(w, http.StatusForbidden, serverAccessMsg)
			return
		}
		sess.label = "Local"
		sess.fs = localFS{}
		sess.home, _ = os.UserHomeDir()
	} else {
		h, ok := a.hostByID(req.HostID)
		if !ok {
			writeErr(w, 404, "host not found")
			return
		}
		p := req.prompter()
		rs, err := a.openRemoteSFTP(h, p)
		if err != nil {
			writeSSHErr(w, p, err)
			return
		}
		sess = rs
	}
	a.sftp.add(sess)
	writeJSON(w, 200, map[string]string{"id": sess.id, "label": sess.label, "home": sess.home, "sep": sess.fs.Sep()})
}

// openRemoteSFTP connects to h and starts an SFTP session on it.
func (a *account) openRemoteSFTP(h store.Host, p Prompter) (*sftpSession, error) {
	client, err := a.dial(h, p)
	if err != nil {
		return nil, err
	}
	sc, err := sftp.NewClient(client)
	if err != nil {
		client.Close()
		return nil, errors.New("SFTP subsystem unavailable: " + err.Error())
	}
	sess := &sftpSession{id: store.NewID(), label: h.Label, fs: &remoteFS{ssh: client, c: sc}}
	if sess.home, err = sc.Getwd(); err != nil || sess.home == "" {
		sess.home = "/"
	}
	return sess, nil
}

func (s *Server) handleSFTPClose(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	_ = readJSON(r, &req)
	if _, err := s.sftpGet(r, req.ID); err == nil {
		accountFrom(r).sftp.close(req.ID)
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleSFTPList(w http.ResponseWriter, r *http.Request) {
	sess, err := s.sftpGet(r, r.URL.Query().Get("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	p := r.URL.Query().Get("path")
	if p == "" {
		p = sess.home
	}
	p = sess.fs.Abs(p)
	infos, err := sess.fs.ReadDir(p)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	entries := make([]fileEntry, 0, len(infos))
	for _, fi := range infos {
		full := sess.fs.Join(p, fi.Name())
		e := fileEntry{Name: fi.Name(), Path: full, Size: fi.Size(), Mode: fi.Mode().String(),
			Perm: uint32(fi.Mode().Perm()), ModTime: fi.ModTime(), IsDir: fi.IsDir()}
		if fi.Mode()&os.ModeSymlink != 0 {
			e.IsLink = true
			if st, err := sess.fs.Stat(full); err == nil {
				e.IsDir = st.IsDir()
			}
		}
		entries = append(entries, e)
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	parent := sess.fs.Dir(p)
	writeJSON(w, 200, map[string]any{"path": p, "parent": parent, "sep": sess.fs.Sep(), "entries": entries})
}

func (s *Server) handleSFTPDownload(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	sess, err := s.sftpGet(r, q.Get("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	p := q.Get("path")
	st, err := sess.fs.Stat(p)
	if err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	name := sess.fs.Base(p)
	if st.IsDir() {
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", contentDisposition(name+".zip"))
		zw := zip.NewWriter(w)
		_ = zipDir(sess.fs, p, name, zw, 0)
		_ = zw.Close()
		return
	}
	f, err := sess.fs.Open(p)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", contentDisposition(name))
	w.Header().Set("Content-Length", strconv.FormatInt(st.Size(), 10))
	_, _ = io.Copy(w, f)
}

func contentDisposition(name string) string {
	ascii := strings.Map(func(r rune) rune {
		if r < 32 || r > 126 || r == '"' || r == '\\' {
			return '_'
		}
		return r
	}, name)
	return fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, ascii, urlPathEscape(name))
}

func urlPathEscape(s string) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || strings.IndexByte("-_.~", c) >= 0 {
			sb.WriteByte(c)
		} else {
			fmt.Fprintf(&sb, "%%%02X", c)
		}
	}
	return sb.String()
}

func zipDir(fsys vfs, dir, prefix string, zw *zip.Writer, depth int) error {
	if depth > 32 {
		return nil
	}
	infos, err := fsys.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, fi := range infos {
		full := fsys.Join(dir, fi.Name())
		name := prefix + "/" + fi.Name()
		if fi.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if fi.IsDir() {
			if err := zipDir(fsys, full, name, zw, depth+1); err != nil {
				return err
			}
			continue
		}
		hdr, _ := zip.FileInfoHeader(fi)
		hdr.Name = name
		hdr.Method = zip.Deflate
		wr, err := zw.CreateHeader(hdr)
		if err != nil {
			return err
		}
		f, err := fsys.Open(full)
		if err != nil {
			continue
		}
		_, err = io.Copy(wr, f)
		f.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

const maxEditSize = 5 << 20

func (s *Server) handleSFTPRead(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	sess, err := s.sftpGet(r, q.Get("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	p := q.Get("path")
	st, err := sess.fs.Stat(p)
	if err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	if st.IsDir() || st.Size() > maxEditSize {
		writeErr(w, 400, "file is a directory or larger than 5 MB")
		return
	}
	f, err := sess.fs.Open(p)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxEditSize))
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]string{"path": p, "content": string(data)})
}

func (s *Server) handleSFTPWrite(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID      string `json:"id"`
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	sess, err := s.sftpGet(r, req.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	f, err := sess.fs.Create(req.Path)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	_, werr := io.WriteString(f, req.Content)
	cerr := f.Close()
	if werr != nil || cerr != nil {
		writeErr(w, 400, fmt.Sprint(errors.Join(werr, cerr)))
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleSFTPUpload(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	sess, err := s.sftpGet(r, q.Get("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	dir := q.Get("dir")
	mr, err := r.MultipartReader()
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	count := 0
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		if part.FileName() == "" {
			continue
		}
		name, err := safeName(part.FileName())
		if err != nil {
			writeError(w, err)
			return
		}
		f, err := sess.fs.Create(sess.fs.Join(dir, name))
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		_, err = io.Copy(f, part)
		f.Close()
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		sess.last.Store(time.Now().Unix())
		count++
	}
	writeJSON(w, 200, map[string]int{"uploaded": count})
}

func (s *Server) handleSFTPMkdir(w http.ResponseWriter, r *http.Request) {
	var req struct{ ID, Dir, Name string }
	if err := readJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	sess, err := s.sftpGet(r, req.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	name, err := safeName(req.Name)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := sess.fs.Mkdir(sess.fs.Join(req.Dir, name)); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleSFTPRename(w http.ResponseWriter, r *http.Request) {
	var req struct{ ID, Path, Name string }
	if err := readJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	sess, err := s.sftpGet(r, req.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	name, err := safeName(req.Name)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := sess.fs.Rename(req.Path, sess.fs.Join(sess.fs.Dir(req.Path), name)); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func removeAll(fsys vfs, p string, depth int) error {
	st, err := fsys.Lstat(p)
	if err != nil {
		return err
	}
	if st.IsDir() && depth < 64 {
		infos, err := fsys.ReadDir(p)
		if err != nil {
			return err
		}
		for _, fi := range infos {
			if err := removeAll(fsys, fsys.Join(p, fi.Name()), depth+1); err != nil {
				return err
			}
		}
	}
	return fsys.Remove(p)
}

func (s *Server) handleSFTPDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID    string   `json:"id"`
		Paths []string `json:"paths"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	sess, err := s.sftpGet(r, req.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	for _, p := range req.Paths {
		if p == "" || p == "/" || sess.fs.Dir(p) == p {
			writeErr(w, 400, "refusing to delete a filesystem root")
			return
		}
		if err := removeAll(sess.fs, p, 0); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleSFTPChmod(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID   string `json:"id"`
		Path string `json:"path"`
		Perm uint32 `json:"perm"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	sess, err := s.sftpGet(r, req.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := sess.fs.Chmod(req.Path, os.FileMode(req.Perm&0o7777)); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// ---- transfers between two sessions (local<->remote, remote<->remote) ----

type transferView struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Source     string     `json:"source"`
	Dest       string     `json:"dest"`
	Total      int64      `json:"total"`
	Done       int64      `json:"done"`
	Files      int64      `json:"files"`
	State      string     `json:"state"`
	Error      string     `json:"error,omitempty"`
	StartedAt  time.Time  `json:"startedAt"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
}

type transfer struct {
	ID, Name, Source, Dest, State, Error string
	StartedAt                            time.Time
	FinishedAt                           *time.Time

	total, done, files atomic.Int64
	mu                 sync.Mutex
	cancel             context.CancelFunc
}

type transferManager struct {
	mu   sync.Mutex
	list []*transfer
}

func (m *transferManager) Snapshot() []transferView {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]transferView, 0, len(m.list))
	for _, t := range m.list {
		t.mu.Lock()
		out = append(out, transferView{ID: t.ID, Name: t.Name, Source: t.Source, Dest: t.Dest,
			Total: t.total.Load(), Done: t.done.Load(), Files: t.files.Load(), State: t.State,
			Error: t.Error, StartedAt: t.StartedAt, FinishedAt: t.FinishedAt})
		t.mu.Unlock()
	}
	return out
}

func (m *transferManager) Cancel(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.list {
		if t.ID == id && t.cancel != nil {
			t.cancel()
		}
	}
}

func (m *transferManager) cancelAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.list {
		if t.cancel != nil {
			t.cancel()
		}
	}
}

func (m *transferManager) ClearFinished() {
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := m.list[:0]
	for _, t := range m.list {
		t.mu.Lock()
		running := t.State == "running"
		t.mu.Unlock()
		if running {
			kept = append(kept, t)
		}
	}
	m.list = kept
}

func (s *Server) handleSFTPTransfer(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SrcID  string   `json:"srcId"`
		Paths  []string `json:"paths"`
		DstID  string   `json:"dstId"`
		DstDir string   `json:"dstDir"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	src, err := s.sftpGet(r, req.SrcID)
	if err != nil {
		writeError(w, err)
		return
	}
	dst, err := s.sftpGet(r, req.DstID)
	if err != nil {
		writeError(w, err)
		return
	}
	if len(req.Paths) == 0 {
		writeErr(w, 400, "nothing to transfer")
		return
	}
	name := src.fs.Base(req.Paths[0])
	if len(req.Paths) > 1 {
		name = fmt.Sprintf("%s and %d more", name, len(req.Paths)-1)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t := &transfer{ID: store.NewID(), Name: name, Source: src.label, Dest: dst.label,
		State: "running", StartedAt: time.Now().UTC(), cancel: cancel}
	xfer := accountFrom(r).xfer
	xfer.mu.Lock()
	xfer.list = append(xfer.list, t)
	xfer.mu.Unlock()

	go func() {
		defer cancel()
		for _, p := range req.Paths {
			t.total.Add(measure(src.fs, p, 0))
		}
		var err error
		for _, p := range req.Paths {
			src.last.Store(time.Now().Unix())
			dst.last.Store(time.Now().Unix())
			if err = copyAny(ctx, t, src.fs, p, dst.fs, dst.fs.Join(req.DstDir, src.fs.Base(p)), 0); err != nil {
				break
			}
		}
		now := time.Now().UTC()
		t.mu.Lock()
		t.FinishedAt = &now
		switch {
		case ctx.Err() != nil && err != nil:
			t.State = "canceled"
		case err != nil:
			t.State, t.Error = "error", err.Error()
		default:
			t.State = "done"
		}
		t.mu.Unlock()
	}()
	writeJSON(w, 200, map[string]string{"id": t.ID})
}

func measure(fsys vfs, p string, depth int) int64 {
	st, err := fsys.Stat(p)
	if err != nil {
		return 0
	}
	if !st.IsDir() {
		return st.Size()
	}
	if depth > 32 {
		return 0
	}
	infos, err := fsys.ReadDir(p)
	if err != nil {
		return 0
	}
	var n int64
	for _, fi := range infos {
		if fi.Mode()&os.ModeSymlink != 0 {
			continue
		}
		n += measure(fsys, fsys.Join(p, fi.Name()), depth+1)
	}
	return n
}

type progressWriter struct {
	ctx context.Context
	w   io.Writer
	t   *transfer
}

func (p *progressWriter) Write(b []byte) (int, error) {
	if err := p.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := p.w.Write(b)
	p.t.done.Add(int64(n))
	return n, err
}

func copyAny(ctx context.Context, t *transfer, src vfs, sp string, dst vfs, dp string, depth int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	st, err := src.Stat(sp)
	if err != nil {
		return err
	}
	if st.IsDir() {
		if depth > 32 {
			return nil
		}
		if err := dst.Mkdir(dp); err != nil {
			if dst2, serr := dst.Stat(dp); serr != nil || !dst2.IsDir() {
				return err
			}
		}
		infos, err := src.ReadDir(sp)
		if err != nil {
			return err
		}
		for _, fi := range infos {
			if fi.Mode()&os.ModeSymlink != 0 {
				continue
			}
			if err := copyAny(ctx, t, src, src.Join(sp, fi.Name()), dst, dst.Join(dp, fi.Name()), depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	in, err := src.Open(sp)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := dst.Create(dp)
	if err != nil {
		return err
	}
	_, err = io.Copy(&progressWriter{ctx: ctx, w: out, t: t}, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		t.files.Add(1)
		_ = dst.Chmod(dp, st.Mode().Perm())
	}
	return err
}
