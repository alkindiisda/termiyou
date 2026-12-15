# Releasing

Termiyou uses [Semantic Versioning](https://semver.org/): `vMAJOR.MINOR.PATCH`. While below `v1.0.0`, minor versions may contain breaking changes. Tags with a hyphen (`v0.1.0-beta.1`) are published as pre-releases.

## Cut a release

1. Make sure CI is green on `main`.
2. In `CHANGELOG.md`, rename `## [Unreleased]` content into a new section `## [0.1.0] - YYYY-MM-DD` (no `v`), and keep an empty `## [Unreleased]` above it. The workflow copies that section into the release notes.
3. Commit and push: `git commit -am "Release v0.1.0" && git push`.
4. Tag and push the tag:
   ```sh
   git tag -a v0.1.0 -m "v0.1.0"
   git push origin v0.1.0
   ```
5. The `Release` workflow runs `go vet`, `go test` and `tools/autocomplete_test.js`, builds Linux/macOS/Windows binaries (amd64 and arm64), writes `checksums.txt`, creates the GitHub Release (changelog section plus auto-generated list of merged PRs, grouped by label per `.github/release.yml`) and pushes `ghcr.io/<owner>/termiyou:<version>` (and `latest` for stable tags).

The `Apps` workflow (`.github/workflows/apps.yml`) runs on the same tag and builds the desktop and mobile apps as workflow artifacts. They are unsigned and are not attached to the release; download them from the workflow run. See [APPS.md](APPS.md).

Label pull requests with `feature`, `bug`, `security`, `documentation` or `breaking` so they land in the right section.

## Check a version

```sh
termiyou -version
```

The same version is printed in the startup log. Local builds report `dev`.

## If a release fails

Delete the tag (`git push --delete origin v0.1.0; git tag -d v0.1.0`), delete any partial release on GitHub, fix the problem, and tag again.
