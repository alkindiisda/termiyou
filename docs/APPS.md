# Desktop and mobile apps

Termiyou runs in three ways. All of them use the same Go code and the same web UI.

| Edition | What you get | Server |
|---|---|---|
| Web (server) | `termiyou` binary or Docker image, used from any browser, multi-user | You run it on a machine or server |
| Desktop app | Windows, macOS and Linux window | Built in, nothing to run or host |
| Mobile app | Android and iOS app | Built in, nothing to run or host |

Build steps for every platform are in [Build from source](BUILD.md). This guide covers using the apps and how they work.

## Using the apps

The standalone apps run Termiyou without a server. Each app starts the Termiyou server inside itself, reachable only from the app's own window, and shows the same UI in the system web view. SSH connections go straight from your device to your hosts. Unlike the PWA, which is a browser shortcut to a server you run, the standalone app is the whole of Termiyou.

> **Status**: only the Windows app has been built and run. The Android app was built once, before later changes (sync, join by code, downloads), so rebuild it and expect fixes. The macOS, Linux and iOS builds have not been tried yet, so expect fixes on the first build.

- **Sync and joining.** An app can keep its vault in your own S3-compatible bucket and join a vault synced from another device by QR code, link or file. The Android and iOS apps can scan the code with the camera (permission asked only when you tap **Scan code**). Desktop apps use the link or the file. See [Sync between devices](SYNC.md).
- **One account per install.** Create it on first start. Guest sharing, sign-up email codes and the site password are off in the apps.
- **Data** is encrypted with your key as on the server, in these folders:

  | App | Data folder |
  |---|---|
  | Windows | `%AppData%\Termiyou` |
  | macOS | `~/Library/Application Support/Termiyou` |
  | Linux | `~/.config/Termiyou` |
  | Android, iOS | the app's private storage |

  To start over, close the app and delete that folder (on Android and iOS, uninstall the app). This deletes all hosts, keys and settings, so export a backup first (**Settings**, **Export**). The desktop app also accepts `-data <folder>` to use another folder.
- **Fingerprint, face or Windows Hello unlock** in the Android, iOS and Windows apps: after a key login the app offers to remember the key behind a biometric check, and **Settings, Account** can enable or remove it. macOS and Linux do not have it yet. The apps hide passkeys (no Passkeys setting, no Use passkey button), so use passkeys in the browser.
- **Downloads and exports**: like a browser, a notification at the top of the screen shows the progress and then **Download complete**. Tap it to open the file. On Android the file is in the **Downloads** folder and the notification also has **Show in Downloads**. On iOS the file is in the Files app under **On My iPhone, Termiyou, Downloads**, and tapping opens a preview with the share button. On macOS and Linux files go to your Downloads folder (macOS then shows the file in Finder), and Windows shows the WebView2 download bar. File pickers (import, upload) use the system picker.
- **Selecting and copying terminal text**: long-press a word in the terminal output to select it, drag to extend the selection (dragging near the top or bottom edge scrolls), then tap **Copy** in the bubble that appears. **Select line** grows the selection to whole lines and **Clear** cancels it. Tapping the terminal also cancels. A normal tap or swipe still focuses the keyboard and scrolls. Programs that capture the mouse (such as `vim` or `tmux` with mouse mode) receive the touches instead, so long-press does not select there.
- **Limits**: Android and iOS end SSH sessions and port forwards when the app goes to the background. The apps are not signed with a trusted certificate, so your OS may warn before the first start (see [Install warnings](BUILD.md#install-warnings)).

## How the apps work

Each app starts the Termiyou server inside its own process (package `embedded`) and shows the UI in the system web view:

| Platform | Code | Web view |
|---|---|---|
| Windows | `cmd/termiyou-desktop` | Microsoft Edge WebView2 (no cgo) |
| macOS | `cmd/termiyou-desktop` | WKWebView (cgo) |
| Linux | `cmd/termiyou-desktop` | WebKitGTK (cgo) |
| Android | `android/` (Kotlin) with `mobile/` bound by gomobile | Android WebView |
| iOS | `ios/` (SwiftUI) with `mobile/` bound by gomobile | WKWebView |

- The server listens on `127.0.0.1` only. The UI is opened as `http://localhost:<port>`, because passkeys (WebAuthn) refuse IP addresses.
- The port chosen on the first run is saved in `<data>/port` and reused, so browser storage and passkeys keep the same origin. If that port is busy, a free one is used.
- Every request must carry a random cookie. A new value is created at each launch and handed to the web view through a launch URL that carries it as a token. Other programs on the machine, and pages in a normal browser, get `403`.
- Storage is the `file` provider with one account (`MaxUsers` is 1). Data is encrypted with your key exactly as on the server.

The data folders are listed in [Using the apps](#using-the-apps). Besides the usual account files (see [Storage layout](ACCOUNTS.md#storage-layout)), the folder holds `port`, `sync.json` (bucket settings and credentials once sync is on, owner-only permissions) and, on Windows, `bio/` with the sealed keys for Windows Hello unlock. Delete `bio/` to forget every saved unlock. Delete the whole folder to start over, which deletes all data. The desktop app accepts `-data <folder>` to use another folder.

## Downloads and file pickers

The web views in the Android, iOS, macOS and Linux apps ignore page downloads (on macOS a vault export would even replace the app's page with the file), so the apps handle them:

| | Server downloads (vault export, SFTP files and folder zips) | Files made in the page (recovery code) | File pickers (import, upload) |
|---|---|---|---|
| Android | `FileSaver.kt` fetches the URL again with the web view's cookies (only from the in-app server) and streams it to **Downloads**: MediaStore on Android 10+, the public Downloads folder on 7 to 9 (asks for `WRITE_EXTERNAL_STORAGE` once). `DownloadNotifier.kt` shows a progress notification, then **Download complete** with **Open** and **Show in Downloads** (opens the system Downloads screen when no app can open the type). Android 13+ asks for the notification permission once; without it a toast appears. On 7 to 9 the system DownloadManager shows the completed notification. | `saveBlob` in `web/js/native.js` sends a data: URL through the bridge (`saveFile`), saved and announced the same way | `onShowFileChooser` opens the system picker |
| iOS | `WKDownload` writes to a temporary folder; `Downloads.swift` moves the file to `Documents/Downloads` (visible in the Files app) and posts a **Download complete** banner, shown even while the app is open. Tapping it opens a Quick Look preview with the share button. If notifications are off, the share sheet opens instead. | data: URL through the bridge, then the same banner | WKWebView's built-in picker |
| Windows | WebView2's own download bar | Normal download link | WebView2's own picker |
| macOS, Linux | The page fetches the file and streams it in 512 KB chunks to the app (`downloadUrl` in `native.js`, `files_other.go`), which writes it to the Downloads folder (`~/Downloads`, on Linux the XDG download folder). macOS then shows it in Finder. | Streamed the same way | The web view's own picker |

On Android and iOS, files made in the page travel as one base64 string through the bridge, which suits small files. Server downloads are streamed to disk on every platform. A file being written on macOS and Linux is named `<name>.part` until it is complete, and an existing file is never overwritten (`name (1).ext`).

## Fingerprint, face and Windows Hello unlock

In the Android, iOS and Windows apps you can unlock with a biometric check instead of typing the key. After a normal key login the app asks **Unlock with fingerprint or face?**. The login screen then shows **Unlock with fingerprint or face**, and **Settings, Account** has an Enable or Remove row.

| Platform | Where the key is kept | Check |
|---|---|---|
| Android | Encrypted with an Android Keystore AES-256-GCM key that requires a strong biometric for every use (`BiometricVault.kt`). Adding or removing a fingerprint invalidates it. | Fingerprint or face (`BiometricPrompt`, strong class) |
| iOS | Keychain item with `.biometryCurrentSet` and `WhenPasscodeSetThisDeviceOnly` (`NativeBridge.swift`) | Face ID or Touch ID, device passcode required |
| Windows | Sealed with DPAPI for your Windows user in `<data>\bio\` (`bio_windows.go`) | Windows Hello (face, fingerprint or PIN) through `UserConsentVerifier` |
| macOS, Linux, browsers | Not available, the option is hidden | |

- The web UI reaches the native code through `web/js/native.js`. In a normal browser there is no bridge.
- The Android and iOS web views only load the in-app `localhost` page and open other links in the system browser, so other sites cannot call the bridge. The Windows web view does not block other sites, but unlocking still needs a Windows Hello check.
- On Windows, DPAPI is not tied to Windows Hello: another program running as your Windows user could decrypt the file. Hello protects use through Termiyou.
- If you change your key, the saved copy stops working. It is removed after the next failed biometric login.
- The key is as safe as the device's lock screen and secure hardware. On iOS, Keychain items can survive uninstalling the app.

Passkeys (WebAuthn with the PRF extension) are a separate feature. The apps hide them, because the Android and iOS web views tie passkeys to a verified domain and Windows Hello may not offer PRF. The built-in server reports `passkeys: false` in its capabilities and the UI then hides the setting and the login button. Use biometric unlock in the apps and passkeys in the browser.

## Build details

### What the scripts run

`scripts/build.sh` and `scripts/build.ps1` run these commands. Use them to build by hand.

```sh
# Server (any OS, cross-compiles)
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o termiyou .

# Windows desktop app (the icon and DPI manifest come from rsrc_windows_*.syso)
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -H windowsgui" -o termiyou-desktop.exe ./cmd/termiyou-desktop

# macOS or Linux desktop app, on that OS (the macOS script also builds a universal .app bundle with lipo)
CGO_ENABLED=1 go build -trimpath -ldflags "-s -w" -o termiyou-desktop ./cmd/termiyou-desktop

# Android
go install golang.org/x/mobile/cmd/gomobile@latest && gomobile init
go get golang.org/x/mobile/bind
gomobile bind -target=android -androidapi 24 -o android/app/libs/termiyou.aar ./mobile
cd android && ./gradlew assembleDebug        # without a wrapper: gradle wrapper --gradle-version 8.9

# iOS (macOS)
gomobile bind -target=ios -o ios/Mobile.xcframework ./mobile
cd ios && xcodegen && open Termiyou.xcodeproj  # set your signing team, then run
```

`--version` / `-Version` adds `-ldflags "-X main.version=v0.1.0"` to the server and desktop builds and sets the macOS bundle version. The desktop UI does not display it, and the Android app keeps `versionName` from `android/app/build.gradle.kts`. The Android build also writes `android/local.properties` with the SDK path. The Android library in `android/app/libs/` (`.aar` and sources `.jar`), `ios/Mobile.xcframework` and `ios/Termiyou.xcodeproj` are build output and are git-ignored. Commit `android/gradlew`, `gradlew.bat` and `android/gradle/wrapper/` so builds do not need Gradle installed.

### Minimum versions

| Platform | Minimum |
|---|---|
| Windows | Windows 10 with the WebView2 Runtime |
| macOS | 11 (`LSMinimumSystemVersion`) |
| Linux | WebKitGTK 4.0 or 4.1 with GTK 3 |
| Android | 7.0 (API 24) |
| iOS | 15.0 |

### Icons

- Windows: `cmd/termiyou-desktop/winres/icon-*.png` and `app.manifest` (per-monitor DPI awareness) are packed into `rsrc_windows_amd64.syso` and `rsrc_windows_arm64.syso` by `go run ./tools/genwinres -dir cmd/termiyou-desktop`. Go links them automatically. Run the tool again after changing the PNGs or the manifest. The window and taskbar icon are set from the same resource.
- macOS: the script builds `Termiyou.icns` from the same PNGs.
- Linux: the script copies `icon-256.png` as `termiyou.png` next to a `termiyou.desktop` file.
- Android: `android/app/src/main/res/mipmap-*`, plus an adaptive icon in `mipmap-anydpi-v26`.
- iOS: `ios/Termiyou/Assets.xcassets/AppIcon.appiconset` (one 1024 px image, Xcode 14 or newer).

### CI

`.github/workflows/apps.yml` runs the same scripts on GitHub runners on version tags or on demand. The Windows, Linux, macOS and Android results are uploaded as workflow artifacts. They are not attached to the GitHub Release. The iOS job only checks that the simulator build succeeds. The `go` job in `ci.yml` and the `test` job in `release.yml` run on Ubuntu 22.04 with the WebKitGTK 4.0 headers, because `go vet ./...` also compiles the Linux desktop app. The Linux app artifact is a `.tar.gz` so the executable bit survives; the macOS app is a `.zip`.

### Troubleshooting

| Symptom | Fix |
|---|---|
| `Package webkit2gtk-4.0 was not found` | Install the headers from [Linux app](BUILD.md#linux-app). With only 4.1 installed, build with `bash scripts/build.sh linux`, which adds an alias, or `export PKG_CONFIG_PATH=$PWD/dist/.pkgconfig` after running it once. |
| `'java' not found` / Gradle cannot find a JDK | Install JDK 17 and put it on `PATH`, or set `JAVA_HOME`. |
| `No NDK in .../ndk` | `sdkmanager "ndk;26.1.10909125"` |
| Gradle: `SDK location not found` | Pass `--android-sdk` / `-AndroidSdk`, or set `ANDROID_HOME`. The scripts write `android/local.properties`. |
| Gradle: licences not accepted | `sdkmanager --licenses` |
| `gomobile: command not found` after install | Add `$(go env GOPATH)/bin` to `PATH` (the scripts do this for their own run). |
| Windows: message box "WebView2 runtime not found" | Install the Evergreen WebView2 Runtime from Microsoft. |
| Windows: blurry window | Rebuild with the scripts so `rsrc_windows_amd64.syso` (DPI manifest) is linked. |
| Windows: old icon in Explorer or taskbar | Windows caches icons. Unpin and pin the app again, or restart Explorer. |
| Windows Hello: "not set up" | Set up Windows Hello in Settings, Accounts, Sign-in options. |
| PowerShell: "running scripts is disabled" | `powershell -ExecutionPolicy Bypass -File .\scripts\build.ps1` |

## Signing and install warnings

The builds are not signed with a trusted certificate. [Install warnings](BUILD.md#install-warnings) covers what each OS shows and how to get past it. Details:

- **Windows**: `.\scripts\build.ps1 windows -Sign` runs `scripts/sign-selfsigned.ps1`. It creates (once) a 3-year RSA-3072 code-signing certificate `CN=Termiyou (self-signed)` in your user certificate store, signs the exe with SHA-256 and exports the public certificate to `dist\windows\termiyou-selfsigned.cer`. `-Trust` imports it into your user's Trusted Root and Trusted Publishers stores (Windows asks you to confirm). The signature has no timestamp, so it stops being valid when the certificate expires. SmartScreen may still warn because the file has no download reputation. For public releases, use a trusted code-signing certificate, Azure Trusted Signing, SignPath (free for open source) or the Microsoft Store.
- **macOS**: the bundle is signed ad hoc so it runs locally on Apple silicon. Distribution needs a Developer ID certificate and notarization.
- **Android**: the APK is a debug build signed with the debug key. Release builds need your own keystore and `assembleRelease` signing config.
- **iOS**: install from Xcode with your Apple developer team. The simulator build is unsigned.

## Limits

- One account per install. Guest sharing, sign-up email codes and the site password are off, because there is no public address or mailer.
- Android and iOS suspend apps in the background, which ends open SSH sessions and port forwards.
- The desktop apps on macOS and Linux have no biometric unlock.
- Release signing is not configured (see above).
