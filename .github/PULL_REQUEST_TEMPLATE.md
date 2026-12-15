## What and why

<!-- What does this change do, and why? Link issues with "Fixes #123". -->

## How it was tested

<!-- Commands run, manual steps. -->

## Checklist

- [ ] `gofmt -l .` prints nothing and `go vet ./...` passes
- [ ] `go test ./...` and the Node tests in `tools/` pass
- [ ] New behavior has tests
- [ ] Docs updated (README, CHANGELOG under Unreleased) if behavior or settings changed
- [ ] No secrets, keys or personal data in the diff
- [ ] Security-sensitive areas (crypto, auth, sessions, SSH, SFTP, guest sharing) are called out below

## Security impact

<!-- None, or describe. -->
