# Accounts, storage and recordings

## Multi-user model

- **Accounts**: sign up with an email address and an encryption key of at least 12 characters. Log in with the same pair. Emails are lowercased, and only letters, digits and `. _ % + -` in the name part and a normal dotted domain are accepted, so the email is safe to use as a folder name. The account list is a small plaintext file (`data/users.json`) with emails, roles and random ids. The email is therefore visible as a folder name and in `users.json`; the contents of every folder stay encrypted. Each account also has a file with its master secret wrapped by the key and by the recovery code. Guest links use the random id, never the email.
- **Email verification**: when `RESEND_API_KEY` and `TERMIYOU_MAIL_FROM` are set, every sign-up, including the first, must first confirm a 6-digit code mailed to the address (valid 10 minutes, 5 attempts, then 30 minutes to finish sign-up). Without them there is no verification.
- **Isolation**: each user has a separate encrypted vault, known hosts, command history, recordings and shares. One user's requests can never read another user's data, and guessing another user's ids returns 404.
- **Roles**: the first account is the administrator. The administrator can list users, disable or enable them, and delete them (which removes their data) in **Settings, Users**. The administrator cannot read user data through the app or reset a key, and the last administrator cannot be removed. This is a cryptographic limit only: an administrator (and any user when server access for users is on) who can use the "Local" SFTP pane can read, replace or delete every file of the data directory, including other users' `keys.json` (which can be attacked offline) and the files of the server, including `.env`. Treat administrators as fully trusted, and do not enable server access for users you do not trust.
- **Recovery code**: sign-up shows a recovery code once. It can be saved as a file. If you forget your key, use **Forgot key** on the login screen with the email and recovery code to set a new key. A new recovery code is shown afterwards and the old one stops working. **Settings, Account** can change the key or generate a new recovery code. If you lose both the key and the recovery code, your data is lost and nobody can recover it.
- **Server access**: the "Local" SFTP pane and port forwards act on the machine running Termiyou. The "Local" pane is disabled unless `TERMIYOU_LOCAL_PEERS` is set. Only administrators can use them unless `TERMIYOU_USER_SERVER_ACCESS` is set. Regular users can still reach any SSH host through Termiyou, which means the server dials out on their behalf (see Security notes).
- **Limits**: port forwards and guest shares only work while the owner is logged in (the account runtime is closed when the last session ends or the account is disabled). Auto-start forwards start at the first login.
- **Existing single-user vault**: if `data/vault.json` exists, the first account created must enter its old key (an encrypted legacy vault is opened with that key, so it need not meet the 12 character minimum). The vault and recordings move into that account (the old file is renamed to `vault.json.migrated`, or the old S3 object is deleted) and the old key becomes the account's master secret. A legacy vault that was plaintext is encrypted during the move.

### Storage layout

```
data/users.json                         account list (emails, roles, random ids; no secrets)
data/users/<email>/vault.json          encrypted vault
data/users/<email>/keys.json           master secret wrapped by the key and the recovery code
data/users/<email>/recordings/*.cast   encrypted recordings
```

With S3 the same `users.json` and `users/<email>/...` objects live under the S3 prefix setting (default `termiyou/`), including `users/<email>/recordings/<id>.cast`. The old legacy vault key object is the legacy vault that is migrated into the first account. With S3 the local recordings directory is a cache of the recordings in the bucket.

In the [desktop and mobile apps](APPS.md#desktop-and-mobile-apps) the data folder has the same layout without the `data/` prefix, plus `port` (the saved loopback port) and, on Windows, `bio/` (keys sealed for Windows Hello unlock). The apps also keep `sync.json` there once sync is set up (see [Sync between devices](SYNC.md)).

`vault.json` is a single encrypted envelope (`termiyou-encrypted-v1`, AES-256-GCM, key derived with scrypt from the account's master secret) that is replaced atomically on every save. How files and S3 objects are written, retried and capped is described in [How the vault is stored](SECURITY-MODEL.md#how-the-vault-is-stored).

## Session recording

Every SSH terminal session is recorded (output only, with timing) and can be replayed from **Logs** with the Replay button. Recording and command history are on for new vaults. Vaults created before these features start with both off, so upgrading never begins capturing data silently. Enable them in Settings. The player has play and pause, 1x to 8x speed, a seek bar and restart. Keystrokes are not recorded, so typed passwords are not captured, although anything the remote side echoes is.

- Recordings are [asciicast v2](https://docs.asciinema.org/manual/asciicast/v2/) files named `<log id>.cast` in the user's recordings directory (default `data/users/<email>/recordings`, or `<recordings folder>/<email>`). They are separate from the vault, so the vault does not grow.
- Recording files are always encrypted with AES-256-GCM (keyed by the account master secret). Plain text recordings from older versions are encrypted when they are migrated into the first account. The old plaintext blocks are replaced by rename, not overwritten, so they may remain on disk until the filesystem reuses them. Use disk encryption or secure erase if that matters.
- Recordings are always local to the machine running Termiyou with file storage. With S3 storage they are also uploaded to the bucket (see Multiple instances and sync).
- Each recording stops at 20 MB. Deleting a log entry, clearing the logs, or using the delete button on a row removes the file.
- Settings, Session recording: turn recording on or off (on by default) and set how many days recordings are kept (0 keeps them until the log entry is removed).
