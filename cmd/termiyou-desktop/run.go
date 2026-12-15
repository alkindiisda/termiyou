package main

import "termiyou/embedded"

// run starts the embedded server, then blocks in the platform window until it
// is closed. show is implemented per platform in view_*.go.
func run(dataDir string) error {
	in, err := embedded.Start(dataDir)
	if err != nil {
		return err
	}
	defer in.Close()
	return show("Termiyou", in.LaunchURL(), dataDir)
}
