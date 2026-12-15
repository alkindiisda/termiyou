# Contributing to Termiyou

Thanks for helping. This guide covers setup, tests and what a good pull request looks like. By taking part you agree to the [Code of Conduct](CODE_OF_CONDUCT.md).

> **License:** Termiyou is released under the [MIT License](LICENSE). By submitting a contribution you agree that it is licensed under the same terms.

## Ways to help

- Report bugs and suggest features through [issues](https://github.com/alkindiisda/termiyou/issues/new/choose). Search first.
- Report security problems privately, see [SECURITY.md](SECURITY.md).
- Improve docs, add tests, or pick an open issue. For larger changes, open an issue first so the approach can be agreed before you write code.

## Development setup

Requirements:

- Go, at the version in [go.mod](go.mod). Older Go installs download it automatically with `GOTOOLCHAIN=auto`.
- Node.js 22 or newer, only for the tests in `tools/` (no npm packages needed).
- Docker, optional, for the image build.
- On Linux, GTK 3 and WebKitGTK headers, because `go vet ./...` and `go build ./...` also compile the desktop app: `sudo apt install build-essential pkg-config libgtk-3-dev libwebkit2gtk-4.0-dev` (on Ubuntu 24.04 and newer, `libwebkit2gtk-4.1-dev` plus the pkg-config alias described in the README's Linux app step). macOS needs the Xcode command line tools. Windows needs nothing extra.
- For the apps, the tools listed in the README under [Build from source](docs/BUILD.md). `scripts/build.sh` and `scripts/build.ps1` build every target.

```sh
git clone https://github.com/alkindiisda/termiyou.git
cd termiyou
go run .                 # http://127.0.0.1:8000
```

The web UI in `web/` is plain HTML, CSS and JavaScript embedded into the binary. There is no frontend build step, but you must restart the server to see changes. Bump `VERSION` in `web/sw.js` when you change cached static files.

## Build and test

```sh
gofmt -l .               # must print nothing
go vet ./...
go build ./...
go test ./...            # starts an in-process SSH/SFTP server, no external services
node tools/autocomplete_test.js
node tools/import_test.js
node tools/split_test.js
node tools/touchselect_test.js
node tools/qr_test.js
docker build -t termiyou .   # optional
```

CI runs the same commands except `node tools/qr_test.js`, see [.github/workflows/ci.yml](.github/workflows/ci.yml). Run that one yourself when you touch the QR code logic.

## Project layout

```
main.go                  flags, storage selection, embeds web/
internal/store           vault model, account index, key wrapping, encryption, File + S3 providers
internal/recording       asciicast session recorder (always encrypted)
internal/app             HTTP API, SSH dialing, terminal WS, SFTP, forwarding, keys
internal/webauthn        passkey registration and assertion checks
web/                     index.html, app.css, js/*.js (native.js: app bridge), vendor/xterm, sw.js, manifest
embedded/                runs the server inside the apps (loopback only, launch cookie)
cmd/termiyou-desktop/    desktop app for Windows, macOS, Linux; Windows Hello unlock; icon resources
mobile/                  gomobile entry point used by the Android and iOS apps
android/                 Android app (Kotlin WebView, biometric unlock, icons)
ios/                     iOS app (SwiftUI WKWebView, Face ID / Touch ID unlock, icons), XcodeGen project.yml
scripts/                 build.sh, build.ps1, sign-selfsigned.ps1
tools/                   Node tests for browser-side logic, genwinres (Windows icon and manifest), screenshots (README images)
docs/                    guides (server, build, apps, security, guest sharing, ...), README images
```

Run the tests with `go test ./...`. They start an in-process SSH/SFTP server. On Linux, `go vet ./...` and `go build ./...` also compile the desktop app, so they need the GTK and WebKitGTK headers listed in [Linux app](docs/BUILD.md#linux-app).

## README images

`docs/assets/ui-overview.svg`, `terminal-demo.svg`, `sftp.svg` and `mobile.svg` are drawn from the real UI (layout and colours from `web/app.css`, icons from `web/js/core.js`) with the sample data in `tools/screenshots/server.js`. Regenerate them after UI changes with `node tools/screenshots/illustrations.js`.

- `node tools/screenshots/server.js` serves the real UI with that sample data on http://127.0.0.1:8099 (no Go build, nothing stored).
- `node tools/screenshots/capture.js --out dist/shots` takes PNG screenshots of it (Hosts, a terminal tab with autocomplete, phone layout) with headless Chrome or Edge. Pass `--chrome PATH` if the browser is not found.

## Code style

- Go: `gofmt` and `go vet` clean. Follow the surrounding code. Keep dependencies minimal and justify any new one.
- JavaScript: no build tools or frameworks, match the existing files.
- Editor settings are in [.editorconfig](.editorconfig).
- Keep changes focused. Do not mix refactors with behavior changes.

## Tests

- Go tests live next to the code (`internal/app/*_test.go`, `internal/store/*_test.go`). Reuse the in-process SSH server helpers in `internal/app/app_test.go` for anything that needs a remote host.
- Browser-side logic that can run without a DOM is tested in `tools/*.js` with plain Node scripts that exit non-zero on failure.
- Fix a bug with a test that fails before the fix. New features need tests for the main path and the failure cases.

## Security-sensitive areas

Take extra care, and call these out in your pull request, when you touch:

- `internal/store/crypto.go`, `keywrap.go`: encryption and key wrapping.
- `internal/app/server.go`, `account.go`, `accounts.go`, `passkeys.go`: sessions, login, lockout, origin and CSRF checks.
- `internal/app/guest.go`, `shares.go`: guest sharing.
- `internal/app/sftp.go`, `forward.go`, `ssh.go`: access to the server machine and remote hosts.

Never log or persist keys, passwords or recovery codes. Never commit secrets or real vault data. Do not weaken per-user isolation.

## Commits and pull requests

Commit messages use a type prefix, as in the git history: `feat:`, `fix:`, `docs:`, `refactor:`, `test:`, `chore:`. Example: `fix: split close layout`.

Before you open a pull request:

1. Branch from `main` and keep the branch up to date.
2. Run the build and test commands above.
3. Update docs if behavior or settings changed: README and [CHANGELOG.md](CHANGELOG.md) under Unreleased.
4. Fill in the pull request template, including the security impact.

A maintainer will review it. Expect questions and requests for changes, which are part of normal review.
