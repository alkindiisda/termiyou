# How Termiyou compares

This is an independent, short comparison written on 2026-11-30 from the public pages listed under Sources. It may be out of date or wrong. If you spot a mistake, please open an issue and it will be corrected. "Not documented in the sources checked" means the page I read did not mention it. It does not mean the product lacks it. Prices and features change, so check the vendor before you decide. The products differ a lot in purpose: Teleport is an access platform for teams and Guacamole is a remote desktop gateway.

| | Termiyou | Apache Guacamole | Nexterm | Sshwifty | WebSSH (wssh) | Teleport |
| --- | --- | --- | --- | --- | --- | --- |
| License | MIT | Apache-2.0 | MIT | AGPL | MIT | See its docs |
| Runs in a browser, no client install | Yes | Yes | Yes (apps also linked) | Yes | Yes | Not documented in the sources checked |
| Self-hosted | Yes | Yes | Yes | Yes | Yes | Not documented in the sources checked |
| Encryption key held only by the user | Yes | Not documented in the sources checked | No, a server `ENCRYPTION_KEY` variable | Not documented in the sources checked | Not documented in the sources checked | Not documented in the sources checked |
| Multi-user, isolated encrypted vaults on your own storage, S3 sync between instances | Yes | Not documented in the sources checked | Not documented in the sources checked | Not documented in the sources checked | Not documented in the sources checked | Not documented in the sources checked |
| Time-limited guest link to one host, credentials hidden | Yes | Not documented in the sources checked | Not documented in the sources checked | Not documented in the sources checked | Not documented in the sources checked | Session sharing (a different feature) |
| Passkey login, assertion verified by the server | Yes | Not documented in the sources checked | Lists 2FA and OIDC SSO | Not documented in the sources checked | Not documented in the sources checked | Passwordless with biometrics |
| Session recording | Yes, encrypted | Yes | Not documented in the sources checked | Not documented in the sources checked | Not documented in the sources checked | Yes |
| Host key trust on first use | Yes | Off unless a known hosts file or host key is set | Not documented in the sources checked | Not documented in the sources checked | Policy option | Not documented in the sources checked |

What the Termiyou column claims is covered by the [documentation](../README.md#documentation): a single Go binary with the web UI embedded and no database, files or S3 storage, per-account master secrets wrapped by the user's key and a recovery code, guest links of at most 7 days, host chaining up to 5 jumps, and import from ssh_config, PuTTY and CSV. The other columns come only from the pages below.

## Where others are ahead

- Native apps are young. Termiyou's desktop and mobile apps are web-view shells around the same UI, hold one account each, are not signed with a trusted certificate, and only the Windows app has been run so far (see [Desktop and mobile apps](APPS.md#desktop-and-mobile-apps)). Nexterm links apps from its README.
- No SSO or SAML. Nexterm and Teleport document SSO.
- No independent audit and no SOC 2 report. Termiyou is a small project with a young, unreleased code base that has not been audited.
- SSH only. No RDP, VNC, Telnet, Mosh or serial. Guacamole and Nexterm cover RDP and VNC, Sshwifty covers Telnet.
- Teleport adds RBAC, device trust and audit export to SIEMs, which Termiyou does not have.

## Sources

All pages were read on 2026-11-30.

- Apache Guacamole: [project page](https://guacamole.apache.org/) and [configuration manual](https://guacamole.apache.org/doc/gug/configuring-guacamole.html)
- Nexterm: [repository](https://github.com/gnmyt/Nexterm)
- Sshwifty: [repository](https://github.com/nirui/sshwifty) and [README](https://raw.githubusercontent.com/nirui/sshwifty/master/README.md)
- WebSSH: [repository](https://github.com/huashengdun/webssh) and [license](https://raw.githubusercontent.com/huashengdun/webssh/master/LICENSE)
- Teleport: [documentation](https://goteleport.com/docs/)
