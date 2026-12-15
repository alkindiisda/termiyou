# Running the server

How to run the Termiyou server (the web edition), configure it, run it in Docker, install it as a PWA, and use S3 storage with several instances. For the standalone apps see [APPS.md](APPS.md).

## Run

```sh
# Linux, macOS, WSL, Git Bash
go build -o termiyou .
./termiyou                 # http://127.0.0.1:8000, then sign up in the browser
```

```powershell
# Windows PowerShell
go build -o termiyou.exe .
.\termiyou.exe             # http://127.0.0.1:8000
```

Termiyou serves many users from one process, with no database, with both `file` and `s3` storage. Every account signs in with an **email address** and its own encryption key. The first account can be created from any address and becomes the administrator, so create it before you share the address. After that anyone who can reach the server can sign up, unless sign-up is closed. When email is configured (`RESEND_API_KEY` and `TERMIYOU_MAIL_FROM`), every sign-up, including the first, must confirm a 6-digit code mailed to the address before choosing a key. With `file` storage each account gets its own folder named by its email (`data/users/<email>/`). With S3, every instance (a local one and a server) that points at the same bucket and prefix serves the same accounts and data.

### Configuration

Termiyou is configured with environment variables. Put them in the real environment, or in a `.env` file in the working directory (or the file named by `TERMIYOU_ENV_FILE`). The file holds `KEY=VALUE` lines; blank lines, `#` comments, leading spaces, an `export ` prefix and single or double quotes around values are accepted. A variable that is already set in the real environment wins over the file. Every variable is optional, so Termiyou starts without any configuration. [.env.example](../.env.example) lists every variable with dummy values and comments: copy it to `.env` and uncomment what you need.

```sh
# .env
TERMIYOU_ADDR=127.0.0.1:8000
TERMIYOU_PASSWORD="a long site password"
RESEND_API_KEY=re_xxx
TERMIYOU_MAIL_FROM="Termiyou <noreply@example.com>"
TERMIYOU_PUBLIC_URL=https://termiyou.example.com
```

The flags `-addr` and `-data` override `TERMIYOU_ADDR` and `TERMIYOU_DATA`. `-version` prints the version and exits. Keep `.env` out of version control and out of the Docker image (`.gitignore` and `.dockerignore` list it). Changes need a restart.

| Variable | Default | Purpose |
|---|---|---|
| `TERMIYOU_ENV_FILE` | `.env` | Path of the env file to load. Set it in the real environment, not inside a file. A missing `.env` is ignored, but a named file that cannot be read stops the server. |
| `TERMIYOU_ADDR` | `127.0.0.1:8000` | Listen address. |
| `TERMIYOU_DATA` | `data` | Data root directory. A value ending in `.json` (the old `data/vault.json`) is treated as the legacy vault file and its directory is the root. |
| `TERMIYOU_STORAGE` | `file` | `file` or `s3`. With `s3` the bucket is required, otherwise the server refuses to start. Any other value also stops the server. |
| `TERMIYOU_S3_BUCKET` | (none) | S3 bucket. |
| `TERMIYOU_S3_PREFIX` | `termiyou/` | Key prefix inside the bucket. All instances must use the same one. |
| `TERMIYOU_S3_KEY` | (none) | Object key of the old single-user vault, used only to migrate it into the first account. |
| `TERMIYOU_S3_REGION` | `AWS_REGION`, else `us-east-1` | S3 region. |
| `TERMIYOU_S3_ENDPOINT` | (none) | Endpoint of an S3-compatible service, for example `https://minio.local:9000`. |
| `TERMIYOU_S3_PATH_STYLE` | off | `1` or `true` for path-style addressing (MinIO and similar). |
| `AWS_REGION` | (none) | Fallback for `TERMIYOU_S3_REGION`. |
| `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY` | (none) | S3 credentials. |
| `AWS_SESSION_TOKEN` | (none) | Optional S3 session token. |
| `TERMIYOU_SYNC_INTERVAL` | `15s` | S3 only: how often to check for changes made by other instances (a Go duration such as `15s` or `1m`; `0` disables; an invalid value stops the server). |
| `TERMIYOU_RECORDINGS` | `<data>/users/<email>/recordings` (S3: `<data>/recordings/<email>`) | When set, each account gets the subdirectory `<dir>/<email>`. |
| `TERMIYOU_PASSWORD` | (none) | Optional site password in front of everything (login, sign-up and the app). |
| `TERMIYOU_SIGNUP` | `open` | `closed` stops new sign-ups. The first account can still be created. |
| `TERMIYOU_MAX_USERS` | `100` | Maximum accounts. `0` means unlimited. A value that is not a number stops the server. |
| `TERMIYOU_USER_SERVER_ACCESS` | off | `1` lets non-admin users use the "Local" SFTP pane and port forwards, which run on the server machine. Admins always can. |
| `TERMIYOU_LOCAL_PEERS` | off | `1` enables the "Local" SFTP pane, which browses and changes the files of the machine (or container) running Termiyou. Limited to admins unless `TERMIYOU_USER_SERVER_ACCESS` is on. |
| `TERMIYOU_ALLOWED_HOSTS` | (none) | Comma-separated host names (for example `mypc.local`). When set and no site password is set, other `Host` headers get 403 (DNS-rebinding protection); IP addresses, loopback and the public URL host are still accepted. |
| `TERMIYOU_PUBLIC_URL` | (none) | Base URL used in guest invitation links. Must be https unless the host is loopback. An invalid value is logged and turns guest sharing off. |
| `RESEND_API_KEY` | (none) | Resend API key for sign-up verification codes and guest sharing emails. With it (and the sender) new accounts must confirm their email. |
| `TERMIYOU_MAIL_FROM` | (none) | Sender, for example `Termiyou <noreply@yourdomain.com>`. The domain must be verified in Resend. |

Settings are not editable in the web UI. `TERMIYOU_VAULT_KEY` no longer exists: keys are typed per user in the browser, so the server holds no vault key at startup.

## Docker

The image is a static binary on Alpine, runs as a non-root user (uid 10001), listens on `0.0.0.0:8000` and keeps everything in the `/data` volume (accounts, vaults, known hosts, recordings).

```sh
docker build -t termiyou .
docker run -d --name termiyou \
  -p 127.0.0.1:8000:8000 \
  -v termiyou-data:/data \
  termiyou
# or: docker compose up -d
```

- **First account**: whoever signs up first becomes the administrator, so create it right after the first start, before the port is reachable by others.
- **Data**: use a named volume or a bind mount that uid 10001 can write (`chown 10001 dir`). Bind mounts owned by root make the server fail to write.
- **Configuration**: the image sets `TERMIYOU_ADDR=0.0.0.0:8000` and `TERMIYOU_DATA=/data` as defaults (no CMD flags), so both can be overridden with env. Pass other variables with `-e`, `--env-file .env`, or the `env_file:` (default) or `environment:` keys of `docker-compose.yml`; use one of the two keys, because `environment:` entries override `env_file:`. The `.env` file is not copied into the image. Keep `/data` on the volume.
- **Reverse proxy**: terminate https at the proxy and set `TERMIYOU_PUBLIC_URL` to your domain for invitation links. Any `Host` is accepted unless `TERMIYOU_ALLOWED_HOSTS` is set.
- **Scope**: the "Local" SFTP pane and port forwards act inside the container, not on the Docker host. Forwards bind inside the container too, so publish extra ports yourself if you need them.
- **Health**: the image has a `HEALTHCHECK` on `GET /api/auth`.

## Install as an app (PWA)

Termiyou ships a web app manifest and a service worker, so browsers can install it as a standalone window. It needs `https` or `localhost` (`127.0.0.1` also works).

- **Desktop Chrome or Edge**: use the install icon in the address bar, or the menu, **Install Termiyou**.
- **Android Chrome**: menu, **Install app** or **Add to Home screen**.
- **iOS Safari**: Share, **Add to Home Screen**.

The service worker caches only the static app shell (the HTML, CSS, JavaScript, xterm files and icons). `/api/`, `/ws/` and guest links (`/g/`) and every non-GET request always go to the network and are never cached. Offline, the app opens its shell but cannot sign in or connect. To update, load a new version of the server and reload twice: the worker fetches changed files in the background and the cache name in `web/sw.js` (`VERSION`) controls when old caches are dropped. The icons are SVG. Chromium installs with them. iOS prefers PNG icons for the home screen, so add `icon-192.png` and `icon-512.png` to `web/icons/` and the manifest if your iOS icon looks plain.

## S3 (load your data anywhere)

All account data is stored as encrypted objects, so any machine pointed at the same bucket and prefix serves the same users. S3 only sees the account list and encrypted envelopes.

Set `TERMIYOU_STORAGE=s3`, `TERMIYOU_S3_BUCKET`, optionally `TERMIYOU_S3_PREFIX` (default `termiyou/`), `TERMIYOU_S3_REGION`, `TERMIYOU_S3_ENDPOINT` and `TERMIYOU_S3_PATH_STYLE=1` for S3-compatible services (MinIO, R2, ...), and the credentials `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY` (`AWS_SESSION_TOKEN` optional), then restart Termiyou. `TERMIYOU_S3_KEY` is only used to migrate an old single-user vault.

The IAM policy needs `s3:GetObject`, `s3:PutObject` and `s3:DeleteObject` (deleting a user, a recording or retiring the legacy vault) and `s3:ListBucket` on the prefix (listing recordings, removing a user). See **Multiple instances and sync** below for how concurrent edits are handled.

Servers sync through the shared bucket described below. The desktop and mobile apps have their own sync setting with a join flow, see [Sync between devices](SYNC.md).

## Multiple instances and sync

Point several Termiyou instances (for example one on your laptop and one on a server) at the same S3 bucket and the same S3 prefix. They then share accounts, vaults and recordings. All instances must use the same prefix. An account created on one instance can log in on the others with the same email and key.

- **How fast**: each instance checks the account list and every open vault every sync interval (default `15s`; `0` turns the background check off). The browser asks for the vault version every 20 seconds while the page is visible and reloads the lists when it changed. It waits while a dialog or the edit panel is open, and open terminals are not touched. Login, sign-up and the admin user list always look at the latest account list first.
- **Concurrent edits**: saves are conditional (`If-Match` on the object's ETag, `If-None-Match: *` for new objects). When another instance saved first, Termiyou reads the new copy, applies the edit again and retries (up to 5 times), so edits made at the same time on two instances are merged instead of one overwriting the other. This covers the account list, each vault and each `keys.json` (changing a key on one instance while recovering on another reports an error and asks you to retry). S3-compatible services that do not support conditional writes answer `501`; Termiyou then logs a notice once and falls back to last write wins.
- **Accounts**: a user disabled or deleted on one instance loses their sessions on the others at the next sync, and the account runtime (forwards, SFTP, guest sessions) is closed there. Revocation is therefore delayed by up to the sync interval, and with the sync interval set to `0` an already logged-in session keeps working on other instances until it ends or the process restarts (new logins are refused immediately).
- **Soft limits across instances**: the "first account becomes administrator" decision, the maximum accounts count and the sign-up rate limit are checked per instance. Two empty instances that sign up at the same moment can each create an administrator, and the user limit can be exceeded by about one account per instance. Create the first account on one instance before starting the others.
- **Recordings**: a recording is written to the local recordings directory while the session runs and uploaded (still encrypted) to `<prefix>users/<email>/recordings/<id>.cast` when it ends. The upload is retried up to 4 times before the recording is marked in the history; if every attempt fails it is logged and the recording stays playable on the instance that made it only. Replaying a recording that another instance made downloads it into the local directory first. Deleting a recording, clearing the logs, the retention setting and deleting an account also remove the objects in S3. The local directory is only a cache.
- **Not shared**: login sessions, wrong-key lockouts, guest sessions, port forwards, SFTP connections and open terminals live in the memory of one instance. Each instance needs its own login.
- **First account**: create it on one instance. Other instances pick it up from S3.
- **File storage** keeps one folder per email under the data directory and is not synced between machines. Two processes on the same data directory notice each other's changes when they read or save, but there is no background sync.
