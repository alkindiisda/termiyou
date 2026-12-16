// Command termiyou-desktop is the standalone desktop app for Windows, macOS
// and Linux: it runs the Termiyou server inside the process and shows it in
// the operating system's web view. There is no separate server to run.
package main

import (
	"flag"
	"os"
	"path/filepath"

	"termiyou/embedded"
)

var version = "dev"

func main() {
	embedded.Version = version
	data := flag.String("data", "", "data directory (default: Termiyou in the user config directory)")
	flag.Parse()

	dir := *data
	if dir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			fatal(err)
		}
		dir = filepath.Join(base, "Termiyou")
	}
	if err := run(dir); err != nil {
		fatal(err)
	}
}
