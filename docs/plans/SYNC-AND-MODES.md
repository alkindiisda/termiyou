# Plan: capabilities, S3 sync and joining a vault

Status: implemented in the code, not yet built and tested on devices. The user guide is [SYNC.md](../SYNC.md). This page records the design and what it leaves out.

## 1. Goals

1. One vault on several devices (phones, desktops) without running a server, through a bucket the owner controls.
2. A new device joins by scanning a QR code, opening a link or opening a file, with no retyping of bucket details.
3. The UI shows only what works. If a feature is not set up, its buttons are hidden and the Settings page says what is missing.

## 2. Decisions

- **Email stays everywhere.** Every account is still an email address plus the encryption key, in the server, the desktop apps and the mobile apps. The email is the account name in the bucket (`<prefix>/users/<email>/...`).
- **The server is unchanged.** `TERMIYOU_STORAGE=s3` and several instances keep working as described in [SERVER.md](../SERVER.md). App sync is a separate setting inside the apps.
- **The device must be online to unlock while syncing.** With sync on, the account list and vault live in the bucket. At start-up, if the bucket cannot be reached or its settings cannot be read, the app falls back to its local copy and says so in the sync status. That copy may be behind the other devices.

## 3. Out of scope

These were considered and are not part of this design:

- Personal identity without an email address.
- An offline-first local cache that keeps working and syncs later.
- A separate workspace (open tabs) per device. The workspace is part of the vault, so it is synced like everything else.
- Signing in to a Termiyou server from inside an app.
- Using a desktop as a hub that other devices connect to.

## 4. Capabilities

`GET /api/auth` and `GET /api/info` return a `capabilities` object. Everyone gets:

| Field | Meaning |
|---|---|
| `emailVerification` | Sign-up asks for an emailed code. |
| `guestSharing` | Sharing is configured (Resend key, sender, public URL, site password). |
| `joinFresh` | An app with sync support, no account yet, so it may join a synced vault (first launch **Connect it**). |

Administrators also get `missing` (`email`, `publicUrl`, `sitePassword`), `storage` (kind and description), `syncAvailable` and `syncTarget` (the bucket name). No secret is ever in the object.

The UI follows these flags:

- Sharing buttons (host card, right-click menu, host editor, the Shares section) appear only when `guestSharing` is true. An administrator sees a **Guest sharing is off** line in Settings that names the missing items.
- The sign-up form says **Sign up** instead of asking for an email code when `emailVerification` is false.
- The Sync section and sidebar badge appear only for administrators when `syncAvailable` is true (the apps).
- **Scan code** appears only in the Android and iOS apps (`nativeScan` in `web/js/native.js`).

## 5. S3 sync

Settings, Sync takes a bucket, folder (prefix), region, endpoint, access key and secret. Presets fill the endpoint for AWS S3, Cloudflare R2, Backblaze B2 and MinIO.

1. **Test connection** reads, writes (with a conditional request where the service supports it) and deletes a throw-away object under the folder. It passes on a service that refuses conditional requests, which then get plain overwrites, see [SYNC.md](../SYNC.md#7-security-notes).
2. **Turn on sync** refuses a bucket that already holds accounts (`remote-has-data`, use Join instead). For an empty bucket it copies the vaults and key files and then the account index into it, each only if it does not exist yet (index last, so an interrupted copy is not mistaken for a complete one), then switches the app to that bucket.
3. The settings, including the secret, go to `sync.json` in the app data folder with owner-only permissions. No API returns them.
4. The app signs everyone out once after turning sync on, joining or stopping, and the UI shows the login again.
5. **Stop syncing** copies the bucket data over the local files first, so the device keeps a full copy, then returns to local storage. The bucket is left as is.

Recordings are not copied or synced.

## 6. Joining

**Add a device** on a synced device asks for the encryption key (or a biometric check that fills it) and shows the join code as a QR code, a link and a file. The code is `termiyou-join:1:<base64url>` and holds the bucket settings, access keys and the account email. It is encrypted with AES-256-GCM under an scrypt key derived from the account key, so it is useless without that key.

On the new device:

- **First launch**: the sign-up screen shows **Connect it** when `joinFresh` is true. Scan, paste or open the code, enter the key, and the device opens the shared vault. It needs no account and keeps no backup because it has no data.
- **Later**: Settings, Sync, **Connect to a synced vault**. The preview shows the bucket, service and folder first. If this device already has data, the person chooses **Use the synced vault** (this device's data is saved to a backup file first) or **Merge**.

## 7. Merge rules

Merge combines this device's vault with the bucket's and never deletes anything. Running it twice gives the same result.

| Item | Matched by |
|---|---|
| Same id | The newer `UpdatedAt` wins, local wins a tie. |
| Hosts | Address, port and user name. |
| SSH keys | Fingerprint. |
| Identities, snippets, groups, port forwards | Label. |
| Shares | Token hash. |
| Known hosts | Host and fingerprint. Same host with a different key of the same type keeps both entries and flags them as a conflict. |
| History | Id, ordered by start time. |
| Command history | Command and host. The higher count and later last-used time win (max, not sum, so it stays idempotent). |

Settings and the saved workspace (open tabs, SFTP panes) come from the bucket. This device's workspace is used only when the bucket has none. References to a dropped duplicate are rewritten to the kept entry. Merge needs the typed key to open both accounts.

## 8. Bucket name display

- The bucket name, service (endpoint host, or Amazon S3) and folder are shown to administrators in the sidebar badge, Settings, the join preview and the QR caption. The badge shows `Synced . bucket` and cuts a long name with an ellipsis. The full text is in its tooltip.
- Access key and secret are never displayed and never returned by the API. The secret field is empty when the form is reopened.
- Non-administrators and signed-out devices see no bucket name.

## 9. Not verified

The Kotlin and Swift scanner code and the Android and iOS builds have not been compiled or run. See the checklist at the end of [SYNC.md](../SYNC.md).
