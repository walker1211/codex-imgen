# Contributing

Thank you for considering a contribution to `codex-imgen`.

This project is a local-first Go CLI and optional local async job service for Codex CLI `$imagegen`. Please keep changes small, practical, and easy to review.

## Development environment

Recommended tools:

* Go version from `go.mod`
* Bash-compatible shell
* Git
* Codex CLI, logged in locally, for manual image generation checks

Install or verify Go dependencies with the normal Go toolchain:

```bash
go mod download
```

## Local configuration

Copy the example files before running service-mode or email-related features:

```bash
cp configs/config.example.yaml configs/config.yaml
cp .example.env .env
```

Keep secrets in `.env` only. Do not commit `.env`, `configs/config.yaml`, `.data/`, local databases, logs, or generated private assets.

The local service is intended to listen on `127.0.0.1` by default. Only expose it to a network intentionally.

## Build and run

Build the local binaries:

```bash
bash ./build.sh
```

Check the CLI help:

```bash
./imgen --help
```

## Tests and local CI

Run the standard local check before opening a pull request:

```bash
bash ./scripts/ci-local.sh
```

The default `clean` mode checks a copy of tracked files. Use `bash scripts/ci-local.sh worktree` to include local Go files. Both modes run the secret scan, scratch cleanup tests, formatting checks, vet, tests and builds. Check builds leave the binaries at the repository root untouched. Use `bash build.sh` for a persistent build.

Local CI and the offline check wrapper require a POSIX shell environment with Python 3.9+ and filesystem support for advisory locks. To run a one-off offline check, use a foreground command that writes its disposable files to the supplied directory:

```bash
python3 -B scripts/check-workspace.py -- bash -ec '
  go build -o "$IMGEN_CHECK_DIR/imgen" ./cmd/imgen
  "$IMGEN_CHECK_DIR/imgen" --help > "$IMGEN_CHECK_DIR/help.txt"
'
python3 -B scripts/test_check_workspace.py
```

The command starts in the caller's directory. The wrapper sets `IMGEN_CHECK_DIR` inside a private run under `.dist/checks-v1/`. It disables Python bytecode writes and points both `TMPDIR` and `GOTMPDIR` at a second private directory outside the checkout. This covers Go build files, `t.TempDir()` and `os.MkdirTemp("", ...)` without affecting repository discovery. The external pool lives under the caller's original `TMPDIR` (default `/tmp`), scoped by user and checkout path. Use the same absolute temporary base on later invocations to reclaim interrupted runs. The base must be outside the repository and free of custom symbolic links. It does not isolate arbitrary writes or capture stdout or stderr. Keep real requests, assets, configuration, ledgers, pending work and release builds out of this area. Wait for child processes and preserve inherited file descriptors. Ordinary Go tests should continue to use `t.TempDir()`.

On completion the wrapper waits up to five seconds for descendants to release the current run, then discards work. Failed checks retain only the numeric exit code and ownership marker under `.dist`. If the lock remains held or cleanup cannot be verified, the wrapper reports incomplete cleanup and exits with a nonzero status. It never waits for locks on previous runs. Each invocation reclaims inactive marked runs aged seven days or more, including interrupted runs. There is no timer. Expiration uses `lsof` to check open files. If that check is unavailable or inconclusive, the run stays in place. The wrapper skips locked or unverifiable entries and leaves unrelated `.dist` files alone.

CI also runs a native Windows filesystem job. From the repository root on Windows, use PowerShell 7 to repeat its focused tests for process and reference locks, image cleanup, and directory replacement. The temporary directory must support hard links. The script runs each required case three times and fails if a case is missing or skipped.

```powershell
./scripts/test-windows-filesystem.ps1
```

For local Go checks use the wrapper, including when selecting individual tests. A direct `go test` bypasses the wrapper's recovery if a process is killed or times out. Standard `go` commands and release builds remain unchanged outside the wrapper.

```bash
gofmt -w ./cmd ./internal
python3 -B scripts/check-workspace.py -- go vet ./...
python3 -B scripts/check-workspace.py -- go test ./...
python3 -B scripts/check-workspace.py -- go test ./internal/skillsync -run TestFindRepositoryRoot -count=1
```

## Secret scanning

Before submitting changes, run:

```bash
bash ./scripts/secret-scan.sh --current --history
```

If the scanner reports a real secret, rotate or revoke the secret immediately. Do not include secret values in issue comments, pull request descriptions, screenshots, logs, or commits.

## Pull request flow

* Open an issue first for larger changes when the design or scope is unclear.
* Keep pull requests focused on one topic.
* Include a clear summary and test plan.
* Run `bash ./scripts/ci-local.sh` before requesting review.
* Update user-facing documentation or examples when behavior changes.
* Do not include generated private data, local config, local databases, or secrets.

## Commit messages

Use concise Conventional Commits when possible, for example:

```text
fix: handle empty async job output
feat: add service status endpoint
```

## Releases

Version tags, release builds, and publishing are performed by maintainers. Contributors should not create release tags unless a maintainer explicitly asks them to do so.

Before tagging a release, create `docs/releases/vX.Y.Z.md`, commit it, and then run:

```bash
./scripts/tag-release.sh vX.Y.Z
```

The GitHub Release workflow uses the matching notes file as the release body. `./scripts/tag-release.sh vX.Y.Z --allow-missing-notes` and `ALLOW_MISSING_RELEASE_NOTES=1` are emergency-only escape hatches for maintainers.
