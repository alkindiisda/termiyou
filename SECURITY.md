# Security Policy

Termiyou stores SSH credentials and private keys, so security reports are taken seriously.

## Supported versions

No versioned releases exist yet. Security fixes are made on the `main` branch. Run the latest commit.

## Reporting a vulnerability

Do not open a public issue. Use GitHub private vulnerability reporting:
[Report a vulnerability](https://github.com/alkindiisda/termiyou/security/advisories/new).

Include the affected commit, a description, reproduction steps and the impact you see. Do not include real credentials or other people's data.

You can expect an acknowledgement within a few days and a status update after triage. This is a volunteer project, so these are goals and not guarantees. Please allow time for a fix before public disclosure. Reporters are credited in the advisory unless they prefer otherwise.

## Scope

In scope: authentication and sessions, encryption of vaults and recordings, key wrapping and passkeys, cross-user data access, guest sharing, SFTP and port forwarding access controls, request forgery and origin checks, and the Docker image.

Out of scope: issues that need an already trusted administrator (administrators are fully trusted by design), denial of service from a user with valid access, findings in a deployment that ignores the hardening advice, and vulnerabilities in third-party services such as Resend or S3.

## Threat model

The design, its limits and the deployment advice are described in [Encryption and security](docs/SECURITY-MODEL.md): see [Encryption](docs/SECURITY-MODEL.md#encryption), [Security notes](docs/SECURITY-MODEL.md#security-notes) and the [guest sharing security notes](docs/GUEST-SHARING.md#security-notes). Read them before exposing a server, in particular: create the first (administrator) account before exposing the server, use HTTPS, and close sign-up when it is not needed.
