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
#
# Private strings (an email address, a username) can be listed one regex
# per line in .git/info/private-patterns (never committed) or in the
# PRIVATE_PATTERNS environment variable (a CI secret). Matches are
# reported by line number only, since CI logs are public.
set -euo pipefail
export LC_ALL=C # bytes, not characters: only NUL bytes make a file binary

max_bytes=$((512 * 1024))
# Binary files allowed by extension (still subject to the size limit).
allowed_binary='\.(png|ico|jpg|jpeg|gif|webp|woff2?)$'
# Absolute paths into someone's home folder: C:\Users\name, C:/Users/name,
# /home/name/, /Users/name/. Placeholders like C:\Users\<you> don't match.
personal_path='[A-Za-z]:(\\\\|\\|/)+Users(\\\\|\\|/)+[A-Za-z0-9._-]+|/home/[a-z_][a-z0-9_.-]*/|/Users/[A-Za-z0-9._-]+/'
self='scripts/check-repo.sh'

die() {
	echo "check-repo: $1" >&2
	exit 2
}

git_() { git -c core.quotePath=false "$@"; }

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# Write "sha path" lines for the files to check to $tmp/list. Any git
# failure ends the script: an empty list must never pass by accident.
case "${1:-}" in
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
	sed -n '2,15p' "$0" >&2
	exit 2
	;;
esac
git cat-file --batch-check='%(objectname) %(objecttype) %(objectsize) %(rest)' <"$tmp/list" >"$tmp/checked"

patterns=()
add_patterns() { # tolerate CRLF and a missing final newline
	local line
	while IFS= read -r line || [ -n "$line" ]; do
		line=${line%$'\r'}
		[ -n "$line" ] && [ "${line#\#}" = "$line" ] || continue
		rc=0
		grep -E -- "$line" </dev/null >/dev/null 2>&1 || rc=$?
		[ "$rc" -le 1 ] || die "invalid private pattern (line $((${#patterns[@]} + 1)) of the list); fix it so it can be checked"
		patterns+=("$line")
	done
}
pfile="$(git rev-parse --git-dir)/info/private-patterns"
[ -f "$pfile" ] && add_patterns <"$pfile"
[ -n "${PRIVATE_PATTERNS:-}" ] && add_patterns <<<"$PRIVATE_PATTERNS"

fail=0
problem() {
	echo "check-repo: $1" >&2
	fail=1
}

blob="$tmp/blob"
while read -r sha type size path; do
	[ "$type" = blob ] || continue # trees, submodules
	if [ "$size" -gt "$max_bytes" ]; then
		problem "$path is $size bytes (limit $max_bytes). Large files don't belong in this repo."
	fi
	[ "$size" -gt 0 ] || continue
	git cat-file blob "$sha" >"$blob"
	if ! grep -qI '' "$blob"; then
		if ! [[ "$path" =~ $allowed_binary ]]; then
			problem "$path is a binary file (build output?). Remove it, or add its extension to allowed_binary in $self if it really belongs."
		fi
		continue
	fi
	[ "$path" = "$self" ] && continue
	if grep -qE -- "$personal_path" "$blob"; then
		problem "$path contains a path into a home folder; use a placeholder like C:\\Users\\<you>:"
		grep -nE -- "$personal_path" "$blob" | head -n 3 | sed 's/^/    line /' >&2 || true
	fi
	for pat in "${patterns[@]+"${patterns[@]}"}"; do
		if grep -qiE -- "$pat" "$blob"; then
			lines=$(grep -niE -- "$pat" "$blob" | cut -d: -f1 | head -n 3 | paste -sd, -) || true
			problem "$path matches a private pattern (line $lines)."
		fi
	done
done <"$tmp/checked"

if [ "$fail" -ne 0 ]; then
	echo "check-repo: refusing. Fix the files above; if a bad file is in an earlier commit, rewrite that commit rather than deleting the file in a new one." >&2
	exit 1
fi
