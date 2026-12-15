package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"termiyou/internal/store"
)

var ccovEnvVars = []string{
	"TERMIYOU_ADDR", "TERMIYOU_DATA", "TERMIYOU_STORAGE", "TERMIYOU_S3_BUCKET",
	"TERMIYOU_S3_REGION", "AWS_REGION", "TERMIYOU_S3_ENDPOINT", "TERMIYOU_S3_PATH_STYLE",
	"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "TERMIYOU_S3_PREFIX",
	"TERMIYOU_S3_KEY", "TERMIYOU_RECORDINGS", "TERMIYOU_PASSWORD", "TERMIYOU_SIGNUP",
	"TERMIYOU_USER_SERVER_ACCESS", "TERMIYOU_LOCAL_PEERS", "TERMIYOU_ALLOWED_HOSTS",
	"TERMIYOU_MAX_USERS", "TERMIYOU_PUBLIC_URL", "RESEND_API_KEY", "TERMIYOU_MAIL_FROM",
	"TERMIYOU_SYNC_INTERVAL", "TERMIYOU_ENV_FILE",
}

// ccovClean empties every variable setup reads and captures the log output.
func ccovClean(t *testing.T) *bytes.Buffer {
	t.Helper()
	for _, k := range ccovEnvVars {
		t.Setenv(k, "")
	}
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &buf
}

func ccovSetup(t *testing.T, args ...string) (*http.Server, error) {
	t.Helper()
	return setup(args, io.Discard)
}

func TestCCovSetupVersion(t *testing.T) {
	ccovClean(t)
	var out bytes.Buffer
	hs, err := setup([]string{"-version"}, &out)
	if err != nil || hs != nil {
		t.Fatalf("hs=%v err=%v", hs, err)
	}
	if got, want := out.String(), "termiyou "+version+"\n"; got != want {
		t.Fatalf("output %q, want %q", got, want)
	}
}

func TestCCovSetupFlagErrors(t *testing.T) {
	ccovClean(t)
	if _, err := ccovSetup(t, "-h"); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("-h err = %v", err)
	}
	_, err := ccovSetup(t, "-nosuchflag")
	var pe flagParseError
	if !errors.As(err, &pe) {
		t.Fatalf("bad flag err = %T %v", err, err)
	}
}

func TestCCovExitStatus(t *testing.T) {
	for _, c := range []struct {
		err      error
		code     int
		reported bool
	}{
		{flag.ErrHelp, 0, true},
		{flagParseError{errors.New("bad")}, 2, true},
		{errors.New("config"), 1, false},
	} {
		code, rep := exitStatus(c.err)
		if code != c.code || rep != c.reported {
			t.Errorf("exitStatus(%v) = %d,%v want %d,%v", c.err, code, rep, c.code, c.reported)
		}
	}
}

func TestCCovSetupFileStorage(t *testing.T) {
	logs := ccovClean(t)
	dir := t.TempDir()
	hs, err := ccovSetup(t, "-addr", "127.0.0.1:0", "-data", dir)
	if err != nil {
		t.Fatal(err)
	}
	if hs.Addr != "127.0.0.1:0" || hs.Handler == nil || hs.ReadHeaderTimeout == 0 {
		t.Fatalf("server = %+v", hs)
	}
	rec := httptest.NewRecorder()
	hs.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code >= 500 {
		t.Fatalf("GET / = %d", rec.Code)
	}
	if !strings.Contains(logs.String(), "no accounts yet") {
		t.Errorf("log lacks the empty-store notice: %s", logs)
	}
	if strings.Contains(logs.String(), "listening beyond loopback") {
		t.Errorf("loopback address must not warn: %s", logs)
	}
	if !strings.Contains(logs.String(), "sign-up email verification and guest sharing are off") {
		t.Errorf("log lacks the mailer notice: %s", logs)
	}
}

func TestCCovRecordingsDirFunc(t *testing.T) {
	root := filepath.Join("data")
	for _, c := range []struct {
		recRoot, storage, want string
	}{
		{"rec", "file", filepath.Join("rec", "a@b.co")},
		{"", "file", filepath.Join(store.UserDir(root, "a@b.co"), "recordings")},
		{"", "s3", filepath.Join(root, "recordings", "a@b.co")},
	} {
		if got := recordingsDirFunc(c.recRoot, c.storage, root)("a@b.co"); got != c.want {
			t.Errorf("recordingsDirFunc(%q,%q) = %q, want %q", c.recRoot, c.storage, got, c.want)
		}
	}
}

func TestCCovSetupExistingAccounts(t *testing.T) {
	logs := ccovClean(t)
	dir := t.TempDir()
	prov, err := store.NewFileProvider(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	ix, err := store.OpenIndex(context.Background(), prov.Index())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ix.Create("admin@example.com", store.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if _, err := ccovSetup(t, "-data", dir); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "1 account(s), sign-up open") {
		t.Errorf("log lacks the account summary:\n%s", logs)
	}
}

func TestCCovSetupEnvDefaults(t *testing.T) {
	logs := ccovClean(t)
	dir := t.TempDir()
	t.Setenv("TERMIYOU_ADDR", "0.0.0.0:9")
	t.Setenv("TERMIYOU_DATA", filepath.Join(dir, "vault.json")) // legacy single-user vault path
	t.Setenv("TERMIYOU_PASSWORD", "site-secret")
	t.Setenv("TERMIYOU_RECORDINGS", filepath.Join(dir, "rec"))
	t.Setenv("TERMIYOU_LOCAL_PEERS", "yes")
	t.Setenv("TERMIYOU_ALLOWED_HOSTS", "a.example, b.example")
	t.Setenv("TERMIYOU_MAX_USERS", " 7 ")
	t.Setenv("TERMIYOU_PUBLIC_URL", "https://termiyou.example.com")
	t.Setenv("RESEND_API_KEY", "re_test")
	t.Setenv("TERMIYOU_MAIL_FROM", "Termiyou <noreply@example.com>")
	hs, err := ccovSetup(t)
	if err != nil {
		t.Fatal(err)
	}
	if hs.Addr != "0.0.0.0:9" {
		t.Errorf("addr = %q", hs.Addr)
	}
	for _, want := range []string{
		"Local SFTP is enabled",
		"listening beyond loopback",
		", plus the site password",
		"use https",
		"sign-up is open",
	} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("log lacks %q:\n%s", want, logs)
		}
	}
	if strings.Contains(logs.String(), "sign-up email verification and guest sharing are off") {
		t.Errorf("mailer is configured, the off notice must not appear:\n%s", logs)
	}
}

func TestCCovSetupClosedSignup(t *testing.T) {
	logs := ccovClean(t)
	t.Setenv("TERMIYOU_SIGNUP", "CLOSED")
	if _, err := ccovSetup(t, "-addr", ":9", "-data", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logs.String(), "sign-up is open") {
		t.Errorf("closed sign-up must not warn:\n%s", logs)
	}
}

func TestCCovSetupBadPublicURL(t *testing.T) {
	logs := ccovClean(t)
	t.Setenv("TERMIYOU_PUBLIC_URL", "ftp://nope")
	if _, err := ccovSetup(t, "-data", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "guest sharing disabled") {
		t.Errorf("log lacks the guest sharing notice:\n%s", logs)
	}
}

func TestCCovSetupErrors(t *testing.T) {
	for name, c := range map[string]struct {
		env  map[string]string
		args []string
		want string
	}{
		"storage":      {map[string]string{"TERMIYOU_STORAGE": "tape"}, nil, `must be file or s3, got "tape"`},
		"s3 no bucket": {map[string]string{"TERMIYOU_STORAGE": "S3"}, nil, "needs TERMIYOU_S3_BUCKET"},
		"max users":    {map[string]string{"TERMIYOU_MAX_USERS": "many"}, nil, "TERMIYOU_MAX_USERS must be a number"},
	} {
		t.Run(name, func(t *testing.T) {
			ccovClean(t)
			for k, v := range c.env {
				t.Setenv(k, v)
			}
			args := c.args
			if args == nil {
				args = []string{"-data", t.TempDir()}
			}
			hs, err := ccovSetup(t, args...)
			if err == nil || hs != nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("hs=%v err=%v, want error containing %q", hs, err, c.want)
			}
		})
	}
}

func TestCCovSetupDataIsFile(t *testing.T) {
	ccovClean(t)
	// A regular file where the data directory should be cannot be created.
	f := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if hs, err := ccovSetup(t, "-data", filepath.Join(f, "sub")); err == nil {
		t.Fatalf("want an error, got server %v", hs)
	}
}

func TestCCovSetupS3(t *testing.T) {
	logs := ccovClean(t)
	// An S3 endpoint that fails every request: the server must still be
	// built or return an error, never hang or panic.
	s3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer s3.Close()
	t.Setenv("TERMIYOU_STORAGE", "s3")
	t.Setenv("TERMIYOU_S3_BUCKET", "bucket")
	t.Setenv("TERMIYOU_S3_ENDPOINT", s3.URL)
	t.Setenv("TERMIYOU_S3_PATH_STYLE", "true")
	t.Setenv("AWS_ACCESS_KEY_ID", "AKID")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "secret")
	t.Setenv("AWS_SESSION_TOKEN", "token")
	t.Setenv("TERMIYOU_S3_PREFIX", "ccov/")
	t.Setenv("TERMIYOU_S3_KEY", "legacy.json")
	t.Setenv("TERMIYOU_SYNC_INTERVAL", "0")
	data := t.TempDir()

	hs, err := ccovSetup(t, "-data", data)
	if err == nil && hs == nil {
		t.Fatal("nil server without error")
	}
	if err == nil && !strings.Contains(logs.String(), "sync with other instances is off") {
		t.Errorf("log lacks the sync off notice:\n%s", logs)
	}

	t.Setenv("TERMIYOU_SYNC_INTERVAL", "30s")
	if _, err := ccovSetup(t, "-data", data); err != nil && strings.Contains(err.Error(), "TERMIYOU_SYNC_INTERVAL") {
		t.Fatalf("valid interval rejected: %v", err)
	}
	for _, bad := range []string{"soon", "-5s"} {
		t.Setenv("TERMIYOU_SYNC_INTERVAL", bad)
		_, err := ccovSetup(t, "-data", data)
		if err == nil || !strings.Contains(err.Error(), "TERMIYOU_SYNC_INTERVAL must be a duration") {
			t.Errorf("interval %q: err = %v", bad, err)
		}
	}
}

func TestCCovLoadEnvFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "custom.env")
	body := "# comment\nCCOV_NEW=from-file\nexport CCOV_QUOTED=\"a b\"\nCCOV_KEEP=file-value\nnot a pair\n"
	if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"CCOV_NEW", "CCOV_QUOTED"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
	t.Setenv("CCOV_KEEP", "env-value")
	t.Setenv("TERMIYOU_ENV_FILE", file)
	loadEnvFile()
	if got := os.Getenv("CCOV_NEW"); got != "from-file" {
		t.Errorf("CCOV_NEW = %q", got)
	}
	if got := os.Getenv("CCOV_QUOTED"); got != "a b" {
		t.Errorf("CCOV_QUOTED = %q", got)
	}
	if got := os.Getenv("CCOV_KEEP"); got != "env-value" {
		t.Errorf("an existing variable was overwritten: %q", got)
	}
}

func TestCCovLoadEnvFileDefault(t *testing.T) {
	logs := ccovClean(t)
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	dir, dir2 := t.TempDir(), t.TempDir()
	t.Cleanup(func() { _ = os.Chdir(wd) }) // runs before the TempDir removals

	// No .env in the working directory: silently nothing.
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	loadEnvFile()
	if logs.Len() != 0 {
		t.Errorf("a missing default env file must be silent: %s", logs)
	}

	// A default .env is read.
	t.Setenv("CCOV_DEFAULT", "")
	os.Unsetenv("CCOV_DEFAULT")
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("CCOV_DEFAULT=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	loadEnvFile()
	if os.Getenv("CCOV_DEFAULT") != "1" {
		t.Errorf("CCOV_DEFAULT = %q", os.Getenv("CCOV_DEFAULT"))
	}

	// An unreadable default .env (a directory) is logged, not fatal.
	if err := os.Mkdir(filepath.Join(dir2, ".env"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir2); err != nil {
		t.Fatal(err)
	}
	loadEnvFile()
}

// TestCCovMainProcess runs main in a child process (the test binary itself)
// for the paths that end the process.
func TestCCovMainProcess(t *testing.T) {
	if os.Getenv("CCOV_RUN_MAIN") == "1" {
		args := []string{os.Args[0]}
		if a := os.Getenv("CCOV_MAIN_ARGS"); a != "" {
			args = append(args, strings.Fields(a)...)
		}
		os.Args = args
		main()
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Skip(err)
	}
	for name, c := range map[string]struct {
		args, env string
		code      int
		out       string
	}{
		"version":      {"-version", "", 0, "termiyou "},
		"help":         {"-h", "", 0, ""},
		"bad flag":     {"-bogus", "", 2, ""},
		"bad storage":  {"", "TERMIYOU_STORAGE=tape", 1, "must be file or s3"},
		"missing env":  {"", "TERMIYOU_ENV_FILE=" + filepath.Join(t.TempDir(), "absent.env"), 1, "env file"},
		"listen error": {"-addr 256.256.256.256:99999", "", 1, ""},
	} {
		t.Run(name, func(t *testing.T) {
			cmd := exec.Command(exe, "-test.run=^TestCCovMainProcess$")
			cmd.Env = append(os.Environ(), "CCOV_RUN_MAIN=1", "CCOV_MAIN_ARGS="+c.args,
				"TERMIYOU_DATA="+t.TempDir())
			if c.env != "" {
				cmd.Env = append(cmd.Env, c.env)
			}
			out, err := cmd.CombinedOutput()
			code := 0
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				code = ee.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			if code != c.code {
				t.Fatalf("exit code %d, want %d; output:\n%s", code, c.code, out)
			}
			if !strings.Contains(string(out), c.out) {
				t.Errorf("output lacks %q:\n%s", c.out, out)
			}
		})
	}
}
