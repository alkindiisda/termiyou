# Build from source

You need [Go](https://go.dev/dl/) 1.21 or newer, which downloads the exact version named in [go.mod](../go.mod) on first use (the `golang-go` package of Ubuntu 24.04 is new enough), and a copy of the repository. Run every command from the repository root:

```sh
git clone https://github.com/alkindiisda/termiyou.git
cd termiyou
```

Release tags publish the server binaries, a Docker image and the apps on the GitHub Releases page (see [docs/RELEASING.md](RELEASING.md)). Every file name carries the version:

| File | Contents |
|---|---|
| `termiyou_v1.2.3_<os>_<arch>.tar.gz` / `.zip` | Server |
| `termiyou-desktop_v1.2.3_windows_amd64.exe` | Windows desktop app |
| `termiyou-desktop_v1.2.3_linux_amd64.tar.gz` | Linux desktop app |
| `termiyou-desktop_v1.2.3_macos_universal.zip` | macOS app |
| `termiyou-android_v1.2.3_debug.apk` | Android app (debug build) |

## Build scripts

`scripts/build.sh` (Linux and macOS) and `scripts/build.ps1` (Windows) build any edition into `dist/<target>/`. Pass one or more targets. With none, they build the desktop app for the current OS. Add `--version v0.1.0` (`-Version v0.1.0` in PowerShell) to stamp a version into every build: the binaries, the version in Settings, About, the macOS bundle, the iOS app version, and Android's `versionName` (`0.1.0`) and `versionCode` (major × 1000000 + minor × 1000 + patch). Without it the version is `dev`.

| Target | Builds | Build on | Output |
|---|---|---|---|
| `web` | Server for Linux, macOS and Windows, amd64 and arm64 | Windows, Linux, macOS | `dist/web/termiyou_<os>_<arch>[.exe]` |
| `windows` | Windows desktop app (64-bit x86) | Windows, Linux, macOS | `dist/windows/termiyou-desktop.exe` |
| `linux` | Linux desktop app with a `.desktop` file and icon | Linux | `dist/linux/` |
| `macos` | macOS app (Apple silicon and Intel) | macOS | `dist/macos/Termiyou.app` |
| `android` | Android debug APK | Windows, Linux, macOS | `dist/android/termiyou-debug.apk` |
| `ios` | iOS simulator build, unsigned | macOS | `dist/ios/build/` |
| `desktop` | The desktop app for the current OS | any | as above |
| `all` | Every target the current OS can build | any | as above |

`build.ps1` builds `web`, `windows`, `android`, `desktop` (same as `windows`) and `all` (those three). For `linux`, `macos` and `ios` it tells you to run `build.sh` on that OS.

## Server

The server needs nothing besides Go and cross-compiles to every OS. Build it for this machine with `go build -o termiyou .` and start it as shown in [Run](SERVER.md#run), or build all six binaries with `bash scripts/build.sh web` (Windows: `.\scripts\build.ps1 web`) and run the one for your system, for example `./dist/web/termiyou_linux_amd64`. [Docker](SERVER.md#docker) is the other option.

## Windows app

```powershell
.\scripts\build.ps1                 # or: .\scripts\build.ps1 windows
.\dist\windows\termiyou-desktop.exe
```

- If PowerShell refuses to run scripts, use `powershell -ExecutionPolicy Bypass -File .\scripts\build.ps1`.
- The app needs the Microsoft Edge WebView2 Runtime, which Windows 11 and up-to-date Windows 10 already have. If it is missing, or the app cannot start, a message box says why.
- `-Sign` signs the exe with a self-signed certificate, and `-Trust` trusts that certificate for your Windows user (Windows asks you to confirm). See [Install warnings](#install-warnings).
- You can also cross-build the Windows app on Linux or macOS with `bash scripts/build.sh windows`.

## Linux app

Install a C compiler, pkg-config and the GTK 3 and WebKitGTK headers, then build:

```sh
# Ubuntu 24.04 and newer (WebKitGTK 4.1)
sudo apt install build-essential pkg-config libgtk-3-dev libwebkit2gtk-4.1-dev
# Ubuntu 22.04, Debian 12 (WebKitGTK 4.0)
sudo apt install build-essential pkg-config libgtk-3-dev libwebkit2gtk-4.0-dev
# Fedora: sudo dnf install gcc-c++ pkgconf gtk3-devel webkit2gtk4.1-devel
# Arch:   sudo pacman -S base-devel gtk3 webkit2gtk-4.1

bash scripts/build.sh linux
./dist/linux/termiyou-desktop
```

To add it to your app menu, copy `termiyou-desktop` to `~/.local/bin/`, `termiyou.png` to `~/.local/share/icons/hicolor/256x256/apps/` and `termiyou.desktop` to `~/.local/share/applications/`. People who only run the app need the WebKitGTK runtime (`libwebkit2gtk-4.1-0` or `libwebkit2gtk-4.0-37` on Debian and Ubuntu).

The desktop code asks pkg-config for `webkit2gtk-4.0`. When only 4.1 is installed, the script adds an alias in `dist/.pkgconfig`. Plain `go build ./...` or `go vet ./...` on such a system needs it too: run `bash scripts/build.sh linux` once, then `export PKG_CONFIG_PATH=$PWD/dist/.pkgconfig`.

## macOS app

Install the Xcode command line tools (`xcode-select --install`), then:

```sh
bash scripts/build.sh macos
open dist/macos/Termiyou.app        # or drag it to Applications
```

It needs macOS 11 or newer.

## Android app

The Android build runs on Windows, Linux or macOS. Set up once:

1. Install JDK 17 and make sure `java -version` works (or set `JAVA_HOME`).
2. Install the Android SDK: either Android Studio, or the [command line tools](https://developer.android.com/studio#command-line-tools-only). With the command line tools, choose an SDK folder (Windows: `%LOCALAPPDATA%\Android\Sdk`, Linux: `~/Android/Sdk`, macOS: `~/Library/Android/sdk`) and unzip them to `<sdk>/cmdline-tools/latest/`, so `sdkmanager` is at `<sdk>/cmdline-tools/latest/bin/`.
3. Accept the licences and add the packages: `sdkmanager --licenses`, then `sdkmanager "platforms;android-34" "build-tools;34.0.0" "platform-tools" "ndk;26.1.10909125"`.
4. Only if `android/gradlew` is missing: install [Gradle](https://gradle.org/install/) 8.9 or newer and put it on `PATH`. The script uses it once to create the Gradle wrapper (commit the wrapper so others can skip this step).

Then build, and install on a phone with USB debugging on (or copy the APK to the phone and allow installs from unknown sources):

```sh
bash scripts/build.sh android                  # Windows: .\scripts\build.ps1 android
adb install -r dist/android/termiyou-debug.apk     # adb is in <sdk>/platform-tools
```

The scripts find the SDK from `--android-sdk PATH` (`-AndroidSdk PATH`), then `ANDROID_HOME`, then `ANDROID_SDK_ROOT`, then the Android Studio default (`%LOCALAPPDATA%\Android\Sdk`, `~/Android/Sdk` or `~/Library/Android/sdk`). They use the newest NDK in the SDK and install `gomobile` if it is missing. The app needs Android 7.0 or newer. The APK is a debug build; a store release needs your own signing key.

## iOS app

This needs a Mac with Xcode (the full app, not only the command line tools) and XcodeGen (`brew install xcodegen`).

```sh
bash scripts/build.sh ios      # checks that the app builds for the simulator
```

To run it, open `ios/Termiyou.xcodeproj` in Xcode (the script generates it), pick a simulator or your iPhone, and press Run. For an iPhone, choose your Apple ID team under **Signing & Capabilities**. The app needs iOS 15 or newer.

## Install warnings

The apps are not signed with a trusted certificate, so the OS may warn, especially for a copy downloaded or copied from another machine (for example from CI).

- **Windows**: "Windows protected your PC ... Unknown publisher". Choose **More info, Run anyway**, or run `Unblock-File .\termiyou-desktop.exe` for a downloaded copy. A self-signed certificate (`-Sign -Trust`) only helps on PCs that trust it: import `dist\windows\termiyou-selfsigned.cer` into Trusted Root Certification Authorities on the others. Signatures are not timestamped and must be redone after every build. Public releases need a trusted code-signing certificate, Azure Trusted Signing, SignPath (free for open source) or the Microsoft Store.
- **macOS**: the app is signed ad hoc only. For a downloaded copy, right-click **Open**, or run `xattr -dr com.apple.quarantine Termiyou.app`. Distribution needs a Developer ID certificate and Apple notarization.
- **Android**: allow installs from unknown sources, or use `adb install`.
- **iOS**: install through Xcode as above.

## More

- [docs/APPS.md](APPS.md) has the build commands the scripts run, icon sources, CI details and troubleshooting.
- [.github/workflows/apps.yml](../.github/workflows/apps.yml) runs the same scripts on GitHub on version tags or on demand. It keeps the Windows, Linux (`.tar.gz`), macOS (`.zip`) and Android builds as workflow artifacts, and checks that iOS builds.
- App builds run `go get golang.org/x/mobile/bind`, which can change `go.mod` and `go.sum`. Check `git diff go.mod go.sum` before you commit.
