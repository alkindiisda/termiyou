//go:build windows

package main

import (
	"errors"
	"path/filepath"
	"syscall"
	"unsafe"

	webview2 "github.com/jchv/go-webview2"
)

var (
	user32        = syscall.NewLazyDLL("user32.dll")
	kernel32      = syscall.NewLazyDLL("kernel32.dll")
	pLoadImage    = user32.NewProc("LoadImageW")
	pSendMessage  = user32.NewProc("SendMessageW")
	pGetMetrics   = user32.NewProc("GetSystemMetrics")
	pModuleHandle = kernel32.NewProc("GetModuleHandleW")
)

const (
	iconResourceID = 1 // icon group in rsrc_windows_*.syso (see tools/genwinres)
	imageIcon      = 1
	wmSetIcon      = 0x0080
	iconSmall      = 0
	iconBig        = 1
	smCxIcon       = 11
	smCxSmIcon     = 49
)

// setWindowIcon sets the title bar and taskbar icons from the embedded
// resource, at the sizes Windows asks for on this display.
func setWindowIcon(hwnd uintptr) {
	hinst, _, _ := pModuleHandle.Call(0)
	load := func(metric uintptr) uintptr {
		size, _, _ := pGetMetrics.Call(metric)
		h, _, _ := pLoadImage.Call(hinst, iconResourceID, imageIcon, size, size, 0)
		return h
	}
	if big := load(smCxIcon); big != 0 {
		pSendMessage.Call(hwnd, wmSetIcon, iconBig, big)
	}
	if small := load(smCxSmIcon); small != 0 {
		pSendMessage.Call(hwnd, wmSetIcon, iconSmall, small)
	}
}

// show uses Microsoft Edge WebView2, which ships with Windows 10/11. No cgo.
func show(title, url, dataDir string) error {
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		AutoFocus: true,
		WindowOptions: webview2.WindowOptions{
			Title: title, Width: 1280, Height: 800, Center: true, IconId: iconResourceID,
		},
	})
	if w == nil {
		return errors.New("WebView2 runtime not found: install it from https://developer.microsoft.com/microsoft-edge/webview2/")
	}
	defer w.Destroy()
	hwnd := uintptr(unsafe.Pointer(w.Window()))
	setWindowIcon(hwnd)
	if err := bindBio(w.Dispatch, w.Eval, w.Bind, &bioVault{dir: filepath.Join(dataDir, "bio"), hwnd: hwnd}); err != nil {
		return err
	}
	w.Navigate(url)
	w.Run()
	return nil
}
