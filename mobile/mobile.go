// Package mobile is the gomobile entry point for the Android and iOS apps.
// It only uses types gomobile can bind (string, error).
package mobile

import (
	"sync"

	"termiyou/embedded"
)

var (
	mu  sync.Mutex
	cur *embedded.Instance
)

// Start runs the embedded server with data stored in dataDir (the app's
// private storage) and returns the URL the web view must load. Calling Start
// again while running returns the same URL.
func Start(dataDir string) (string, error) {
	mu.Lock()
	defer mu.Unlock()
	if cur != nil {
		return cur.LaunchURL(), nil
	}
	in, err := embedded.Start(dataDir)
	if err != nil {
		return "", err
	}
	cur = in
	return in.LaunchURL(), nil
}

// Stop shuts the server down.
func Stop() {
	mu.Lock()
	defer mu.Unlock()
	if cur != nil {
		_ = cur.Close()
		cur = nil
	}
}
