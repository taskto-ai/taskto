#!/usr/bin/env bash
# What a person does with a file while windowcheck -files watches the page: it is its -during program.
#
#   files.sh KIND FILE
set -euo pipefail
kind=${1:?what is done} file=${2:?the file}
here=$(cd "$(dirname "$0")" && pwd)

window=$(xdotool search --onlyvisible --name '^taskto · ' | tail -n 1)
eval "$(xdotool getwindowgeometry --shell "$window")"
middle=($((X + WIDTH / 2)) $((Y + HEIGHT / 2)))

other=
trap '[ -z "$other" ] || kill "$other"' EXIT
from_another_program() {
	exec 3< <(exec python3 "$here/files.py" "$1" "$file")
	other=$!
	read -r -t 20 said <&3 && [ "$said" = ready ] || return 1
	sleep 1
}
drag() {
	xdotool mousemove "$1" "$2" sleep 0.5 mousedown 1 sleep 0.3
	for step in 1 2 3 4 5 6 7 8; do xdotool mousemove $(($1 + (middle[0] - $1) * step / 8)) $(($2 + (middle[1] - $2) * step / 8)) sleep 0.15; done
	xdotool sleep 0.7 mousemove $((middle[0] + 3)) "${middle[1]}" sleep 0.7 mouseup 1
}
paste() {
	xdotool windowfocus "$window" sleep 0.5 key --delay 1 ctrl+v "$@"
}

case $kind in
drop | drop_refused) from_another_program drag || exit 1; drag 100 950 ;;
page_drag) drag $((X + 200)) $((Y + 200)) ;;
paste) from_another_program copy || exit 1; paste ;;
paste_fast) from_another_program copy || exit 1; paste ctrl+v ctrl+v ctrl+v ctrl+v ;;
link_paste) from_another_program link || exit 1; paste ;;
page_copy) xdotool mousemove "${middle[@]}" sleep 0.5 click 1 sleep 1; paste ;;
*) echo "files.sh: $kind?" >&2 && exit 1 ;;
esac
sleep 1
