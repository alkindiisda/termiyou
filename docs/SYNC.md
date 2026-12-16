# Sync between devices

The Termiyou apps (Windows, macOS, Linux, Android, iOS) can keep one vault on all your devices through a bucket you own. Everything is encrypted with your key on the device before it is uploaded, so the storage service only sees ciphertext. No Termiyou server is needed.

Servers use a different setting: see [Multiple instances and sync](SERVER.md#multiple-instances-and-sync). The design is in [plans/SYNC-AND-MODES.md](plans/SYNC-AND-MODES.md).

Accounts still use an email address plus your encryption key, as everywhere else in Termiyou. The device must be online to unlock while sync is on.

## 1. Create a bucket

Create a private bucket (no public access) and an access key that is limited to it. Any S3-compatible service works.

| Service | Endpoint | Region | Notes |
|---|---|---|---|
| AWS S3 | leave empty | the bucket's region, for example `eu-west-1` | Create an IAM user with the policy below and an access key. |
| Cloudflare R2 | `https://<account id>.r2.cloudflarestorage.com` | `auto` | Create an API token with Object Read and Write on the bucket. |
| Backblaze B2 | `https://s3.<region>.backblazeb2.com` | the region in the endpoint, for example `us-west-004` | Create an application key restricted to the bucket. |
| MinIO | `https://minio.example.com` | `us-east-1` unless you set another | Path-style addressing is used. Use https. |

In Termiyou open **Settings, Sync**, pick the provider, fill in bucket, folder (default `termiyou/`), access key and secret, and choose **Test connection**. The test reads, writes (with a conditional request where the service supports it, see section 7) and deletes a throw-away object under the folder, then reports what failed if anything. **Turn on sync** is available after a successful test.

Once the app can reach the bucket it works like a Termiyou server on it (TERMIYOU_STORAGE=s3): the same `users.json` account list and `users/<email>/` folders, the same sign-up, login and administrator rules. The only difference is where the settings come from: a server reads them from its environment, an app gets them here or from a code.

- **Empty folder**: this device's accounts are uploaded and the first account is the administrator.
- **Folder with accounts**: this device joins it like another server, and its account is added as a user. An email that already has an account in the bucket must use **Connect a device** with a code from a device that uses it, to merge both (section 3).
- **A key for your own folder only** (`users/<your email>/`, see section 9): Test connection detects it, and the device uses that folder as your account.

## 2. Minimal bucket policy

Termiyou needs these four actions on the folder you choose, and nothing else. Example for AWS, with bucket `my-termiyou-bucket` and folder `termiyou/`:

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Action": ["s3:GetObject", "s3:PutObject", "s3:DeleteObject"],
      "Resource": "arn:aws:s3:::my-termiyou-bucket/termiyou/*"
    },
    {
      "Effect": "Allow",
      "Action": "s3:ListBucket",
      "Resource": "arn:aws:s3:::my-termiyou-bucket",
      "Condition": { "StringLike": { "s3:prefix": ["termiyou/*"] } }
    }
  ]
}
```

Attach it to the IAM user whose key you give Termiyou. R2, B2 and MinIO have equivalent per-bucket or per-prefix key scopes. Block public access on the bucket.

## 3. Add a device

On a device that syncs, open **Settings, Sync, Add a device**. Enter your encryption key (or use fingerprint or face unlock, which fills it). Termiyou shows the join code three ways:

- a **QR code** to scan,
- a **link** to copy and paste (`termiyou-join:1:...`),
- a **file** to save and open on the other device.

On the new device:

- **First launch**: on the sign-up screen choose **Connect it**. Scan the QR code (Android and iOS apps), paste the link or open the file, check the bucket name shown, enter your key and you are in.
- **Already has an account**: **Settings, Sync, Connect to a synced vault**. After the preview you choose:
  - **Use the synced vault**: this device switches to the bucket. A backup of its own data is saved to your Downloads folder first.
  - **Merge**: this device's data and the bucket's are combined, see below. You must type the key of both accounts if they differ.

Scanning asks for camera permission only when you tap **Scan code**. Desktop apps and browsers have no scanner, so use the link or the file there. Everyone is signed out once when sync is turned on, joined or stopped, so log in again with the key of the synced vault.

## 4. How merging works

Merge never deletes anything and gives the same result if repeated.

- Entries with the same id: the one edited last wins, this device wins a tie.
- Entries that are the same thing under different ids are joined: hosts by address, port and user name, SSH keys by fingerprint, identities, snippets, groups and port forwards by label, shares by token hash. References to the dropped entry are updated.
- Known hosts are matched by host and fingerprint. A different key of the same type for one host is kept next to the first and flagged as a conflict. A flagged key is not trusted: the next connection to that host asks you to accept the key shown, and accepting replaces both entries.
- History is combined and ordered by start time. Command history keeps the higher count and the later last-used time.
- Settings and the saved workspace (open tabs, SFTP panes) come from the bucket, so joining does not replace the other device's tabs. This device's workspace is used only if the bucket has none.
- A join code is for one account. Joining with a code for a different account than the one you are signed in to is refused, so no local account is left out of the merge.

## 5. Where the bucket name appears

Administrators see the bucket name, the service and the folder in the sidebar badge (phone: the Settings header), in Settings, in the join preview and under the QR code. Check it in the join preview before you enter your key. The access key and secret are never shown and never returned by the API, and the secret field is empty when you reopen the form. Signed-out devices and other users see no bucket name.

## 6. Stop syncing

**Settings, Sync, Stop syncing** copies the bucket's data to this device, returns to local storage and signs you out once. Accounts that exist only on this device stay listed. The bucket and the other devices are not touched.

## 7. Security notes

- The vault and keys are encrypted with your key on the device. The bucket holds only ciphertext and an account list (email addresses).
- The join code holds the bucket's access key and secret, encrypted with AES-256-GCM under a key derived from your encryption key with scrypt. Someone who has the code but not the key cannot read it. Treat the QR code and link as secrets anyway, do not post them, and close the dialog when done.
- The access key and secret are stored in `sync.json` in the app data folder with owner-only (0600) permissions, never in the vault, logs or API responses.
- Anyone who gets the access key can read the ciphertext, overwrite it or delete it. Limit the key to the bucket and folder with the policy above, and turn on bucket versioning so that an overwrite can be undone. If a key leaks, create a new one, then stop and turn on sync again, or join again with the new settings. Revoke the old key.
- The join routes on a fresh install are open to whoever can reach the server, and a code names the bucket endpoint the server will contact. The app's launch token protects them in the embedded apps. Do not expose a fresh server with sync enabled to untrusted networks, and restrict the endpoints if these routes are ever exposed beyond that gate.
- Turning on sync writes each account's vault, keys and the account list only if they do not exist yet, so a bucket another device filled in the meantime is not overwritten. The account list is written last, so a bucket without it still counts as empty.
- Writes use conditional requests (`If-Match` on the ETag, `If-None-Match: *` for new files), so two devices saving at once cannot silently overwrite each other.
- **Services without conditional writes**: if the service refuses conditional requests (for example it answers `501 NotImplemented`), Termiyou notes it in its log and from then on writes without the condition. Two things follow. Two devices saving at once can overwrite each other (the last write wins, so keep versioning on), and the create-only upload of "Turn on sync" becomes a plain overwrite, so it no longer protects a bucket another device filled. **Test connection** still passes on such a service, so check the provider's documentation. AWS S3, Cloudflare R2 and MinIO support conditional writes, check other services before relying on them.
- **Interrupted "Turn on sync"**: if the upload stops half way (network loss, app closed), the vault and key files of some accounts are already in the bucket but the account list is not. Trying again then fails with "another device just filled this bucket and folder: join it with a code from that device, or pick an empty folder". If no other device uses that folder, delete the `users/` folder under your folder in the bucket (for example `termiyou/users/`), or choose another empty folder, and turn on sync again. If another device really did fill it, join with its code instead.
- **Join codes can name any endpoint**: a join code holds the bucket endpoint, and the app contacts it. Only join with a code you made yourself on your own device, and check the bucket name in the preview.
- Recordings are not synced.

## 8. Build and device checklist

The Go and web parts are tested. These have not been built or run:

- Android: `.\scripts\build.ps1 android`, install the APK, then check that **Scan code** asks for the camera only on tap, scans the QR code from another device, handles a denied permission with a message, and that Cancel returns without an error.
- iOS: build the app in Xcode (see [BUILD.md](BUILD.md)), check the camera prompt text, scanning, Cancel and a swipe down to close.
- Desktop (Windows, macOS, Linux): turn on sync, add a device with the link and the file, and join from the first-launch screen.
- Two devices on a real bucket for each provider you use: sync a change, merge two vaults, stop syncing.
- The layout of the Sync section on a 390 px wide phone and on desktop.

## 9. Share the bucket with friends

On Amazon S3 the bucket owner can invite people as accounts of the bucket, exactly like accounts on a server: they are listed in `users.json`, appear in **Settings, Users**, and keep their data in `users/<their email>/`. A Termiyou server pointed at the same bucket treats them as normal accounts.

The only difference from a server is the key. Instead of the bucket key, each friend gets an AWS key that only opens their own folder, so they never see the bucket key or any S3 settings:

- **What a friend's key can do**: read, write and delete objects in `users/<their email>/`, and list that folder. It cannot list the bucket, read `users.json` (which holds every email address) or open anyone else's folder. Their app therefore keeps a one-account list in their folder (`account.json`).
- **Encryption**: a friend's vault, keys and recordings are encrypted on their device with their own key, the same as yours. Someone with full access to the bucket, you included, sees only ciphertext; one person's encryption key cannot open anyone else's data. Folder names and `users.json` show email addresses, as on a server.

### Set it up

1. Turn on sync on your device as in section 1, with a bucket on Amazon S3 and a key for the whole folder.
2. In AWS, create an IAM user for Termiyou to manage friends with, with the policy below (replace `123456789012`), and an access key for it.
3. In Termiyou open **Settings, Sync, Friends** and enter that access key. Termiyou checks it and stores it only in your encrypted vault, never in a file, a log or an API answer.
4. Choose **Invite a friend** and enter their email. Termiyou adds the account to `users.json` (like a sign-up), creates an IAM user `termiyou-friend-<hash>` under the path `/termiyou/` with a policy for `users/<their email>/` only and its access key, and shows an invite as a QR code, link or file with a one-time password. Send the invite and tell the password separately (for example by phone).
5. Your friend installs Termiyou, chooses **Connect it** on the first screen (or **Settings, Sync, Connect a device**), opens the invite and types the password, then chooses their own encryption key. A new AWS key can take a minute to start working; if the invite says the key does not work yet, try again shortly.
6. Your friend adds their other devices with **Settings, Sync, Add a device** on their own device, as in section 3.

Someone who got a folder key another way can also type the bucket and key in **Set up sync**: the app detects that the key opens only `users/<their email>/` and uses it.

### Remove, disable and delete

- **Remove** in the Friends list, or **Disable** in Settings, Users: the friend's access key, policy and IAM user are deleted, so their apps can no longer reach the bucket, and the account is disabled. Their data stays.
- **Delete** in Settings, Users: as above, and their folder is deleted, as on a server.
- **Invite** the same email again to give the account a new key (it is enabled again). On a new install they log in with their existing encryption key.

### IAM policy for the managing key

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "ManageFriendUsers",
      "Effect": "Allow",
      "Action": [
        "iam:CreateUser", "iam:DeleteUser",
        "iam:PutUserPolicy", "iam:DeleteUserPolicy",
        "iam:CreateAccessKey", "iam:DeleteAccessKey", "iam:ListAccessKeys"
      ],
      "Resource": "arn:aws:iam::123456789012:user/termiyou/*"
    },
    {
      "Sid": "ListFriendUsers",
      "Effect": "Allow",
      "Action": "iam:ListUsers",
      "Resource": "*"
    }
  ]
}
```

This key can only manage users under `/termiyou/`, but it can give those users any permission, so keep it as safe as your bucket key. To rule that out, create a managed policy (for example `termiyou-friends`) that allows only `s3:GetObject`, `s3:PutObject`, `s3:DeleteObject` on `arn:aws:s3:::<bucket>/<folder>users/*` and `s3:ListBucket` on the bucket, enter its ARN as the **permissions boundary** in Termiyou, and add this condition to the `CreateUser` and `PutUserPolicy` actions (put them in their own statement) so the managing key cannot create a friend user without it:

```json
"Condition": { "StringEquals": { "iam:PermissionsBoundary": "arn:aws:iam::123456789012:policy/termiyou-friends" } }
```

Friends need a bucket on Amazon S3, because the keys are created with AWS IAM. On R2, B2 or MinIO, create a key limited to `<folder>users/<email>/` yourself and give it to the person: their app detects it in **Set up sync**.