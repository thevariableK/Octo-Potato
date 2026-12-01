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
- Release and CI builds use `-trimpath`, so binaries don't embed local paths.

## Workflow

- Work on a branch and open a pull request. `main` requires CI (`hygiene`, `test (ubuntu-latest)`, `test (windows-latest)`, `build-windows`) and doesn't allow force pushes.
- Run `gofmt`, `go vet ./...` and `go test ./...` before pushing.
