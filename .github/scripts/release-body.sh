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
#   4. the list of pull requests, folded, when there is one.
# The workflow has refused a CHANGELOG or NOTES with a manual-upgrade line before this runs.
# cmd/taskto/release_notes_test.go runs it on samples.
set -euo pipefail

blank() { [ -z "$(printf '%s' "$1" | tr -d '[:space:]')" ]; }

if [ "${MANUAL_UPGRADE:-false}" = true ]; then
	printf 'manual-upgrade: true\n\n'
fi
printf "## What's new\n\n<!-- taskto:highlights -->\n%s\n<!-- /taskto:highlights -->\n\n" "$CHANGELOG"
if ! blank "${NOTES:-}"; then
	printf '## For server operators\n\n%s\n\n' "$NOTES"
fi
if [ $# -ge 1 ] && [ -s "$1" ]; then
	printf '<details>\n<summary>Pull requests in this release</summary>\n\n'
	cat "$1"
	printf '\n</details>\n'
fi
