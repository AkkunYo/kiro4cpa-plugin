# Contributing

## Requirements

- Go 1.26.12 or newer (see `toolchain` in `go.mod`)
- Node.js 22 or newer for login-page regression tests
- A C compiler: cgo is required, the plugin is built with `-buildmode=c-shared`

## Build

```bash
make test                 # unit tests
make build-linux-docker   # cross-compile bin/linux/amd64/kiro4cpa.so with Docker
make build-darwin         # build bin/darwin/arm64/kiro4cpa.dylib (needs working Xcode CLI tools)
```

`make build-darwin` fails on some macOS hosts because the SDK's `.tbd` stubs
reject the `arm64e.x1` architecture. That is an Xcode/toolchain problem, not a
code problem; use the Docker build.

## Artifact naming

CLIProxyAPI derives the plugin ID and version from the shared library file name.
A release artifact must be named `kiro4cpa-v<version>.<so|dylib|dll>`. A bare
`kiro4cpa.so` makes the host register the plugin ID `kiro4cpa` without a version.

## Testing

```bash
gofmt -l .                        # must print nothing
go vet ./...
go test ./... -race
go test -race ./... -coverprofile=/tmp/kiro-coverage.out
python3 scripts/check_coverage.py /tmp/kiro-coverage.out
node --test scripts/connect_page.test.cjs
python3 scripts/check_cpa_refusal.py
```

The refusal check sends synthetic Kiro events through the plugin and the
CPA v8.1.37 and v8.1.38 Responses translators. It uses temporary Go module
files to keep host dependencies out of the plugin. The first run downloads
the translator dependencies. No Kiro credentials or running server are needed.

Pull requests and manual runs of the CI workflow run the race detector and
login-page tests on Linux, macOS and Windows. Linux also checks formatting
and enforces the 85% Kiro coverage floor. Login-page tests use Node.js 22
without third-party packages. Direct pushes to `main` skip CI, so run the
checks locally before pushing. Manual CI runs cannot publish a release.

Static analysis:

```bash
govulncheck ./...
gosec ./internal/...
```

Both must report no issues. If a finding is intended, annotate it with
`// #nosec <rule>` and a comment saying why.

## External pull requests

Maintainers review each external PR separately before merging. Include the
related issue, reproduction steps, expected behavior, compatibility risks and
test results. Use synthetic data and identify any untested cases.

1. Review the complete diff against current `main` before running contributed
   code. Check dependencies, workflows, permissions, credential handling and
   any unrelated changes. Test in isolation without secrets or live accounts.
2. Reproduce the problem and verify the fix, including failure paths and
   regressions. Run the [testing checks](#testing) and require passing Linux,
   macOS and Windows CI for the proposed integration. Missing evidence,
   conflicts or unresolved concerns block approval and merge.
3. If the patch conflicts with `main` or needs any correction, leave it
   unmerged. For a confirmed issue, start from a clean checkout of `main`
   and implement the fix independently. Credit the report and verify the
   new implementation. Do not cherry-pick the patch or repair it inside
   a merge commit.
4. Record approval in a GitHub review for the exact head commit that passed.
   Recheck the PR head and base before merging. If either changed, repeat
   review and verification. Merge only the approved head, using
   `--match-head-commit` with GitHub CLI. Keep auto-merge disabled.

## Issue resolution

Once a fix is verified on `main`, promptly close the related issue as
completed and add `fixed`. Assign the milestone for the first published
release containing the fix. Keep unconfirmed reports open for investigation.
Use the appropriate close reason for duplicates or declined requests and
reserve `fixed` for verified fixes.

## Commits

Use Conventional Commits: `feat:`, `fix:`, `docs:`, `ci:`, `chore:`. The body
explains why the change is needed, not what the diff does.

## Release

Maintainers only:

1. Bump `internal/kiro/version.go`. The store compares versions, so it must
   increase.
2. Run the checks above.
3. Commit and push to `main`.
4. `git tag -a v<version> -m "v<version>" && git push origin v<version>`.

Pushing a `v*` tag starts the release. Linux AMD64, macOS and Windows run
the same checks as PRs before building. One macOS runner builds both ARM64
and AMD64. A fourth runner builds Linux ARM64. After all four jobs pass,
the release job checks the stamped version in all five libraries, tests
the ZIP archives and publishes them with SHA-256 checksums to the GitHub
Release used by the official plugin store.

## Plugin store

The plugin is listed in the official registry at
`router-for-me/CLIProxyAPI-Plugins-Store`. Publishing a new version needs only a
new tag; the registry entry does not change. Open a registry pull request only
when the plugin's name, description, logo or repository changes, or when adding
a new plugin.
