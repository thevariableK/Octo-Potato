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
# PRIVATE_PATTERNS environment variable (a CI secret).
set -euo pipefail

max_bytes=$((512 * 1024))
# Binary files allowed by extension (still subject to the size limit).
allowed_binary='\.(png|ico|jpg|jpeg|gif|webp|woff2?)$'
# Absolute paths into someone's home folder: C:\Users\name, C:/Users/name,
# /home/name/, /Users/name/. Placeholders like C:\Users\<you> don't match.
personal_path='[A-Za-z]:(\\\\|\\|/)+Users(\\\\|\\|/)+[A-Za-z0-9._-]+|/home/[a-z_][a-z0-9_.-]*/|/Users/[A-Za-z0-9._-]+/'
self='scripts/check-repo.sh'

mode=${1:-}
case "$mode" in
--staged)
	list() { git diff --cached --name-only --diff-filter=ACMR -z |
		while IFS= read -r -d '' p; do printf '%s %s\n' "$(git rev-parse ":$p")" "$p"; done; }
	;;
--range)
	range=${2:?usage: --range A..B}
	git rev-parse --verify --quiet "${range%%..*}^{commit}" >/dev/null || {
		echo "check-repo: unknown start of range $range" >&2
		exit 2
	}
	list() { git log --format= --raw --no-abbrev --no-renames --diff-merges=first-parent "$range" |
		awk '$5 != "D" { sha=$4; sub(/^[^\t]*\t/, ""); print sha " " $0 }' | sort -u; }
	;;
--all)
	list() { git rev-list --objects HEAD | awk 'NF >= 2 { sha=$1; $1=""; sub(/^ /, ""); print sha " " $0 }' | sort -u; }
	;;
*)
	sed -n '2,15p' "$0" >&2
	exit 2
	;;
esac

patterns=()
if [ -f "$(git rev-parse --git-dir)/info/private-patterns" ]; then
	while IFS= read -r line; do
		[ -n "$line" ] && [ "${line#\#}" = "$line" ] && patterns+=("$line")
	done <"$(git rev-parse --git-dir)/info/private-patterns"
fi
if [ -n "${PRIVATE_PATTERNS:-}" ]; then
	while IFS= read -r line; do [ -n "$line" ] && patterns+=("$line"); done <<<"$PRIVATE_PATTERNS"
fi

fail=0
problem() {
	echo "check-repo: $1" >&2
	fail=1
}

while read -r sha type size path; do
	[ "$type" = blob ] || continue # trees, submodules
	if [ "$size" -gt "$max_bytes" ]; then
		problem "$path is $size bytes (limit $max_bytes). Large files don't belong in this repo."
	fi
	[ "$size" -gt 0 ] || continue
	if ! git cat-file blob "$sha" | grep -qI ''; then
		if ! [[ "$path" =~ $allowed_binary ]]; then
			problem "$path is a binary file (build output?). Remove it, or add its extension to allowed_binary in $self if it really belongs."
		fi
		continue
	fi
	[ "$path" = "$self" ] && continue
	if hits=$(git cat-file blob "$sha" | grep -nE -- "$personal_path"); then
		problem "$path contains a path into a home folder; use a placeholder like C:\\Users\\<you>:"
		echo "$hits" | head -3 | sed 's/^/    line /' >&2
	fi
	for pat in "${patterns[@]+"${patterns[@]}"}"; do
		if lines=$(git cat-file blob "$sha" | grep -niE -- "$pat" | cut -d: -f1 | head -3 | paste -sd, -); then
			# Don't echo the match itself: CI logs are public.
			problem "$path matches a private pattern (line $lines)."
		fi
	done
done < <(list | git cat-file --batch-check='%(objectname) %(objecttype) %(objectsize) %(rest)')

if [ "$fail" -ne 0 ]; then
	echo "check-repo: refusing. Fix the files above; if a bad file is in an earlier commit, rewrite that commit rather than deleting the file in a new one." >&2
	exit 1
fi
