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

reject() {
	local expected=$1 rc=0
	shift
	bash "$checker" "$@" >diagnostic 2>&1 || rc=$?
	if [[ "$rc" != "$expected" ]]; then
		echo "expected exit $expected for $1, got $rc" >&2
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
		python -c '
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
