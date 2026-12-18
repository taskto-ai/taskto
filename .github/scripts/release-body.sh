#!/usr/bin/env bash
# release-body.sh: the body of a GitHub Release, on standard output, from the environment the
# Release workflow sets (.github/workflows/release.yml, docs/releasing.md) and, for an ordinary
# release, the grouped list of pull requests in the file named by the first argument
# (.github/scripts/release-notes.sh's output). In order:
#   1. `manual-upgrade: true` on its own line, when MANUAL_UPGRADE is true (the updater,
#      deploy/taskto-update.sh, reads that line);
#   2. CHANGELOG, the approved text for people, under "What's new", between the two marker
#      lines that .github/scripts/release-highlights.sh reads back (the Images workflow
#      packages what is between them, from the published release);
#   3. NOTES, what a person running a server should know, under "For server operators";
#   4. the list of pull requests, folded, when there is one. GitHub refuses a release body over
#      125,000 characters, so when the list would take the body past that (counted in bytes,
#      never fewer than the characters), it is replaced by one line and the list's Full
#      Changelog link. A body that passes the limit even so (the changelog and notes alone)
#      is refused, with nothing printed and a non-zero exit.
# The workflow has refused a CHANGELOG or NOTES with a manual-upgrade line before this runs.
# cmd/taskto/release_notes_test.go runs it on samples.
set -euo pipefail

blank() { [ -z "$(printf '%s' "$1" | tr -d '[:space:]')" ]; }

limit=${RELEASE_BODY_LIMIT:-125000}
head='' full='' body=''
trap 'rm -f "$head" "$full" "$body"' EXIT
head=$(mktemp)
full=$(mktemp)
body=$(mktemp)

{
	if [ "${MANUAL_UPGRADE:-false}" = true ]; then
		printf 'manual-upgrade: true\n\n'
	fi
	printf "## What's new\n\n<!-- taskto:highlights -->\n%s\n<!-- /taskto:highlights -->\n\n" "$CHANGELOG"
	if ! blank "${NOTES:-}"; then
		printf '## For server operators\n\n%s\n\n' "$NOTES"
	fi
} >"$head"
cat "$head" >"$body"
if [ $# -ge 1 ] && [ -s "$1" ]; then
	{
		printf '<details>\n<summary>Pull requests in this release</summary>\n\n'
		cat "$1"
		printf '\n</details>\n'
	} >"$full"
	if [ $(($(wc -c <"$head") + $(wc -c <"$full"))) -le "$limit" ]; then
		cat "$full" >>"$body"
	else
		{
			printf 'Pull requests in this release: too many to list here.\n'
			link=$(grep -m1 '^\*\*Full Changelog\*\*' "$1" || true)
			if [ -n "$link" ]; then
				printf '\n%s\n' "$link"
			fi
		} >>"$body"
	fi
fi
if [ "$(wc -c <"$body")" -gt "$limit" ]; then
	echo "release-body.sh: the changelog and notes alone make a body over $limit bytes, which GitHub refuses" >&2
	exit 1
fi
cat "$body"
