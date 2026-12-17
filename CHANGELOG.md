# Changelog

All notable changes to this project are documented here.
The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [Unreleased]

## [0.2.1] - 2026-12-17

### Changed

- Invites no longer create AWS IAM users. Settings, Sync, Invite people makes a QR code, link or file with the bucket settings, protected by a one-time password; the invited app joins the bucket and the person signs up with their own email and key, as on a server. Settings, Sync, Friends and the IAM key are removed.
- Every account of a synced app can show an Add a device code for its own devices, not only the administrator.

### Fixed

- App builds could use an older Go found in GOPATH/bin instead of the Go set up for the build (the Android release job failed with "go.mod requires go >= 1.27.3").

## [0.2.0] - 2026-12-16

### Added

- An app synced with a bucket works like a server on it: the same users.json and users/<email>/ layout, sign-up, login and administrator rules. Turning on sync with a bucket that already has accounts adds this device's account to them, and the one-account limit of the apps no longer applies there.
- Friends of a synced bucket (Amazon S3): Settings, Sync, Friends invites people as accounts of the bucket, each with an IAM key that only opens users/<their email>/, through a QR code, link or file with a one-time password. Disabling or deleting them in Settings, Users revokes the key. A folder-only key typed in Set up sync is detected. See docs/SYNC.md section 9.
- Release files of the apps carry the version, like the server archives: `termiyou-desktop_v1.2.3_windows_amd64.exe`, `termiyou-desktop_v1.2.3_linux_amd64.tar.gz`, `termiyou-desktop_v1.2.3_macos_universal.zip`, `termiyou-android_v1.2.3_debug.apk`.
- The build version is stamped into the apps (Android `versionName` and `versionCode`, iOS app version, macOS bundle) and shown in Settings, About.

### Fixed

- The first sign-up on an empty S3 folder of the apps failed with "parse vault", because the bucket listing was read as a legacy vault.

## [0.1.0] - 2026-12-15

First release. Early version: the Android and iOS apps are not yet tested on devices.

### Added

- Touch text selection in the terminal: long-press a word to select it, drag to extend, and tap Copy, Select line or Clear in a floating bubble (Android, iOS and touch browsers).
- Single-binary, browser-based SSH client with embedded web UI.
- Hosts, nested groups, tags, quick connect, identities, snippets and a keychain (generate, import, export keys).
- Terminal tabs with themes, search, split panes, host chaining (up to 5 jumps) and command autocomplete.
- Dual-pane SFTP browser with transfers, editor and zip downloads.
- Local, remote and dynamic (SOCKS5) port forwarding.
- Import of hosts from ssh_config, PuTTY and CSV.
- Host status dots and in-session server stats.
- Session recording and replay (asciicast v2), always encrypted.
- Multi-user accounts with email sign-up, per-user encrypted vaults, recovery codes, administrator role and optional email verification via Resend.
- Passkey unlock with real WebAuthn credentials: the server verifies the signed assertion (challenge, origin, RP ID, user presence and verification, signature) and the PRF secret then unwraps the master. Passkeys need a domain name over HTTPS, not an IP address.
- README comparison with other SSH tools, with dated sources and a list of where others are ahead.
- Guest sharing of a single host with time limits, email verification and Terminal or SFTP permissions.
- File and S3 storage, with multi-instance sync using conditional writes.
- App sync through your own S3-compatible bucket (AWS S3, Cloudflare R2, Backblaze B2, MinIO): Settings, Sync with connection test, status badge, stop syncing, and merge of two vaults without deleting anything. See docs/SYNC.md.
- Join a synced vault by QR code, link or file, including from the first-launch screen. Join codes are encrypted with the account key. Camera scanning in the Android and iOS apps asks for camera permission only when Scan code is tapped. Not yet built or tested on devices.
- Passkeys are hidden in the apps (capabilities report `passkeys: false`), which use biometric unlock instead. They stay available in browsers.
- Capabilities in the API: the UI hides guest sharing buttons, and sync controls, when they cannot work, and administrators see what is missing.
- Installable PWA, Dockerfile and docker-compose.yml.
- Standalone desktop apps for Windows (WebView2), macOS and Linux, and mobile apps for Android and iOS, with the server built in, loopback only and gated by a per-launch cookie. One account per install.
- Fingerprint, face and Windows Hello unlock in the Android, iOS and Windows apps (Android Keystore, iOS Keychain, DPAPI with Windows Hello).
- Downloads and exports in the apps: saved to Downloads on Android, macOS and Linux, and to the app's Files folder on iOS. On Android and iOS a browser-style notification shows the progress and **Download complete**, and tapping it opens the file. System file picker on Android.
- App icons for every platform and a per-monitor DPI manifest on Windows.
- `scripts/build.sh` (Linux, macOS) and `scripts/build.ps1` (Windows) with the same targets: web, windows, linux, macos, android, ios, desktop and all. `scripts/sign-selfsigned.ps1` for local Windows signing.
- `.github/workflows/apps.yml` builds the apps on GitHub runners.
- Shorter README with a screenshot gallery (Hosts, terminal, SFTP, phone) drawn from the real UI with sample data, and the detailed guides moved to `docs/` (server, apps, build, accounts, security, guest sharing, features, comparison). `tools/screenshots` regenerates the images and can serve the UI with sample data.
- `termiyou -version` and a version line in the startup log.
- Release workflow: pushing a `v*` tag builds binaries for Linux, macOS and Windows (amd64, arm64), publishes checksums, a GitHub Release and a multi-arch Docker image on GHCR.
- Documentation of how the vault is stored (single encrypted envelope, atomic writes, S3 conditional writes and their fallback, size caps, recordings kept separate) and of an interrupted "Turn on sync", in docs/SECURITY-MODEL.md, docs/ACCOUNTS.md and docs/SYNC.md.
- Documentation fixes: guest sharing no longer says the site password is required (only the email key, sender and public URL are enforced), sign-up email verification and the legacy vault key length rule are described in docs/ACCOUNTS.md, and docs/RELEASING.md lists what the release workflow tests.
- Documentation: README, contributing guide, code of conduct, security policy, issue and pull request templates, CI workflow and `.env.example`.

### Changed

- Configuration is read from environment variables and an optional `.env` file (or the file named by `TERMIYOU_ENV_FILE`), not from the web UI. The real environment wins over the file, and the `-addr` and `-data` flags win over both. See [docs/SERVER.md](docs/SERVER.md#configuration) and `.env.example` for every variable.

### Removed

- The short-lived administrator settings form in the web UI. Configuration is environment only.

### Security

- Wrong-key lockout, now documented in docs/SECURITY-MODEL.md: 5 wrong keys per email and client IP address cause a 30 second lockout that doubles per further failure up to 15 minutes (30 wrong keys per email across all addresses start the same schedule). Login answers 429 `throttled` with `Retry-After`, passkey login shares the counters, and behind a reverse proxy all clients share the proxy's address.
- Passkey login no longer trusts the PRF output alone. A valid signed WebAuthn assertion on a single-use challenge is required first, and failures share the wrong-key lockout. Passkeys from earlier development builds have no public key and must be added again.
- Vault encryption is mandatory: the key is stretched with scrypt and data is sealed with AES-256-GCM.
- Each account has a random master secret that the key (or a passkey) unwraps, with recovery codes as a fallback.
- Requests that change data require an `X-Termiyou` header, and the WebSocket checks its origin, which blocks cross-site requests.
- Optional `TERMIYOU_ALLOWED_HOSTS` host allowlist returns 403 for other `Host` headers (DNS-rebinding protection).

### Fixed

- SFTP file names were not visible in the list because the Name column collapsed.
- Double-clicking a folder in the SFTP browser did not open it.
