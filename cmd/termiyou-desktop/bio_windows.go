//go:build windows

package main

// Windows Hello unlock for the desktop app.
//
// The encryption key is sealed with DPAPI (CryptProtectData), so only this
// Windows user on this machine can unseal it, and stored under
// <data>\bio\<sha256(email)>.bin. Unsealing (and saving) first asks Windows
// Hello (face, fingerprint or PIN) through the UserConsentVerifier WinRT API,
// called with the desktop-interop interface so the prompt belongs to our
// window. DPAPI is not tied to Hello: another program running as the same user
// could unseal the file. The Hello prompt guards use through this app.
//
// The page reaches this through one bound function, termiyouNative(id, op,
// email, key). It returns at once and answers later by calling
// window.__termiyouNativeDone(id, ok, value), the same protocol the Android
// app uses (web/js/native.js).

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	combase                  = windows.NewLazySystemDLL("combase.dll")
	pRoInitialize            = combase.NewProc("RoInitialize")
	pRoUninitialize          = combase.NewProc("RoUninitialize")
	pRoGetActivationFactory  = combase.NewProc("RoGetActivationFactory")
	pWindowsCreateString     = combase.NewProc("WindowsCreateString")
	pWindowsDeleteString     = combase.NewProc("WindowsDeleteString")
	iidUserConsentInterop    = windows.GUID{Data1: 0x39E050C3, Data2: 0x4E74, Data3: 0x441A, Data4: [8]byte{0x8D, 0xC0, 0xB8, 0x11, 0x04, 0xDF, 0x94, 0x9C}}
	iidAsyncOpConsentResult  = windows.GUID{Data1: 0xfd596ffd, Data2: 0x2318, Data3: 0x558f, Data4: [8]byte{0x9d, 0xbe, 0xd2, 0x1d, 0xf4, 0x37, 0x64, 0xa5}} // IAsyncOperation<UserConsentVerificationResult>
	iidAsyncInfo             = windows.GUID{Data1: 0x00000036, Data2: 0x0000, Data3: 0x0000, Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	bioEntropy               = []byte("termiyou-bio-v1")
	errBioCancelled          = errors.New("Cancelled")
	userConsentVerifierClass = "Windows.Security.Credentials.UI.UserConsentVerifier"
)

const roInitMultithreaded = 1

// UserConsentVerificationResult values.
var consentErrors = map[int32]string{
	1: "Windows Hello is not available on this device",
	2: "Windows Hello is not set up. Set it up in Settings, Accounts, Sign-in options.",
	3: "Windows Hello is turned off by policy",
	4: "Windows Hello is busy. Try again.",
	5: "Too many attempts. Try again later.",
	6: "Cancelled",
}

type bioVault struct {
	dir  string
	hwnd uintptr
}

func (b *bioVault) path(email string) string {
	h := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(email))))
	return filepath.Join(b.dir, hex.EncodeToString(h[:])+".bin")
}

func (b *bioVault) has(email string) bool {
	_, err := os.Stat(b.path(email))
	return err == nil
}

func (b *bioVault) remove(email string) error {
	err := os.Remove(b.path(email))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func (b *bioVault) save(email, key string) error {
	if key == "" {
		return errors.New("no key")
	}
	if err := b.verify("Enable Windows Hello unlock for Termiyou"); err != nil {
		return err
	}
	sealed, err := dpapi(true, []byte(key))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(b.dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(b.path(email), sealed, 0o600)
}

func (b *bioVault) unlock(email string) (string, error) {
	sealed, err := os.ReadFile(b.path(email))
	if err != nil {
		return "", errors.New("No saved key")
	}
	if err := b.verify("Unlock Termiyou"); err != nil {
		return "", err
	}
	plain, err := dpapi(false, sealed)
	if err != nil {
		_ = b.remove(email)
		return "", errors.New("The saved key could not be read and was removed")
	}
	return string(plain), nil
}

// available reports whether the UserConsentVerifier interop factory exists.
// Whether Hello is actually set up is only known when the prompt runs.
func (b *bioVault) available() bool {
	ok := false
	_ = withWinRT(func() error {
		f, err := consentFactory()
		if err == nil {
			comRelease(f)
			ok = true
		}
		return nil
	})
	return ok
}

// verify shows the Windows Hello prompt owned by the app window and waits for
// the answer.
func (b *bioVault) verify(message string) error {
	return withWinRT(func() error {
		f, err := consentFactory()
		if err != nil {
			return errors.New("Windows Hello is not available on this device")
		}
		defer comRelease(f)

		msg, err := newHString(message)
		if err != nil {
			return err
		}
		defer pWindowsDeleteString.Call(msg)

		// IUserConsentVerifierInterop vtable: IUnknown (3), IInspectable (3),
		// then RequestVerificationForWindowAsync at index 6.
		var op uintptr
		if hr := comCall(f, 6, b.hwnd, msg, uintptr(unsafe.Pointer(&iidAsyncOpConsentResult)), uintptr(unsafe.Pointer(&op))); hr != 0 || op == 0 {
			return hresultErr("Windows Hello request failed", hr)
		}
		defer comRelease(op)

		// Poll IAsyncInfo.Status (index 7) instead of implementing a
		// completion delegate. 0 Started, 1 Completed, 2 Canceled, 3 Error.
		var info uintptr
		if hr := comCall(op, 0, uintptr(unsafe.Pointer(&iidAsyncInfo)), uintptr(unsafe.Pointer(&info))); hr != 0 || info == 0 {
			return hresultErr("Windows Hello request failed", hr)
		}
		defer comRelease(info)
		deadline := time.Now().Add(5 * time.Minute)
		for {
			var status int32
			if hr := comCall(info, 7, uintptr(unsafe.Pointer(&status))); hr != 0 {
				return hresultErr("Windows Hello request failed", hr)
			}
			if status == 2 {
				return errBioCancelled
			}
			if status != 0 {
				break
			}
			if time.Now().After(deadline) {
				comCall(info, 9) // Cancel
				return errBioCancelled
			}
			time.Sleep(50 * time.Millisecond)
		}
		// IAsyncOperation<T>.GetResults is at index 8.
		var result int32
		if hr := comCall(op, 8, uintptr(unsafe.Pointer(&result))); hr != 0 {
			return hresultErr("Windows Hello request failed", hr)
		}
		if result == 0 { // Verified
			return nil
		}
		if m, ok := consentErrors[result]; ok {
			return errors.New(m)
		}
		return errors.New("Windows Hello did not verify you")
	})
}

// withWinRT runs f on a locked OS thread with WinRT initialized.
func withWinRT(f func() error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr, _, _ := pRoInitialize.Call(roInitMultithreaded)
	// S_OK, S_FALSE (already initialized) are fine. RPC_E_CHANGED_MODE means
	// the thread is already in another apartment, which also works.
	if int32(hr) >= 0 {
		defer pRoUninitialize.Call()
	}
	return f()
}

func consentFactory() (uintptr, error) {
	if err := pRoGetActivationFactory.Find(); err != nil {
		return 0, err
	}
	cls, err := newHString(userConsentVerifierClass)
	if err != nil {
		return 0, err
	}
	defer pWindowsDeleteString.Call(cls)
	var f uintptr
	hr, _, _ := pRoGetActivationFactory.Call(cls, uintptr(unsafe.Pointer(&iidUserConsentInterop)), uintptr(unsafe.Pointer(&f)))
	if hr != 0 || f == 0 {
		return 0, hresultErr("UserConsentVerifier unavailable", hr)
	}
	return f, nil
}

func newHString(s string) (uintptr, error) {
	u, err := syscall.UTF16FromString(s)
	if err != nil {
		return 0, err
	}
	var h uintptr
	hr, _, _ := pWindowsCreateString.Call(uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), uintptr(unsafe.Pointer(&h)))
	if hr != 0 {
		return 0, hresultErr("WindowsCreateString", hr)
	}
	return h, nil
}

// comCall calls method index i of the COM object obj.
func comCall(obj uintptr, i int, args ...uintptr) uintptr {
	vtbl := *(*uintptr)(unsafe.Pointer(obj))
	fn := *(*uintptr)(unsafe.Pointer(vtbl + uintptr(i)*unsafe.Sizeof(uintptr(0))))
	hr, _, _ := syscall.SyscallN(fn, append([]uintptr{obj}, args...)...)
	return hr
}

func comRelease(obj uintptr) { comCall(obj, 2) }

func hresultErr(what string, hr uintptr) error {
	return errors.New(what + " (0x" + strings.ToUpper(hex.EncodeToString([]byte{byte(hr >> 24), byte(hr >> 16), byte(hr >> 8), byte(hr)})) + ")")
}

// dpapi seals (protect=true) or unseals data for the current Windows user.
func dpapi(protect bool, data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, errors.New("empty data")
	}
	in := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	ent := windows.DataBlob{Size: uint32(len(bioEntropy)), Data: &bioEntropy[0]}
	var out windows.DataBlob
	const uiForbidden = 0x1 // CRYPTPROTECT_UI_FORBIDDEN
	var err error
	if protect {
		err = windows.CryptProtectData(&in, nil, &ent, 0, nil, uiForbidden, &out)
	} else {
		err = windows.CryptUnprotectData(&in, nil, &ent, 0, nil, uiForbidden, &out)
	}
	if err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...), nil
}

// bindBio exposes the vault to the page as termiyouNative(id, op, email, key).
// Work runs in a goroutine so the Hello prompt never blocks the window's
// message loop; the result is sent back with eval on the UI thread.
func bindBio(dispatch func(func()), eval func(string), bind func(string, interface{}) error, v *bioVault) error {
	reply := func(id string, ok bool, value interface{}) {
		idj, _ := json.Marshal(id)
		vj, _ := json.Marshal(value)
		okj := "false"
		if ok {
			okj = "true"
		}
		dispatch(func() {
			eval("window.__termiyouNativeDone&&window.__termiyouNativeDone(" + string(idj) + "," + okj + "," + string(vj) + ")")
		})
	}
	return bind("termiyouNative", func(id, op, email, key string) {
		go func() {
			switch op {
			case "available":
				reply(id, true, v.available())
			case "has":
				reply(id, true, v.has(email))
			case "remove":
				if err := v.remove(email); err != nil {
					reply(id, false, err.Error())
					return
				}
				reply(id, true, true)
			case "save":
				if err := v.save(email, key); err != nil {
					reply(id, false, err.Error())
					return
				}
				reply(id, true, "ok")
			case "unlock":
				k, err := v.unlock(email)
				if err != nil {
					reply(id, false, err.Error())
					return
				}
				reply(id, true, k)
			default:
				reply(id, false, "unknown operation")
			}
		}()
	})
}
