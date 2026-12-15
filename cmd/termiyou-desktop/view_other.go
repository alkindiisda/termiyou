//go:build !windows

package main

import (
	"errors"

	webview "github.com/webview/webview_go"
)

// show uses WKWebView on macOS and WebKitGTK on Linux (needs cgo; on Linux
// install the GTK 3 and WebKitGTK development packages, see the README).
func show(title, url, _ string) error {
	w := webview.New(false)
	if w == nil {
		return errors.New("could not create a web view")
	}
	defer w.Destroy()
	w.SetTitle(title)
	w.SetSize(1280, 800, webview.HintNone)
	if err := bindFiles(w.Bind, newFileSink()); err != nil {
		return err
	}
	w.Navigate(url)
	w.Run()
	return nil
}
