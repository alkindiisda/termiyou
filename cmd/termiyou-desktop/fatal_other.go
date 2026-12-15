//go:build !windows

package main

import "log"

func fatal(err error) { log.Fatal(err) }
