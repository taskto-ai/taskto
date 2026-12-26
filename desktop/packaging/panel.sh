#!/usr/bin/env bash
# The local panel in a package, from the repository's root. `make desktop-panel` builds it into
# desktop/panel/dist, which the app embeds; without it the app embeds a placeholder page and says
# nothing. No package may carry that page:
#
#   panel.sh            fails unless the panel is built
#   panel.sh PROGRAM    fails unless this finished program holds that panel, file by file
set -euo pipefail

panel=desktop/panel/dist
fail() {
	echo "panel: $*" >&2
	exit 1
}

[ -s "$panel/index.html" ] || fail "$panel/index.html is missing or empty: build the panel first, with make desktop-panel"
loaded=$(grep -oE '(src|href)="[^"]+"' "$panel/index.html" | cut -d'"' -f2 | sed 's|^\./||') || fail "$panel/index.html loads nothing"
while read -r file; do
	[ -s "$panel/$file" ] || fail "$panel/index.html loads $file, which is missing or empty"
done <<<"$loaded"
[ $# -gt 0 ] || exit 0

for file in index.html $loaded; do
	grep -qaF "panel/dist/$file" "$1" || fail "$1 doesn't hold $file of the panel"
done
while read -r line; do
	grep -qaF -- "$line" "$1" || fail "$1 holds another index.html than the panel's: $line"
done < <(grep -E '(src|href)=' "$panel/index.html" | tr -d '\r')
