# Features

- **Hosts and groups**: nested groups, tags, colors, grid or list view, search, and quick connect (`ssh user@host -p 2222`). Groups pass shared defaults (username, port, password, key, identity) down to their hosts.
- **Terminal**: xterm.js tabs over WebSocket, themes, font and cursor settings, copy-on-select, right-click paste, long-press to select and copy text on touch screens, a snippets drawer, reconnect, and in-terminal host-key and password prompts.
- **Autocomplete**: as you type a command, a popup near the cursor suggests earlier commands (same-host commands first, then by use count and recency) and snippets. Up and Down choose, Tab or Right Arrow accepts (only the missing characters are typed), Esc dismisses. With no popup showing, Tab and the arrow keys behave as normal, so shell completion and history still work. Commands you press Enter on are stored in the vault (latest 1000, deduplicated). Nothing is stored for input at a line that looks like a password prompt (the text before the cursor contains "password", "passphrase" or "verification code"), in full-screen programs (vim, less, top), after arrow-key history recall or Tab completion, or for multi-line pastes. Turn it off, or clear the saved commands, in Settings, Autocomplete. Snippet suggestions insert the first line of the snippet.
- **Host chaining**: connect through a jump host (up to 5 hops).
- **Workspace restore**: open terminal tabs (and SFTP pane hosts and folders) are saved in the vault, so a reload, restart, or opening Termiyou from another machine re-opens them. Only host ids and quick-connect strings are stored, never passwords. Turn it off with Settings, Connection, "Restore tabs on startup". SFTP panes reconnect when you open the SFTP tab.
- **Keychain**: generate keys (ED25519, RSA, ECDSA), import keys (including encrypted ones), copy the public key, and export it to a host's `authorized_keys`.
- **Identities**: reusable username and credential pairs.
- **Snippets**: paste a snippet into a terminal, run it on several hosts at once, or use it as a host's startup command.
- **Port forwarding**: local (-L), remote (-R) and dynamic SOCKS5 (-D) rules, with start/stop, status, and auto-start.
- **SFTP**: dual-pane browser (local or any host on each side), transfers between panes with progress and cancel, drag and drop, uploads from the browser, downloads (folders download as zip), rename, delete, chmod, new file or folder, and a text editor.
- **Known hosts**: trust on first use, a warning when a host key changes, and a management list.
- **Logs**: connection history with status and duration, and replay of recorded sessions (see Session recording below).
- **Settings**: dark or light theme, terminal themes, keep-alive, session recording, autocomplete, and vault export, import and reload, plus account (change key, passkeys in the browser, biometric unlock in the apps, recovery code) and, for administrators, user management.
- **Apps**: standalone desktop (Windows, macOS, Linux) and mobile (Android, iOS) apps with the server built in, and fingerprint, face or Windows Hello unlock on Android, iOS and Windows.
