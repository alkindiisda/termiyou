// Command termiyou is a self-hosted, browser-based SSH client: hosts, groups,
// keychain, identities, snippets, port forwarding, SFTP and known hosts.
//
// Configuration comes from environment variables, optionally loaded from a
// .env file (see envfile.go and the README). Flags override both.
package main

import (
	"embed"
	"flag"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"termiyou/internal/app"
	"termiyou/internal/store"
)

//go:embed all:web
var webFS embed.FS

// version is set at release time with -ldflags "-X main.version=v1.2.3".
var version = "dev"

func main() {
	loadEnvFile()

	addrFlag := flag.String("addr", envOr("TERMIYOU_ADDR", "127.0.0.1:8000"), "listen address (env TERMIYOU_ADDR)")
	data := flag.String("data", envOr("TERMIYOU_DATA", "data"), "data directory (env TERMIYOU_DATA; a path ending in .json is the legacy single-user vault, its directory is the data directory)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		os.Stdout.WriteString("termiyou " + version + "\n")
		return
	}
	log.Printf("termiyou %s", version)
	addr := *addrFlag

	// A data path that ends in .json is the vault file of older versions: its
	// directory becomes the data root and the file is migrated into the first
	// account.
	dataRoot, legacyVault := *data, ""
	if strings.HasSuffix(strings.ToLower(*data), ".json") {
		dataRoot, legacyVault = filepath.Dir(*data), *data
	}

	storage := strings.ToLower(envOr("TERMIYOU_STORAGE", "file"))
	var provider store.Provider
	switch storage {
	case "s3":
		bucket := os.Getenv("TERMIYOU_S3_BUCKET")
		if bucket == "" {
			// Falling back to an empty file store would let the next visitor
			// become administrator, so refuse to start.
			log.Fatal("TERMIYOU_STORAGE=s3 needs TERMIYOU_S3_BUCKET")
		}
		region := envOr("TERMIYOU_S3_REGION", envOr("AWS_REGION", "us-east-1"))
		provider = &store.S3Provider{
			Base: store.S3Backend{
				Bucket:       bucket,
				Region:       region,
				Endpoint:     os.Getenv("TERMIYOU_S3_ENDPOINT"),
				PathStyle:    envBool("TERMIYOU_S3_PATH_STYLE"),
				AccessKey:    os.Getenv("AWS_ACCESS_KEY_ID"),
				SecretKey:    os.Getenv("AWS_SECRET_ACCESS_KEY"),
				SessionToken: os.Getenv("AWS_SESSION_TOKEN"),
			},
			Prefix:    envOr("TERMIYOU_S3_PREFIX", "termiyou/"),
			LegacyKey: os.Getenv("TERMIYOU_S3_KEY"),
		}
	case "file":
		p, err := store.NewFileProvider(dataRoot, legacyVault)
		if err != nil {
			log.Fatal(err)
		}
		provider = p
	default:
		log.Fatalf("TERMIYOU_STORAGE must be file or s3, got %q", storage)
	}

	// Recordings are written to local disk, one directory per account, named
	// by email. With S3 that directory is a cache: finished recordings are
	// uploaded to the bucket and fetched on demand from other instances.
	recRoot := os.Getenv("TERMIYOU_RECORDINGS")
	legacyRec := recRoot
	if legacyRec == "" {
		legacyRec = filepath.Join(dataRoot, "recordings")
	}
	recordingsDir := func(email string) string {
		switch {
		case recRoot != "":
			return filepath.Join(recRoot, email)
		case storage == "file":
			return filepath.Join(store.UserDir(dataRoot, email), "recordings")
		default:
			return filepath.Join(dataRoot, "recordings", email)
		}
	}

	static, err := fs.Sub(webFS, "web")
	if err != nil {
		log.Fatal(err)
	}

	cfg := app.Config{
		Provider:            provider,
		RecordingsDir:       recordingsDir,
		LegacyRecordingsDir: legacyRec,
		Password:            os.Getenv("TERMIYOU_PASSWORD"),
		SignupClosed:        strings.EqualFold(os.Getenv("TERMIYOU_SIGNUP"), "closed"),
		MaxUsers:            100,
		UserServerAccess:    envBool("TERMIYOU_USER_SERVER_ACCESS"),
		LocalSFTP:           envBool("TERMIYOU_LOCAL_PEERS"),
		AllowedHosts:        splitList(os.Getenv("TERMIYOU_ALLOWED_HOSTS")),
	}
	if v := strings.TrimSpace(os.Getenv("TERMIYOU_MAX_USERS")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			log.Fatalf("TERMIYOU_MAX_USERS must be a number: %v", err)
		}
		cfg.MaxUsers = n
	}
	if raw := os.Getenv("TERMIYOU_PUBLIC_URL"); strings.TrimSpace(raw) != "" {
		u, err := app.NormalizePublicURL(raw)
		if err != nil {
			log.Printf("guest sharing disabled: TERMIYOU_PUBLIC_URL: %v", err)
		} else {
			cfg.PublicURL = u
		}
	}
	if m := app.NewResendMailer(os.Getenv("RESEND_API_KEY"), os.Getenv("TERMIYOU_MAIL_FROM")); m != nil {
		cfg.Mailer = m
	}

	// Instances sharing one S3 bucket poll each other's changes. File storage
	// has nothing to sync.
	if storage == "s3" {
		cfg.SyncInterval = 15 * time.Second
		if v := strings.TrimSpace(os.Getenv("TERMIYOU_SYNC_INTERVAL")); v != "" {
			d, err := time.ParseDuration(v)
			if err != nil || d < 0 {
				log.Fatalf("TERMIYOU_SYNC_INTERVAL must be a duration such as 15s (0 disables): %q", v)
			}
			cfg.SyncInterval = d
		}
		if cfg.SyncInterval == 0 {
			log.Printf("sync with other instances is off (TERMIYOU_SYNC_INTERVAL=0); changes show up on login or when you press Reload")
		}
	}

	if cfg.LocalSFTP {
		log.Printf("Local SFTP is enabled (TERMIYOU_LOCAL_PEERS): accounts with server access can browse and change this server's files")
	}
	if !loopbackAddr(addr) {
		log.Printf("listening beyond loopback: every user signs in with an email and an encryption key%s",
			map[bool]string{true: ", plus the site password", false: ""}[cfg.Password != ""])
		log.Printf("use https (a reverse proxy) when exposing Termiyou to the internet")
		if !cfg.SignupClosed {
			log.Printf("sign-up is open: anyone who can reach this server can create an account (set TERMIYOU_SIGNUP=closed to close it)")
		}
	}
	if cfg.Mailer == nil {
		log.Printf("sign-up email verification and guest sharing are off: set RESEND_API_KEY and TERMIYOU_MAIL_FROM")
	}

	srv, err := app.New(cfg, static)
	if err != nil {
		log.Fatal(err)
	}

	if n := srv.UserCount(); n == 0 {
		log.Printf("Termiyou on http://%s  (storage: %s) - no accounts yet: the first account created becomes the administrator, so create it before sharing the address", addr, provider.Describe())
	} else {
		log.Printf("Termiyou on http://%s  (storage: %s, %d account(s), sign-up %s, user server access %t)",
			addr, provider.Describe(), n, map[bool]string{true: "closed", false: "open"}[cfg.SignupClosed], cfg.UserServerAccess)
	}
	hs := &http.Server{Addr: addr, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(hs.ListenAndServe())
}

func loopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil || host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// envOr returns the variable's value, or def when it is unset or empty.
func envOr(name, def string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return def
}

// envBool reads a boolean variable: 1, true, yes or on (any case) mean true.
func envBool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// splitList splits a comma separated list and drops empty items.
func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
