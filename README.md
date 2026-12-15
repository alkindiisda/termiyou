<div align="center">

<img src="docs/assets/logo.svg" alt="Termiyou logo" width="96" height="96">

# Termiyou

**Your SSH workspace in the browser or as an app. Self-hosted, encrypted at rest.**

Hosts, terminals, SFTP, port forwarding and session replay. One Go binary with no database, or a standalone app for Windows, macOS, Linux, Android and iOS.

[![CI](https://github.com/alkindiisda/termiyou/actions/workflows/ci.yml/badge.svg)](https://github.com/alkindiisda/termiyou/actions/workflows/ci.yml)
[![codecov](https://codecov.io/gh/alkindiisda/termiyou/graph/badge.svg)](https://codecov.io/gh/alkindiisda/termiyou)
[![Codacy Badge](https://app.codacy.com/project/badge/Grade/4274192865df4b13a068fc2a53cce821)](https://app.codacy.com/gh/alkindiisda/termiyou/dashboard?utm_source=gh&utm_medium=referral&utm_content=&utm_campaign=Badge_grade)
[![Release](https://img.shields.io/github/v/release/alkindiisda/termiyou?include_prereleases)](https://github.com/alkindiisda/termiyou/releases)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white)](go.mod)
[![Docker](https://img.shields.io/badge/Docker-ready-2496ED?logo=docker&logoColor=white)](docs/SERVER.md#docker)
[![PRs welcome](https://img.shields.io/badge/PRs-welcome-brightgreen.svg)](CONTRIBUTING.md)
[![Security policy](https://img.shields.io/badge/security-policy-informational.svg)](SECURITY.md)

<img src="docs/assets/terminal-demo.svg" alt="Animated terminal tab on the sample host web-01: shell output, then the autocomplete popup suggests sudo systemctl status nginx (drawn from the real UI with sample data)" width="760">

</div>

## Why Termiyou

- **Own your data.** Everything is encrypted with your key (AES-256-GCM) before it is stored. The server never stores the key.
- **No backend, no database.** Data is encrypted files on local disk or in an S3-compatible bucket (AWS S3, Cloudflare R2, Backblaze B2, MinIO).
- **Sync all devices and OS.** Apps sync through your own bucket with an encrypted QR code or link. Browser users sync by signing in to the same server.
- **Use it anywhere.** In any browser, as a PWA, or as a standalone app that needs no server. Split panes: two terminals side by side, and dual-pane SFTP.
- **Simple login.** Email and key, with passkeys in browsers and fingerprint, face or Windows Hello unlock in the Android, iOS and Windows apps.
- **A complete SSH toolbox.** Terminals, SFTP, keychain, snippets, jump hosts, port forwards, known hosts and session replay.
- **Simple to run.** One binary or one Docker container. Files or S3 for storage, no database.
- **Built for sharing.** Separate accounts, an administrator, and time-limited guest links that never show credentials. Guest sharing is available on a web server only (needs email and a public https address).

## Screenshots

<table>
  <tr>
    <td colspan="2"><img src="docs/assets/ui-overview.svg" alt="Hosts view: tab bar with Vault, SFTP and two terminal tabs, sidebar, search, tag chips, three groups and host cards with status dots"></td>
  </tr>
  <tr>
    <td width="72%"><img src="docs/assets/sftp.svg" alt="SFTP tab with two panes: web-01 in /var/www/app with a selected release archive, and nas in /srv/backups/web-01"><br><sub>Dual-pane SFTP: copy between hosts, upload, download, edit.</sub></td>
    <td width="28%"><img src="docs/assets/mobile.svg" alt="The Hosts view at phone width, as in the Android and iOS apps"><br><sub>The same UI on a phone.</sub></td>
  </tr>
</table>

<sub>Drawn from the real UI with sample data (`node tools/screenshots/illustrations.js`). The hosts use documentation IP ranges.</sub>

## Quick start

**Server, from source** (needs [Go](https://go.dev/dl/) 1.21 or newer):

```sh
git clone https://github.com/alkindiisda/termiyou.git
cd termiyou
go run .                   # open http://127.0.0.1:8000 and sign up
```

**Server, with Docker:**

```sh
docker compose up -d       # http://127.0.0.1:8000
```

The first account becomes the administrator, so create it before others can reach the server.

**Standalone app** (no server, one account per install):

```powershell
.\scripts\build.ps1                     # Windows: builds dist\windows\termiyou-desktop.exe
```

```sh
bash scripts/build.sh                   # Linux or macOS: builds the desktop app in dist/
bash scripts/build.sh android           # Android APK (needs the Android SDK)
```

Status: only the Windows app has been built and run. The Android app was built once, before later changes, and the macOS, Linux and iOS apps have never been built. Requirements for each platform are in [Build from source](docs/BUILD.md).

## How it works

<p align="center"><img src="docs/assets/architecture.svg" alt="Architecture diagram: no backend or database; browser or app with built-in server, one Termiyou binary, SSH hosts, local file or S3 storage with sync, passkey and biometric login, guest sharing on web server only" width="860"></p>

Your browser talks to the Termiyou server, and the server connects to your SSH hosts. The server stores only encrypted data, on disk or in S3. In the apps, the same server runs inside the app and only the app's window can reach it.

<p align="center"><img src="docs/assets/encryption-flow.svg" alt="Encryption flow: key, scrypt, unwrap master secret, AES-256-GCM, storage" width="860"></p>

Your key (or a passkey, or a fingerprint in the apps) unlocks a per-account secret, which encrypts everything saved for you. See [Encryption and security](docs/SECURITY-MODEL.md).

<p align="center"><img src="docs/assets/guest-share-flow.svg" alt="Guest sharing flow: share, emailed link, 6-digit code, shared host only" width="860"></p>

Share one host with someone for a limited time, without giving them the password or key. See [Guest sharing](docs/GUEST-SHARING.md).

## Features

- **Hosts and groups** with tags, colours, search, and quick connect (`ssh user@host -p 2222`).
- **Terminal tabs** with themes, snippets, split view, reconnect, and command autocomplete from your history.
- **SFTP** in two panes: copy between hosts, drag and drop, upload, download, rename, chmod and edit.
- **Keychain** to generate, import and install SSH keys, plus reusable identities.
- **Jump hosts** (up to 5 hops) and **port forwarding** (local, remote and SOCKS).
- **Known hosts** with trust on first use and a warning when a host key changes.
- **Logs** with encrypted session recording and replay.
- **Workspace restore**: your open tabs come back after a reload or on another machine.
- **Accounts**: sign-up, recovery code, passkeys, administrator user management.
- **Apps** for Windows, macOS, Linux, Android and iOS, with fingerprint, face or Windows Hello unlock.

Every feature in detail: [docs/FEATURES.md](docs/FEATURES.md).

## Documentation

| Guide | What it covers |
|---|---|
| [Running the server](docs/SERVER.md) | Run, every setting (`.env`), Docker, PWA install, S3 and several instances |
| [Desktop and mobile apps](docs/APPS.md) | How the apps work, data folders, biometric unlock, downloads, limits |
| [Build from source](docs/BUILD.md) | Build scripts, per-platform steps for Windows, Linux, macOS, Android and iOS, install warnings |
| [Accounts, storage and recordings](docs/ACCOUNTS.md) | Multi-user model, storage layout, session recording |
| [Encryption and security](docs/SECURITY-MODEL.md) | Encryption, passkeys, login lockout, security notes |
| [Sync between devices](docs/SYNC.md) | Bucket setup for AWS S3, R2, B2 and MinIO, the minimal policy, joining by QR code, merge rules, security |
| [Guest sharing](docs/GUEST-SHARING.md) | Setup, the guest flow and its security |
| [Features](docs/FEATURES.md) | Every feature in detail |
| [How Termiyou compares](docs/COMPARISON.md) | Comparison with other SSH tools, and where they are ahead |
| [Releasing](docs/RELEASING.md) | Versioning and cutting a release |

## FAQ

**Is it safe to put on the internet?** Use HTTPS, create the first account before exposing it, and consider closing sign-up or adding a site password. See [Security notes](docs/SECURITY-MODEL.md#security-notes).

**What if I lose my key?** Use the recovery code shown at sign-up. Without both, nobody can recover the data, not even the administrator.

**Why does login say "too many wrong keys"?** After 5 wrong keys, login pauses for 30 seconds, and longer after more failures (up to 15 minutes).

**Does it need a database?** No. Data is stored in files or S3.

**Can I run several instances?** Yes, with S3 storage and a shared prefix. See [Multiple instances and sync](docs/SERVER.md#multiple-instances-and-sync).

**Can I unlock with my fingerprint or face?** In the browser with a [passkey](docs/SECURITY-MODEL.md#passkey-unlock), and in the Android, iOS and Windows apps with [biometric unlock](docs/APPS.md#fingerprint-face-and-windows-hello-unlock).

**Is there a desktop or phone app?** Yes. It has the server built in and holds one account. Build it with the scripts above; there are no prebuilt downloads yet.

**Windows says "Windows protected your PC".** The app is not signed with a trusted certificate. Choose **More info, Run anyway**. See [Install warnings](docs/BUILD.md#install-warnings).


## Code scanning notes

CodeQL reports some alerts that are intended behavior for an SSH, SFTP and sync client. They are dismissed in GitHub with a reason, and listed here so you know what they are.

| Alert | Where | Why it is expected |
| --- | --- | --- |
| Command injection (`go/command-injection`) | `internal/app/keys.go` | The app runs commands on a host you chose, over your own SSH session. That is the purpose of the feature. |
| Request forgery (`go/request-forgery`) | `internal/store/backend.go` | Sync calls the S3-compatible endpoint you configure. On a shared server, restrict who can change sync settings, because a user could point it at internal addresses. |
| Path injection (`go/path-injection`) | `internal/app/sftp.go`, `internal/store/provider.go` | SFTP and local file browsing use paths you pick. The server runs with your own file permissions. |
| Weak hashing (`go/weak-sensitive-data-hashing`) | `internal/app/server.go` | SHA-256 only makes two values the same length for a constant-time comparison of the optional site password. Nothing is stored with it. Vault keys use a slow key derivation function. |
| Cookie `Secure` (`go/cookie-secure-not-set`) | `embedded/embedded.go` | The desktop app serves only on loopback over HTTP, and a `Secure` cookie would not be sent. The cookie is `HttpOnly` and `SameSite=Strict`. |
| Unpinned actions (`actions/unpinned-tag`) | `.github/workflows` | Actions are pinned by major version tag and updated by Dependabot. |

The cookie flags on logout were a real finding and are fixed.
## Contributing

Contributions are welcome. See [CONTRIBUTING.md](CONTRIBUTING.md) for setup, tests and the project layout, and [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md). Changes are listed in [CHANGELOG.md](CHANGELOG.md). Report vulnerabilities privately as described in [SECURITY.md](SECURITY.md).

## License

Termiyou is released under the [MIT License](LICENSE). Copyright (c) 2026 Al Kindi Isda.

## Acknowledgements

Termiyou stands on [xterm.js](https://xtermjs.org/) (MIT), [golang.org/x/crypto](https://pkg.go.dev/golang.org/x/crypto) (BSD-3-Clause), [pkg/sftp](https://github.com/pkg/sftp) (BSD-2-Clause) and [gorilla/websocket](https://github.com/gorilla/websocket) (BSD-3-Clause). The apps use [go-webview2](https://github.com/jchv/go-webview2) (MIT), [webview_go](https://github.com/webview/webview_go) (MIT), [golang.org/x/mobile](https://pkg.go.dev/golang.org/x/mobile) and [golang.org/x/sys](https://pkg.go.dev/golang.org/x/sys) (BSD-3-Clause), and AndroidX Biometric (Apache-2.0). Session recordings use the [asciicast v2](https://docs.asciinema.org/manual/asciicast/v2/) format.

Termiyou is an independent project. It is not affiliated with, endorsed by or derived from the code, logos or artwork of any commercial SSH client.
