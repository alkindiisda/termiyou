//go:build windows

package main

import (
	"os"
	"syscall"
	"unsafe"
)

// fatal shows the error in a message box, because the app is built without a
// console window, then exits.
func fatal(err error) {
	title, _ := syscall.UTF16PtrFromString("Termiyou")
	text, _ := syscall.UTF16PtrFromString("Termiyou could not start:\n\n" + err.Error())
	const mbOK, mbIconError = 0x0, 0x10
	user32.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(title)), mbOK|mbIconError)
	os.Exit(1)
}
