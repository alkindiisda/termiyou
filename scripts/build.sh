#!/usr/bin/env bash
# Builds Termiyou on Linux and macOS. The Windows equivalent is scripts/build.ps1
# and takes the same targets.
#
#   scripts/build.sh [target...] [--version v1.2.3] [--android-sdk PATH]
#
# Targets (default: desktop):
#   web      server binary (browser UI) for linux, macos, windows on amd64 and arm64
#   desktop  desktop app for this OS (linux or macos)
#   windows  Windows desktop app (cross-compiled, no cgo needed)
#   linux    Linux desktop app (Linux only, needs GTK 3 and WebKitGTK headers)
#   macos    macOS desktop app bundle (macOS only, needs Xcode command line tools)
#   android  Android debug APK (needs JDK 17, Android SDK and NDK)
#   ios      iOS simulator build (macOS only, needs Xcode and XcodeGen)
#   all      every target this machine can build
#
# Output goes to dist/<target>/.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
DIST="$ROOT/dist"
VERSION="dev"
HOST="$(uname -s)"
case "$HOST" in
  Linux) HOST_OS=linux ;;
  Darwin) HOST_OS=macos ;;
  *) echo "Unsupported OS $HOST. On Windows use scripts/build.ps1." >&2; exit 1 ;;
esac
if [ "$HOST_OS" = macos ]; then DEFAULT_SDK="$HOME/Library/Android/sdk"; else DEFAULT_SDK="$HOME/Android/Sdk"; fi
ANDROID_SDK="${ANDROID_HOME:-${ANDROID_SDK_ROOT:-$DEFAULT_SDK}}"

targets=()
while [ $# -gt 0 ]; do
  case "$1" in
    --version) VERSION="$2"; shift 2 ;;
    --android-sdk) ANDROID_SDK="$2"; shift 2 ;;
    -h|--help) sed -n '2,19p' "$0"; exit 0 ;;
    web|desktop|windows|linux|macos|android|ios|all) targets+=("$1"); shift ;;
    *) echo "Unknown argument: $1 (see --help)" >&2; exit 2 ;;
  esac
done
[ ${#targets[@]} -eq 0 ] && targets=(desktop)

step() { printf '\n\033[36m==> %s\033[0m\n' "$*"; }
need() { command -v "$1" >/dev/null 2>&1 || { echo "'$1' not found. $2" >&2; exit 1; }; }
LDFLAGS="-s -w -X main.version=$VERSION"

# app_version is the version for app metadata (Info.plist, Xcode): v1.2.3-rc1
# becomes 1.2.3, and builds without a release version are 0.0.0.
app_version() {
  local v="${VERSION#v}"
  v="${v%%-*}"
  case "$v" in [0-9]*.[0-9]*.[0-9]*) echo "$v" ;; *) echo "0.0.0" ;; esac
}

build_web() {
  need go "Install Go (version in go.mod) from https://go.dev/dl/"
  step "Web server binaries"
  mkdir -p "$DIST/web"
  for p in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do
    os="${p%/*}"; arch="${p#*/}"; ext=""; [ "$os" = windows ] && ext=".exe"
    out="$DIST/web/termiyou_${os}_${arch}${ext}"
    CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath -ldflags "$LDFLAGS" -o "$out" .
    echo "built $out"
  done
}

build_windows() {
  need go "Install Go (version in go.mod) from https://go.dev/dl/"
  step "Windows desktop app"
  [ -f cmd/termiyou-desktop/rsrc_windows_amd64.syso ] || go run ./tools/genwinres -dir cmd/termiyou-desktop
  mkdir -p "$DIST/windows"
  CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "$LDFLAGS -H windowsgui" \
    -o "$DIST/windows/termiyou-desktop.exe" ./cmd/termiyou-desktop
  echo "built $DIST/windows/termiyou-desktop.exe (unsigned; sign it on Windows with scripts/build.ps1 -Sign)"
}

# webview_go asks pkg-config for webkit2gtk-4.0. Newer distributions (Ubuntu
# 24.04, Fedora 40) only ship 4.1, which has the same API for what webview
# uses, so point a 4.0 alias at it.
webkit_shim() {
  if pkg-config --exists webkit2gtk-4.0 2>/dev/null; then return; fi
  if ! pkg-config --exists webkit2gtk-4.1 2>/dev/null; then
    cat >&2 <<'EOF'
WebKitGTK development files not found. Install them, for example:
  Debian/Ubuntu: sudo apt install build-essential pkg-config libgtk-3-dev libwebkit2gtk-4.1-dev
  Fedora:        sudo dnf install gcc-c++ pkgconf gtk3-devel webkit2gtk4.1-devel
  Arch:          sudo pacman -S base-devel gtk3 webkit2gtk-4.1
EOF
    exit 1
  fi
  local shim="$ROOT/dist/.pkgconfig"
  mkdir -p "$shim"
  cat >"$shim/webkit2gtk-4.0.pc" <<'EOF'
Name: webkit2gtk-4.0
Description: alias of webkit2gtk-4.1 for webview_go
Version: 2.40
Requires: webkit2gtk-4.1
EOF
  export PKG_CONFIG_PATH="$shim${PKG_CONFIG_PATH:+:$PKG_CONFIG_PATH}"
  echo "using webkit2gtk-4.1 through a webkit2gtk-4.0 alias"
}

build_linux() {
  [ "$HOST_OS" = linux ] || { echo "The Linux desktop app must be built on Linux (it needs cgo and WebKitGTK)." >&2; exit 1; }
  need go "Install Go (version in go.mod) from https://go.dev/dl/"
  need gcc "Install a C/C++ compiler (build-essential)."
  need pkg-config "Install pkg-config."
  webkit_shim
  step "Linux desktop app"
  local out="$DIST/linux"
  mkdir -p "$out"
  CGO_ENABLED=1 go build -trimpath -ldflags "$LDFLAGS" -o "$out/termiyou-desktop" ./cmd/termiyou-desktop
  cp cmd/termiyou-desktop/winres/icon-256.png "$out/termiyou.png"
  cat >"$out/termiyou.desktop" <<'EOF'
[Desktop Entry]
Type=Application
Name=Termiyou
Comment=SSH client with an encrypted vault
Exec=termiyou-desktop
Icon=termiyou
Terminal=false
Categories=Network;System;TerminalEmulator;
EOF
  echo "built $out/termiyou-desktop (+ termiyou.desktop, termiyou.png)"
}

build_macos() {
  [ "$HOST_OS" = macos ] || { echo "The macOS app must be built on macOS (it needs cgo and the WebKit framework)." >&2; exit 1; }
  need go "Install Go (version in go.mod) from https://go.dev/dl/"
  need clang "Install the Xcode command line tools: xcode-select --install"
  step "macOS desktop app"
  local app="$DIST/macos/Termiyou.app"
  rm -rf "$app"
  mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
  # Universal binary: build both architectures and join them with lipo.
  CGO_ENABLED=1 GOARCH=arm64 go build -trimpath -ldflags "$LDFLAGS" -o "$DIST/macos/td-arm64" ./cmd/termiyou-desktop
  CGO_ENABLED=1 GOARCH=amd64 go build -trimpath -ldflags "$LDFLAGS" -o "$DIST/macos/td-amd64" ./cmd/termiyou-desktop
  lipo -create -output "$app/Contents/MacOS/termiyou-desktop" "$DIST/macos/td-arm64" "$DIST/macos/td-amd64"
  rm -f "$DIST/macos/td-arm64" "$DIST/macos/td-amd64"
  # Icon: build an .icns from the PNGs used for Windows.
  local set="$DIST/macos/Termiyou.iconset" src=cmd/termiyou-desktop/winres
  mkdir -p "$set"
  cp "$src/icon-16.png" "$set/icon_16x16.png";   cp "$src/icon-32.png" "$set/icon_16x16@2x.png"
  cp "$src/icon-32.png" "$set/icon_32x32.png";   cp "$src/icon-64.png" "$set/icon_32x32@2x.png"
  cp "$src/icon-128.png" "$set/icon_128x128.png"; cp "$src/icon-256.png" "$set/icon_128x128@2x.png"
  cp "$src/icon-256.png" "$set/icon_256x256.png"
  iconutil -c icns -o "$app/Contents/Resources/Termiyou.icns" "$set"
  rm -rf "$set"
  local short; short="$(app_version)"
  cat >"$app/Contents/Info.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>CFBundleName</key><string>Termiyou</string>
  <key>CFBundleDisplayName</key><string>Termiyou</string>
  <key>CFBundleIdentifier</key><string>app.termiyou.desktop</string>
  <key>CFBundleExecutable</key><string>termiyou-desktop</string>
  <key>CFBundleIconFile</key><string>Termiyou</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>CFBundleShortVersionString</key><string>$short</string>
  <key>CFBundleVersion</key><string>$short</string>
  <key>LSMinimumSystemVersion</key><string>11.0</string>
  <key>NSHighResolutionCapable</key><true/>
</dict></plist>
EOF
  # Ad-hoc signature so Apple Silicon runs it locally. Distribution needs a
  # Developer ID signature and notarization.
  codesign --force --deep --sign - "$app" >/dev/null 2>&1 || true
  echo "built $app"
}

gomobile_setup() {
  need go "Install Go (version in go.mod) from https://go.dev/dl/"
  # Append, not prepend: GOPATH/bin may hold an older go binary, which must
  # not shadow the Go version this build was started with.
  export PATH="$PATH:$(go env GOPATH)/bin"
  command -v gomobile >/dev/null 2>&1 || go install golang.org/x/mobile/cmd/gomobile@latest
  go get golang.org/x/mobile/bind
  gomobile init
}

build_android() {
  need java "Install JDK 17 and put it on PATH (or set JAVA_HOME)."
  [ -d "$ANDROID_SDK" ] || { echo "Android SDK not found at $ANDROID_SDK. Use --android-sdk PATH or set ANDROID_HOME." >&2; exit 1; }
  export ANDROID_HOME="$ANDROID_SDK" ANDROID_SDK_ROOT="$ANDROID_SDK"
  local ndk
  ndk="$(ls -d "$ANDROID_SDK"/ndk/*/ 2>/dev/null | sort -V | tail -n 1 || true)"
  [ -n "$ndk" ] || { echo "No NDK in $ANDROID_SDK/ndk. Install one: sdkmanager \"ndk;26.1.10909125\"" >&2; exit 1; }
  export ANDROID_NDK_HOME="${ndk%/}"
  echo "SDK: $ANDROID_HOME"; echo "NDK: $ANDROID_NDK_HOME"
  gomobile_setup
  step "Android: Go library (.aar)"
  mkdir -p android/app/libs
  gomobile bind -target=android -androidapi 24 -ldflags="-s -w -X termiyou/embedded.Version=$VERSION" -o android/app/libs/termiyou.aar ./mobile
  step "Android: APK"
  echo "sdk.dir=$ANDROID_SDK" >android/local.properties
  (
    cd android
    if [ ! -f ./gradlew ]; then
      need gradle "Install Gradle 8.9+ once so the wrapper can be generated, or open android/ in Android Studio."
      gradle wrapper --gradle-version 8.9
    fi
    chmod +x ./gradlew
    ./gradlew assembleDebug "-PtermiyouVersion=$VERSION"
  )
  mkdir -p "$DIST/android"
  cp android/app/build/outputs/apk/debug/app-debug.apk "$DIST/android/termiyou-debug.apk"
  echo "built $DIST/android/termiyou-debug.apk"
}

build_ios() {
  [ "$HOST_OS" = macos ] || { echo "The iOS app must be built on macOS with Xcode." >&2; exit 1; }
  need xcodebuild "Install Xcode."
  need xcodegen "Install XcodeGen: brew install xcodegen"
  gomobile_setup
  step "iOS: Go framework"
  gomobile bind -target=ios -ldflags="-s -w -X termiyou/embedded.Version=$VERSION" -o ios/Mobile.xcframework ./mobile
  step "iOS: simulator build (unsigned)"
  (cd ios && xcodegen)
  xcodebuild -project ios/Termiyou.xcodeproj -scheme Termiyou -sdk iphonesimulator \
    -destination 'generic/platform=iOS Simulator' -derivedDataPath "$DIST/ios/build" \
    MARKETING_VERSION="$(app_version)" CURRENT_PROJECT_VERSION="$(app_version)" \
    CODE_SIGNING_ALLOWED=NO build
  echo "built $DIST/ios/build (simulator). For a device, open ios/Termiyou.xcodeproj, set your team and run."
}

run_target() {
  case "$1" in
    web) build_web ;;
    windows) build_windows ;;
    linux) build_linux ;;
    macos) build_macos ;;
    desktop) if [ "$HOST_OS" = macos ]; then build_macos; else build_linux; fi ;;
    android) build_android ;;
    ios) build_ios ;;
    all)
      build_web; build_windows
      if [ "$HOST_OS" = macos ]; then build_macos; build_android; build_ios; else build_linux; build_android; fi
      ;;
  esac
}

mkdir -p "$DIST"
for t in "${targets[@]}"; do run_target "$t"; done
step "Done. Output in $DIST"
