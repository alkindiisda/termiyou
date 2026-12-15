// Package web exposes the browser UI files so that programs other than the
// server binary (the desktop and mobile apps) can embed them.
package web

import (
	"embed"
	"io/fs"
)

//go:embed index.html guest.html app.css manifest.webmanifest sw.js icons js vendor
var files embed.FS

// FS returns the UI files rooted at the web directory.
func FS() fs.FS { return files }
