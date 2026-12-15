package main

import (
	"bufio"
	"log"
	"os"
	"strings"
)

// loadEnvFile reads KEY=VALUE lines from the file named by TERMIYOU_ENV_FILE
// (default ".env" in the working directory) into the process environment.
// Variables that are already set are never overwritten, so the real
// environment wins over the file. A missing default file is not an error, but
// an unreadable explicit TERMIYOU_ENV_FILE is fatal.
func loadEnvFile() {
	path, explicit := os.Getenv("TERMIYOU_ENV_FILE"), true
	if path == "" {
		path, explicit = ".env", false
	}
	f, err := os.Open(path)
	if err != nil {
		if explicit {
			// The operator named this file, so starting without its
			// contents could leave the password and sign-up unset.
			log.Fatalf("env file %s: %v", path, err)
		}
		if !os.IsNotExist(err) {
			log.Printf("env file %s: %v", path, err)
		}
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		k, v, ok := parseEnvLine(sc.Text())
		if !ok {
			continue
		}
		if _, set := os.LookupEnv(k); !set {
			_ = os.Setenv(k, v)
		}
	}
	if err := sc.Err(); err != nil {
		if explicit {
			log.Fatalf("env file %s: %v", path, err)
		}
		log.Printf("env file %s: %v", path, err)
	}
}

// parseEnvLine parses one line of an env file. It ignores blank lines and
// comments, and accepts leading spaces, an "export " prefix and values in
// single or double quotes. In unquoted values " #" starts a comment.
func parseEnvLine(line string) (key, val string, ok bool) {
	line = strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
	if line == "" || strings.HasPrefix(line, "#") {
		return "", "", false
	}
	if rest, found := strings.CutPrefix(line, "export "); found {
		line = strings.TrimSpace(rest)
	}
	k, v, found := strings.Cut(line, "=")
	k = strings.TrimSpace(k)
	if !found || k == "" || strings.ContainsAny(k, " \t") {
		return "", "", false
	}
	v = strings.TrimSpace(v)
	if len(v) > 0 && (v[0] == '"' || v[0] == '\'') {
		if end := strings.IndexByte(v[1:], v[0]); end >= 0 {
			return k, v[1 : 1+end], true
		}
	}
	if i := strings.Index(v, " #"); i >= 0 {
		v = strings.TrimSpace(v[:i])
	}
	return k, v, true
}
