// Package embedded runs the Termiyou server inside the host application, so
// the desktop and mobile apps need no separate server. The server listens on
// the loopback interface only, and only the app's own web view can use it: it
// holds a random launch token that every request must present as a cookie.
package embedded

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"termiyou/internal/app"
	"termiyou/internal/store"
	"termiyou/web"
)

// Version is the app version shown in Settings. The desktop app sets it from
// its own build version; the mobile builds set it with
// -ldflags "-X termiyou/embedded.Version=v1.2.3".
var Version = "dev"

const (
	launchPath   = "/__launch"
	launchCookie = "termiyou_launch"
	portFile     = "port"
	syncFile     = "sync.json" // bucket settings, written with owner-only permissions
)

// Instance is a running embedded server.
type Instance struct {
	srv   *http.Server
	app   *app.Server
	ln    net.Listener
	token string
	once  sync.Once
	done  chan struct{}
}

// Start opens (or creates) the data directory and serves Termiyou on
// 127.0.0.1. The port chosen on the first run is saved and reused, because
// browser storage and passkeys are tied to the origin (including the port).
// If that port is busy a free one is used instead.
func Start(dataDir string) (*Instance, error) {
	if dataDir == "" {
		return nil, errors.New("data directory is required")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	local, err := store.NewFileProvider(dataDir, "")
	if err != nil {
		return nil, err
	}
	srv, err := newServer(dataDir, local)
	if err != nil {
		return nil, err
	}

	ln, err := listen(dataDir)
	if err != nil {
		return nil, err
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		ln.Close()
		return nil, err
	}
	in := &Instance{app: srv, ln: ln, token: hex.EncodeToString(raw[:]), done: make(chan struct{})}
	in.srv = &http.Server{
		Handler:           in.gate(srv.Handler()),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		_ = in.srv.Serve(ln)
		close(in.done)
	}()
	return in, nil
}

// newServer builds the app server. It starts on the bucket saved by an earlier
// run when there is one (the same layout as the server's TERMIYOU_STORAGE=s3),
// and on the local files otherwise. If the bucket cannot be reached at start,
// the app still opens on the local copy and shows the problem in the sync
// status, so it stays usable offline. The settings, which include the access
// keys, are never logged.
func newServer(dataDir string, local *store.FileProvider) (*app.Server, error) {
	file := store.NewSyncFile(filepath.Join(dataDir, syncFile))
	sw := store.NewSwitchProvider(local)
	as := &app.AppSync{Switch: sw, Local: local, File: file}
	cfg := func() app.Config {
		return app.Config{
			Provider: sw,
			RecordingsDir: func(email string) string {
				return filepath.Join(store.UserDir(dataDir, email), "recordings")
			},
			LegacyRecordingsDir: filepath.Join(dataDir, "recordings"),
			MaxUsers:            1, // a standalone app has one owner
			Version:             Version,
			AppSync:             as,
		}
	}
	settings, ok, err := file.Load()
	if err != nil {
		log.Printf("sync settings ignored: %v", err)
		as.StartupError = "The saved sync settings could not be read, using the local copy."
	} else if ok {
		sw.Set(settings.Provider())
		as.Initial = &settings
		srv, err := app.New(cfg(), web.FS())
		if err == nil {
			return srv, nil
		}
		log.Printf("sync: cannot open the bucket, using the local copy: %v", err)
		sw.Set(local)
		as.Initial = nil
		as.StartupError = "The bucket could not be reached at start, so the app opened the local copy. Restart the app when you are online to use sync again."
	}
	return app.New(cfg(), web.FS())
}

// listen prefers the port saved by an earlier run.
func listen(dataDir string) (net.Listener, error) {
	path := filepath.Join(dataDir, portFile)
	if b, err := os.ReadFile(path); err == nil {
		if p, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && p > 0 && p < 65536 {
			if ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p)); err == nil {
				return ln, nil
			}
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = os.WriteFile(path, []byte(strconv.Itoa(port)), 0o600)
	return ln, nil
}

// gate rejects every request that lacks the launch cookie. The app's web view
// obtains it by opening LaunchURL once, so other local programs and web pages
// cannot talk to the server even though it listens on a known loopback port.
func (in *Instance) gate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == launchPath {
			if subtle.ConstantTimeCompare([]byte(r.URL.Query().Get("t")), []byte(in.token)) != 1 {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			http.SetCookie(w, &http.Cookie{
				Name: launchCookie, Value: in.token, Path: "/",
				HttpOnly: true, SameSite: http.SameSiteStrictMode,
			})
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		c, err := r.Cookie(launchCookie)
		if err != nil || subtle.ConstantTimeCompare([]byte(c.Value), []byte(in.token)) != 1 {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// LaunchURL is the address the app's web view must open first. It sets the
// launch cookie and redirects to the UI.
func (in *Instance) LaunchURL() string {
	// The host name must be "localhost", not 127.0.0.1: WebAuthn (passkeys)
	// refuses IP addresses as the relying-party ID.
	_, port, _ := net.SplitHostPort(in.ln.Addr().String())
	return "http://localhost:" + port + launchPath + "?t=" + in.token
}

// Addr is the loopback address the server listens on.
func (in *Instance) Addr() string { return in.ln.Addr().String() }

// Close stops the server.
func (in *Instance) Close() error {
	var err error
	in.once.Do(func() {
		err = in.srv.Close()
		<-in.done
		in.app.Close()
	})
	return err
}
