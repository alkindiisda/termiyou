# Guest sharing

The owner can share one saved host with a guest for a limited time without giving away any credentials. In the vault, open **Hosts**, choose **Share** on a host (card button, right-click menu, or the host editor) and fill in:

- the guest's email address,
- how long access lasts: 1 hour, 8 hours, 24 hours (default), 3 days or 7 days (the maximum),
- the permissions: Terminal and/or SFTP, with SFTP either read only (browse and download) or read and write.

The **Shares** section lists every share with its host, guest, permissions, remaining time and status (pending, active, expired, revoked). **Revoke** ends a share and disconnects the guest at once, **Delete** revokes and removes it.

## When the buttons appear

The sharing buttons (host card, right-click menu, host editor) and the **Shares** section appear only when guest sharing is set up. If it is not, they are hidden, and an administrator sees a **Guest sharing is off** line in Settings that lists what is missing (email, public URL, site password). The apps never show them, because they have no email sender.

## Setup

Guest sharing needs three variables to work: `RESEND_API_KEY` (from https://resend.com), `TERMIYOU_MAIL_FROM` (a domain verified in Resend, for example `Termiyou <noreply@yourdomain.com>`) and `TERMIYOU_PUBLIC_URL` (an https address guests can reach from the internet). Sharing stays disabled, and creating a share returns an error, if the key, sender or public URL is missing. Set `TERMIYOU_PASSWORD` as well when the server is reachable from the internet (see below). Restart after changing them. An invalid `TERMIYOU_PUBLIC_URL` is logged at startup and also leaves sharing disabled.

- The public URL must be https (plain http is accepted only for a loopback host in development). Put Termiyou behind a reverse proxy with TLS and forward WebSockets.
- The site password is strongly recommended, so that guests and strangers cannot reach the login and sign-up forms. The server does not enforce it: sharing works without it, but the administrator's **Guest sharing is off** line in Settings lists the site password among the missing items while sharing is off.
- The API key is only read from the environment, never stored in the vault, and is not returned by the API. If a key was ever pasted into a chat or ticket, rotate it in the Resend dashboard.

## Guest flow

1. The guest receives an email with a single-use link (`/g/<token>`). The email contains the link and expiry time only, no host address, user name or credentials.
2. Opening the link removes the token from the address bar and emails a 6-digit code to the same address.
3. After the guest enters the code, Termiyou shows only the shared host: a Terminal tab and/or a Files tab, plus the time left. When the share expires or is revoked the page shows "Access ended".

## Security notes

- Tokens look like `<user id>.<random>`, and only a SHA-256 hash of the random part is stored, in the owner's encrypted vault. A link only reaches its owner's data. The link works once, after the emailed code is confirmed.
- Codes last 10 minutes and allow 5 attempts. Requests are rate limited: 3 codes per link per hour and 20 requests per IP per hour. Behind a reverse proxy all requests may share one IP, so the per-IP limit then applies to all guests together.
- The guest cookie is HttpOnly and SameSite=Strict, and it is checked against the vault on every request. It grants nothing outside the guest endpoints (no vault, keychain, settings, hosts list or port forwards).
- Shares only work while the owner is logged in on the server. Redeemed sessions are kept in memory, so after a server restart a guest who already used the link must be invited again.
- Guests never confirm host keys or enter passwords. The owner must have connected to the host once so its key is trusted, and the host needs saved credentials.
- Guest terminal sessions are always recorded, even when recording is off, and appear in **Logs** with a "Guest: email" badge. Guest SFTP opens are logged too. Nothing a guest types is stored for autocomplete.
- Read-only SFTP shares reject every change with 403, and guests cannot use the local filesystem pane or host-to-host transfers. "Read only" limits the Files tab only. The SFTP session runs as the saved SSH account and paths are not confined to a folder, so a guest can read anything that account can read (for example `/etc` or `~/.ssh`). A terminal share can also change files.
- Connection errors shown to guests are generic ("could not connect to the host"). The detail (address, port, jump host) is kept in the owner's Logs only.
- The guest cookie's `Secure` flag is set when the public URL is https.
- Each guest terminal or SFTP session opens its own SSH login on the host. Check the host's `MaxSessions` and `MaxStartups` if you share with people you do not fully trust.
- Revoking or expiry blocks the next request and closes running terminal and SFTP sessions (a background sweeper runs every 30 seconds as a backstop).
- A guest can do anything the saved SSH account can do on that host. Share only accounts with the access you intend to give.
