#!/usr/bin/env bash
# release-highlights.sh: the approved changelog's text per language, as a JSON object
# ({"en": "…", "pt-BR": "…"}) on standard output (docs/releasing.md#the-changelog).
#
#   release-highlights.sh          reads the changelog itself on standard input (the Release
#                                  workflow runs it so a bad changelog stops the release);
#   release-highlights.sh body     reads a GitHub Release's body and takes the changelog from
#                                  between the two marker lines .github/scripts/release-body.sh
#                                  writes around it, which must be there once, right under
#                                  "## What's new" (the Images workflow packages that, and
#                                  nothing from the dispatching person, after it has checked
#                                  the text's digest against the one in the tag).
#
# The output is compact, with sorted keys, so the same text always has the same digest
# (.github/scripts/release-digest.sh). The text before the first language line is English; a
# line `<!-- taskto:lang pt-BR -->` starts the Brazilian Portuguese text. Any other line with
# `taskto:` in it, an empty English text, an empty or repeated language, or (in a body) markers
# that aren't the changelog's, fail with a message on standard error and no output.
# cmd/taskto/release_notes_test.go runs it on samples.
set -euo pipefail

fail() { echo "release-highlights: $*" >&2; exit 1; }

begin='<!-- taskto:highlights -->'
end='<!-- /taskto:highlights -->'
text=$(tr -d '\r')

if [ "${1:-}" = body ]; then
	[ "$(grep -cxF "$begin" <<<"$text")" -eq 1 ] && [ "$(grep -cxF "$end" <<<"$text")" -eq 1 ] ||
		fail "the release body must have the marked changelog exactly once"
	picked=""
	state=before
	previous=""
	while IFS= read -r line || [ -n "$line" ]; do
		case $state in
		before)
			if [ "$line" = "$begin" ]; then
				[ "$previous" = "## What's new" ] || fail "the marked text isn't under \"What's new\""
				state=inside
			elif [ -n "${line//[[:space:]]/}" ]; then
				previous=$line
			fi
			;;
		inside)
			if [ "$line" = "$end" ]; then
				state=after
				break
			fi
			picked+="$line"$'\n'
			;;
		esac
	done <<<"$text"
	[ "$state" = after ] || fail "the release has no marked changelog"
	text=$picked
fi

en_text=""
pt_text=""
has_pt=false
lang=en
while IFS= read -r line || [ -n "$line" ]; do
	case $line in
	'<!-- taskto:lang pt-BR -->')
		[ "$has_pt" = false ] || fail "pt-BR is there twice"
		has_pt=true
		lang="pt-BR"
		;;
	*taskto:*) fail "a line with taskto: that isn't a language line" ;;
	*)
		if [ "$lang" = en ]; then en_text+="$line"$'\n'; else pt_text+="$line"$'\n'; fi
		;;
	esac
done <<<"$text"

trim() { printf '%s' "$1" | awk 'NF { found = 1 } found { lines[++n] = $0 } END { while (n > 0 && lines[n] ~ /^[[:space:]]*$/) n--; for (i = 1; i <= n; i++) printf "%s%s", lines[i], (i < n ? "\n" : "") }'; }

en=$(trim "$en_text")
[ -n "$en" ] || fail "the English text is empty"
out=$(jq -n --arg en "$en" '{en: $en}')
if [ "$has_pt" = true ]; then
	pt=$(trim "$pt_text")
	[ -n "$pt" ] || fail "the pt-BR text is empty"
	out=$(jq -n --argjson out "$out" --arg pt "$pt" '$out + {"pt-BR": $pt}')
fi
printf '%s\n' "$out" | jq -cS .
