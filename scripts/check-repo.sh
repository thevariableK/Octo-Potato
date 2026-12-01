#!/usr/bin/env bash
# check-repo.sh: keep binaries, large files and personal details out of
# this public repository.
#
#   scripts/check-repo.sh --staged         files staged for the next commit
#                                          (the pre-commit hook runs this)
#   scripts/check-repo.sh --range A..B     every file added or changed by any
#                                          commit in A..B, including files a
#                                          later commit deleted again (CI)
#   scripts/check-repo.sh --all            every file in HEAD's history
#   scripts/check-repo.sh --package FILE...  exact files to publish
#
# Private strings (an email address, a username) can be listed one regex
# per line in .git/info/private-patterns (never committed) or in the
# PRIVATE_PATTERNS environment variable (a CI secret). Matches are
# reported without printing matched bytes or filenames, since CI logs are public.
set -euo pipefail
export LC_ALL=C # bytes, not characters: only NUL bytes make a file binary

max_bytes=$((512 * 1024))
# Binary files allowed by extension (still subject to the size limit).
allowed_binary='\.(png|ico|jpg|jpeg|gif|webp|woff2?)$'
# Match Windows, Linux and macOS home-directory paths.
personal_path='[A-Za-z]:(\\\\|\\|/)+Users(\\\\|\\|/)+[A-Za-z0-9._-]+|/home/[a-z_][a-z0-9_.-]*/|/Users/[A-Za-z0-9._-]+/'

die() {
	echo "check-repo: $1" >&2
	exit 2
}

git_() { git -c core.quotePath=false "$@"; }

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# Write "sha path" lines for the files to check to $tmp/list. Any git
# failure ends the script: an empty list must never pass by accident.
mode=${1:-}
case "$mode" in
--package)
	shift
	[ "$#" -gt 0 ] || die "no package files supplied"
	;;
--staged)
	git_ diff --cached --name-only --diff-filter=ACMR -z >"$tmp/names"
	while IFS= read -r -d '' p; do
		printf '%s %s\n' "$(git rev-parse ":$p")" "$p"
	done <"$tmp/names" >"$tmp/list"
	;;
--range)
	range=${2:-}
	[[ "$range" == *..* ]] || die "usage: --range A..B"
	for end in "${range%%..*}" "${range##*..}"; do
		git rev-parse --verify --quiet "$end^{commit}" >/dev/null || die "unknown commit $end in $range"
	done
	git_ log --format= --raw --no-abbrev --no-renames --diff-merges=first-parent "$range" >"$tmp/raw"
	awk '$5 != "D" { sha=$4; sub(/^[^\t]*\t/, ""); print sha " " $0 }' "$tmp/raw" | sort -u >"$tmp/list"
	;;
--all)
	git rev-list --objects HEAD >"$tmp/objects"
	awk 'NF >= 2 { sha=$1; $1=""; sub(/^ /, ""); print sha " " $0 }' "$tmp/objects" | sort -u >"$tmp/list"
	;;
*)
	sed -n '2,16p' "$0" >&2
	exit 2
	;;
esac

patterns=()
add_patterns() { # tolerate CRLF and a missing final newline
	local line
	while IFS= read -r line || [ -n "$line" ]; do
		line=${line%$'\r'}
		[[ "$line" =~ ^[[:space:]]*(#|$) ]] && continue
		rc=0
		grep -E -- "$line" </dev/null >/dev/null 2>&1 || rc=$?
		[ "$rc" -le 1 ] || die "invalid private pattern (line $((${#patterns[@]} + 1)) of the list); fix it so it can be checked"
		patterns+=("$line")
	done
}
if [ "$mode" != --package ]; then
	pfile="$(git rev-parse --git-dir)/info/private-patterns"
	[ ! -f "$pfile" ] || add_patterns <"$pfile"
fi
[ -n "${PRIVATE_PATTERNS:-}" ] && add_patterns <<<"$PRIVATE_PATTERNS"

fail=0
problem() {
	echo "check-repo: $1" >&2
	fail=1
}

# Home paths are matched case-sensitively, so URLs like
# https://api.github.com/users/name/ don't count; private patterns ignore
# case. grep -a treats NULs as data. Never send matching content to
# stdout/stderr.
printf '%s\n' "$personal_path" >"$tmp/home"
: >"$tmp/private"
if [ "${#patterns[@]}" -gt 0 ]; then
	printf '%s\n' "${patterns[@]}" >"$tmp/private"
fi
# grep_rules FILE LABEL FLAGS RULES: 0 = match, 1 = none; anything else ends
# the script, so a failed scan never passes.
grep_rules() {
	local rc=0
	[ -s "$4" ] || return 1
	grep "$3" -f "$4" -- "$1" || rc=$?
	[ "$rc" -le 1 ] || die "unable to scan $2"
	return "$rc"
}
# scan_bytes FILE LABEL [skip-home]
scan_bytes() {
	local home="$tmp/home"
	[ "${3:-}" = skip-home ] && home=/dev/null
	if grep_rules "$1" "$2" -aEq "$home" || grep_rules "$1" "$2" -aiEq "$tmp/private"; then
		problem "$2 contains a home path or private pattern"
	fi
}

python=
for p in python3 python; do
	if command -v "$p" >/dev/null 2>&1 && "$p" -c 'import sys; sys.exit(sys.version_info < (3,))' >/dev/null 2>&1; then
		python=$p
		break
	fi
done

scan_wide() {
	[ -n "$python" ] || die "unable to scan $2: binary scans need Python 3 (python3 or python)"
	# Windows binaries can contain UTF-16LE strings at either byte alignment.
	# Preserve malformed surrounding bytes as separators between valid strings.
	"$python" -c '
import sys
data = sys.stdin.buffer.read()
for offset in (0, 1):
    text = data[offset:].decode("utf-16-le", "replace")
    sys.stdout.buffer.write(text.encode("utf-8") + b"\n")
' <"$1" >"$tmp/wide" || die "unable to scan $2"
	scan_bytes "$tmp/wide" "$2" "${3:-}"
}

if [ "$mode" = --package ]; then
	[ "${#patterns[@]}" -gt 0 ] || die "publishing requires configured PRIVATE_PATTERNS"
	i=0
	for file in "$@"; do
		i=$((i + 1))
		[ -f "$file" ] && [ -s "$file" ] && [ ! -L "$file" ] || die "missing or invalid package file #$i"
		scan_bytes "$file" "package file #$i"
		scan_wide "$file" "package file #$i"
	done
	exit "$fail"
fi

git cat-file --batch-check='%(objectname) %(objecttype) %(objectsize) %(rest)' <"$tmp/list" >"$tmp/checked"
blob="$tmp/blob"
while read -r sha type size path; do
	[ "$type" = blob ] || continue # trees, submodules
	# CI logs are public, so CI names only the blob. The pre-commit hook's
	# output stays local, so it names the file too.
	label="blob $sha"
	[ "$mode" = --staged ] && label="$path (blob $sha)"
	if [ "$size" -gt "$max_bytes" ]; then
		problem "$label is $size bytes (limit $max_bytes)"
		continue
	fi
	[ "$size" -gt 0 ] || continue
	git cat-file blob "$sha" >"$blob"
	skip=
	# These two historical checker blobs contain example home paths. Retain
	# private-pattern coverage there and scan every future revision normally.
	case "$sha" in
	6bd184bd118175f255c1fee81aaaefb4d79b1908|5eb68bdf14b928cf82827d8aed5d0480903c9cd6) skip=skip-home ;;
	esac
	scan_bytes "$blob" "$label" "$skip"
	if [[ "$path" =~ $allowed_binary ]]; then
		scan_wide "$blob" "$label" "$skip"
	else
		tr -d '\000' <"$blob" >"$tmp/without-nul"
		if ! cmp -s "$blob" "$tmp/without-nul"; then
			problem "$label is a binary file (build output?)"
		fi
	fi
done <"$tmp/checked"

if [ "$fail" -ne 0 ]; then
	echo "check-repo: refusing. Fix the files above; if a bad file is in an earlier commit, rewrite that commit rather than deleting the file in a new one." >&2
	exit 1
fi
