#!/usr/bin/env bash
# Exercise the production entry points in a throwaway repository.
set -euo pipefail
checker="$(cd "$(dirname "$0")" && pwd)/check-repo.sh"
fixture=$(mktemp -d)
trap 'rm -rf "$fixture"' EXIT
cd "$fixture"
git init -q
export PRIVATE_PATTERNS='octo-canary-[0-9]+'
canary=octo-canary-71824
home_path="C:/Users/""FixtureAccount/source"

python=
for p in python3 python; do
	if command -v "$p" >/dev/null 2>&1 && "$p" -c 'import sys; sys.exit(sys.version_info < (3,))' >/dev/null 2>&1; then
		python=$p
		break
	fi
done
[ -n "$python" ] || {
	echo 'test-privacy: needs Python 3 (python3 or python)' >&2
	exit 1
}

# reject EXIT ARGS...: the checker must exit with EXIT for the stated
# reason (not because a scan crashed), without printing private data.
reject() {
	local expected=$1 rc=0 want
	shift
	bash "$checker" "$@" >diagnostic 2>&1 || rc=$?
	if [[ "$rc" != "$expected" ]]; then
		echo "expected exit $expected for $*, got $rc:" >&2
		cat diagnostic >&2
		exit 1
	fi
	case "$expected" in
	1) want='contains a home path or private pattern|is a binary file' ;;
	*) want='^check-repo: (no package files|missing or invalid|publishing requires|invalid private pattern)' ;;
	esac
	if ! grep -qE "$want" diagnostic; then
		echo "exit $expected for $* had the wrong reason:" >&2
		cat diagnostic >&2
		exit 1
	fi
	if grep -qE 'unable to scan' diagnostic; then
		echo "the scan itself failed for $*" >&2
		exit 1
	fi
	if grep -qFi -e "$canary" -e 'FixtureAccount' diagnostic; then
		echo 'diagnostic printed synthetic personal data' >&2
		exit 1
	fi
}

printf '%s\n' "$home_path" >note
git add note
reject 1 --staged
git rm -qf note

# Home paths are case-sensitive: an API URL with /users/ is fine.
printf 'see https://api.github.com/users/octocat/repos\n' >links.md
git add links.md
bash "$checker" --staged
git rm -qf links.md

printf 'header\n\0payload' >program.exe
git add -f program.exe
reject 1 --staged
git rm -qf program.exe

printf '\0%s' "$canary" >picture.png
git add picture.png
reject 1 --staged
git rm -qf picture.png

cat >main.go <<'GO'
package main
var stamp = "clean"
func main() { println(stamp) }
GO
# Build what gets published: a Windows executable.
export GOOS=windows GOARCH=amd64 CGO_ENABLED=0
go build -trimpath -o clean.exe main.go
go build -trimpath -ldflags "-X main.stamp=$canary" -o marked.exe main.go
printf 'dummy checksum for scanning\n' >checksum
bash "$checker" --package clean.exe checksum
reject 1 --package marked.exe checksum
printf '%s' "$canary" >checksum
reject 1 --package clean.exe checksum
reject 2 --package missing
PRIVATE_PATTERNS='' reject 2 --package clean.exe
PRIVATE_PATTERNS=$'   \n# comment' reject 2 --package clean.exe
PRIVATE_PATTERNS='[' reject 2 --package clean.exe

for alignment in 0 1; do
	for value in "$canary" "$home_path"; do
		cp clean.exe wide.exe
		"$python" -c '
import sys
with open("wide.exe", "ab") as f:
    if f.tell() % 2 != int(sys.argv[1]):
        f.write(b"\0")
    f.write(sys.argv[2].encode("utf-16-le"))
' "$alignment" "$value"
		reject 1 --package wide.exe
	done
done
echo 'privacy regression checks passed'
