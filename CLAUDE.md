# Working in this repository

This repository is public. Nothing local may reach it: no binaries or build output, no absolute paths into a home folder, no email addresses, usernames or machine details.

## Before every commit

- Stage files by name. Don't use `git add -A` or `git add .`.
- Run `git status --short` and check that every staged file is source or docs you meant to change.
- The pre-commit hook runs `scripts/check-repo.sh --staged`. Enable it once per clone with `git config core.hooksPath .githooks`. Never skip it with `--no-verify`.
- If a bad file reached a commit, rewrite that commit. Deleting the file in a new commit leaves it in history.

## Builds and checks

- Write build output outside the repository: `go build -o <temp dir>/potato.exe ./cmd/potato`. A plain `go build ./cmd/potato` drops a `potato` or `potato.exe` binary in the working tree.
- For cross-platform checks, use `GOOS=linux go vet ./...` instead of building.
- Subagents and reviewers must not leave files in the working tree. After they finish, check `git status`.
- `scripts/winres` writes `.syso` files (icon and version details) into `cmd/potato` and `cmd/potato-ui`, where Go needs them. Git ignores them, but Go links any it finds into every later build, version and all. Delete them after building (`rm cmd/*/rsrc_windows_*.syso`), and check `git status --short --ignored` after a build or an agent run, since a plain `git status` doesn't show them.
- Release and CI builds use `-trimpath` to remove compiler source paths. The publication check scans the executable and checksum for home paths and private patterns in raw bytes and UTF-16LE at either alignment. Binary scans need Python 3 (`python3` or `python`).
- Configure the repository Actions secret `PRIVATE_PATTERNS` with the actual private identifiers to reject (case-insensitive POSIX extended regexes, one per line). Blank and comment lines are ignored. Main-branch artifacts and tagged releases require at least one valid pattern. PRs test the build and scanner without uploading binaries. Tag a commit containing these gates to publish through them.
- Run `bash scripts/test-privacy.sh` to exercise the scanner with synthetic data. In CI, scanner messages identify only Git blobs or package file numbers; the pre-commit hook also names the file. To find a blob from a CI message, use `git rev-list --objects --all | grep <sha>` (committed) or `git ls-files -s | grep <sha>` (staged). Configure the pre-commit hook and a local private-pattern file before committing: public CI runs after the push.

## Workflow

- Work on a branch and open a pull request. `main` requires CI (`hygiene`, `test (ubuntu-latest)`, `test (windows-latest)`, `build-windows`) and doesn't allow force pushes.
- Run `gofmt`, `go vet ./...` and `go test ./...` before pushing.
