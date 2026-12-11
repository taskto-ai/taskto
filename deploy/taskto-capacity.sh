#!/usr/bin/env bash
# The host's capacity report for Server admin (docs/capacity-report.md). Run on the host, as root,
# by taskto-capacity.timer every 15 minutes; never from the server, which has no Docker socket
# and no way to start it.
#
#   taskto-capacity
#
# It measures four things the server's container can't see and writes them, as numbers only, to
# $REPORT/report.json (default /var/lib/taskto-capacity/report), which compose.yaml mounts
# read-only into the server (deploy/safety-check.sh checks it is the server's alone, read-only):
#
#   archives             the count and the logical bytes of the updater's own backup archives in
#                        $BACKUPS (before-update-from-X-to-Y-TIME.tar.gz, regular files only), and
#                        apart the partial files of a backup that was interrupted (the same name
#                        and .part). Logical sizes, not reclaimable disk space.
#   archive_filesystem   the total and available bytes of the filesystem $BACKUPS is on (what a
#                        non-root user can use, as the server's own figure for its data).
#   docker_images_bytes  the size `docker system df` gives for all images of the host (shared layers
#                        once, other services' images included, as Docker rounds it): not what a
#                        prune would free.
#
# A part that can't be measured is left out, never zero: a missing archive directory, one that
# can't be listed (find reports its own failure), a failing `stat`, a filesystem of no blocks, no
# Docker, an answer of Docker's that isn't understood. The report never holds a name, a
# path, an image or any text of the host: its fields are a version, a time and integers. This
# script changes nothing else: it prunes nothing, removes nothing but its own temporary files,
# and runs no Docker command but `system df`.
#
# The report directory is the collector's alone: it must belong to $OWNER with every directory
# above it and every directory a link on the way leads through, and no one else may write any of
# them (trusted_walk, which follows each link itself and gives the one real path the collector
# then uses), or nothing is written, and nothing is created or changed on the way to that answer:
# a directory that exists is never given other permissions, and only a missing one is made, after
# everything that exists has been checked. The report is made in a new temporary file in that
# directory (mktemp, created exclusively), synced and moved into place, and the directory is
# synced after the move, so the server sees the old report or the new one, never part of one,
# and nothing it could plant is written through. A run that can't write leaves the old report,
# which the reader calls stale once it is an hour old.
#
# Settings: /etc/taskto/install.env (or the environment, which wins):
#   TASKTO_CAPACITY_REPORT  the report directory (default /var/lib/taskto-capacity/report; set
#                           TASKTO_CAPACITY_REPORT_SOURCE in /srv/taskto/.env to the same path)
# Every outside command and place is a variable (DOCKER, FLOCK, TIMEOUT, the TASKTO_* paths below),
# so cmd/taskto/capacity_test.go runs it against fakes.
#
# Exit status: 0 written (or another run is going); 1 nothing written (the lines above say why);
# 2 a bad argument.
set -euo pipefail
export LC_ALL=C

DOCKER=${DOCKER:-docker}
FLOCK=${FLOCK:-flock}
TIMEOUT=${TIMEOUT:-timeout}
INSTALL_ENV=${TASKTO_UPDATE_INSTALL_ENV:-/etc/taskto/install.env}
BACKUPS=${TASKTO_UPDATE_BACKUPS:-/var/backups/taskto}
LOCK=${TASKTO_CAPACITY_LOCK:-/run/taskto-capacity.lock}
OWNER=${TASKTO_CAPACITY_OWNER:-0}
TRUSTED_ROOT=${TASKTO_CAPACITY_TRUSTED_ROOT:-/}
DOCKER_TIMEOUT=${TASKTO_CAPACITY_DOCKER_TIMEOUT:-60}
MAX_INT=${TASKTO_CAPACITY_MAX_INT:-9007199254740991}
ARCHIVE_RE='^before-update-from-[A-Za-z0-9.]+-to-[A-Za-z0-9.]+-[0-9]{8}-[0-9]{6}\.tar\.gz$'
PARTIAL_RE='^before-update-from-[A-Za-z0-9.]+-to-[A-Za-z0-9.]+-[0-9]{8}-[0-9]{6}\.tar\.gz\.part$'
SIZE_RE='^([0-9]+(\.[0-9]+)?)(B|kB|MB|GB|TB|PB)$'

log() { printf 'taskto-capacity: %s\n' "$*"; }

envget() { { sed -n "s/^$2=//p" "$1" 2>/dev/null || true; } | tail -n 1 | sed "s/^'//; s/'\$//"; }
setting() {
	local v=${!1:-}
	[ -n "$v" ] || v=$(envget "$INSTALL_ENV" "$1")
	printf '%s' "${v:-$2}"
}
REPORT=$(setting TASKTO_CAPACITY_REPORT /var/lib/taskto-capacity/report)

if [ $# -gt 0 ]; then
	echo "usage: taskto-capacity" >&2
	exit 2
fi

exec 9>"$LOCK"
"$FLOCK" -n 9 || {
	log "another run is going: nothing to do"
	exit 0
}

TRUSTED_REAL=/
TRUSTED_MISSING=()
MAX_HOPS=40

# trusted_walk PATH: resolves PATH one component at a time, in the collector's own steps, never
# the kernel's: every directory entered (and every directory a link leads through) up to
# $TRUSTED_ROOT is owned by $OWNER and not writable by its group or others, and every link on the
# way is $OWNER's. A path or a link's target with a newline or any other control character is
# refused, and a target is read with its last character kept (command substitution would drop a
# newline there and lead somewhere else). On success TRUSTED_REAL is the real path of the deepest
# directory that exists (no link in it) and TRUSTED_MISSING the plain names that don't exist below
# it; nothing is made.
trusted_walk() {
	local cur=/ part next info t u m target hops=0 i=0
	local -a todo rest=()
	TRUSTED_REAL=/
	TRUSTED_MISSING=()
	case /$1/ in */../* | */./*) return 1 ;; esac
	[[ $1 == /* && $1 != *[[:cntrl:]]* ]] || return 1
	IFS=/ read -ra todo <<<"${1#/}"
	while [ "$i" -lt "${#todo[@]}" ]; do
		part=${todo[$i]}
		i=$((i + 1))
		if [ "${#TRUSTED_MISSING[@]}" -gt 0 ]; then
			case $part in
			"" | .) ;;
			..) return 1 ;;
			*) TRUSTED_MISSING+=("$part") ;;
			esac
			continue
		fi
		case $part in
		"" | .) continue ;;
		..)
			cur=${cur%/*}
			cur=${cur:-/}
			continue
			;;
		esac
		next=${cur%/}/$part
		if ! info=$(stat -c '%F|%u|%a' -- "$next" 2>/dev/null); then
			{ [ ! -e "$next" ] && [ ! -L "$next" ]; } || return 1
			TRUSTED_MISSING+=("$part")
			continue
		fi
		IFS='|' read -r t u m <<<"$info"
		if [[ $next == "$TRUSTED_ROOT" || $next == "${TRUSTED_ROOT%/}"/* ]]; then
			[ "$u" = "$OWNER" ] || return 1
			if [ "$t" != "symbolic link" ]; then
				[ $((8#$m & 8#022)) -eq 0 ] || return 1
			fi
		fi
		if [ "$t" = "symbolic link" ]; then
			hops=$((hops + 1))
			[ "$hops" -le "$MAX_HOPS" ] || return 1
			target=$(
				readlink -n -- "$next" || exit 1
				printf x
			) || return 1
			target=${target%x}
			[ -n "$target" ] && [[ $target != *[[:cntrl:]]* ]] || return 1
			rest=("${todo[@]:$i}")
			IFS=/ read -ra todo <<<"$target"
			[[ $target == /* ]] && cur=/
			if [ "${#rest[@]}" -gt 0 ]; then todo+=("${rest[@]}"); fi
			i=0
			continue
		fi
		[ "$t" = directory ] || return 1
		cur=$next
	done
	TRUSTED_REAL=$cur
}

is_int() { [[ $1 =~ ^(0|[1-9][0-9]{0,15})$ ]] && [ "$1" -le "$MAX_INT" ]; }

archives=null filesystem=null images=null

BACKUPS_REAL=

resolve_backups() {
	[ -n "$BACKUPS_REAL" ] && return 0
	trusted_walk "$BACKUPS" && [ "${#TRUSTED_MISSING[@]}" -eq 0 ] && [ -d "$TRUSTED_REAL" ] || return 1
	BACKUPS_REAL=$TRUSTED_REAL
}

measure_archives() {
	local listing size b n=0 bytes=0 pn=0 pbytes=0
	resolve_backups || return 1
	listing=$(find "$BACKUPS_REAL" -mindepth 1 -maxdepth 1 -type f -name 'before-update-from-*-to-*.tar.gz*' ! -name '*[!A-Za-z0-9.-]*' -printf '%s %f\n') || return 1
	while read -r size b; do
		[ -n "$b" ] || continue
		is_int "$size" || return 1
		if [[ $b =~ $ARCHIVE_RE ]]; then
			n=$((n + 1))
			bytes=$((bytes + size))
		elif [[ $b =~ $PARTIAL_RE ]]; then
			pn=$((pn + 1))
			pbytes=$((pbytes + size))
		fi
		is_int "$bytes" && is_int "$pbytes" || return 1
	done <<<"$listing"
	archives=$(jq -cn --argjson n "$n" --argjson b "$bytes" --argjson pn "$pn" --argjson pb "$pbytes" \
		'{count: $n, bytes: $b, partial_count: $pn, partial_bytes: $pb}') || return 1
}

measure_filesystem() {
	local info unit blocks avail
	resolve_backups || return 1
	info=$(stat -f -c '%S %b %a' -- "$BACKUPS_REAL") || return 1
	read -r unit blocks avail <<<"$info"
	is_int "$unit" && is_int "$blocks" && is_int "$avail" || return 1
	[ "$unit" -gt 0 ] && [ "$blocks" -gt 0 ] && [ "$avail" -le "$blocks" ] || return 1
	[ "$blocks" -le $((MAX_INT / unit)) ] || return 1
	filesystem=$(jq -cn --argjson t $((blocks * unit)) --argjson a $((avail * unit)) '{total_bytes: $t, available_bytes: $a}') || return 1
}

measure_images() {
	local out size bytes
	out=$("$TIMEOUT" "$DOCKER_TIMEOUT" "$DOCKER" system df --format '{{json .}}' </dev/null 2>/dev/null) || return 1
	size=$(jq -rs '[.[] | select(type == "object" and .Type == "Images") | .Size] | if length == 1 and (.[0] | type) == "string" then .[0] else empty end' <<<"$out" 2>/dev/null) || return 1
	[[ $size =~ $SIZE_RE ]] || return 1
	bytes=$(jq -nr --arg n "${BASH_REMATCH[1]}" --arg u "${BASH_REMATCH[3]}" \
		'{B: 1, kB: 1000, MB: 1000000, GB: 1000000000, TB: 1000000000000, PB: 1000000000000000}[$u] as $m | ($n | tonumber) * $m | round | tostring') || return 1
	is_int "$bytes" || return 1
	images=$bytes
}

measure() {
	local what=$1
	shift
	"$@" || log "$what: not measured"
}

write_report() {
	local dir f tmp part
	[[ $REPORT =~ ^/[A-Za-z0-9_./-]+$ ]] || {
		log "$REPORT isn't an absolute path of plain characters"
		return 1
	}
	untrusted() {
		log "$REPORT, or a directory above it, isn't owned by uid $OWNER or can be written by others: nothing is written there"
	}
	trusted_walk "$REPORT" || {
		untrusted
		return 1
	}
	if [ "${#TRUSTED_MISSING[@]}" -gt 0 ]; then
		dir=$TRUSTED_REAL
		for part in "${TRUSTED_MISSING[@]}"; do
			dir=${dir%/}/$part
			mkdir -m 755 -- "$dir" || return 1
		done
		{ trusted_walk "$REPORT" && [ "${#TRUSTED_MISSING[@]}" -eq 0 ]; } || {
			untrusted
			return 1
		}
	fi
	dir=$TRUSTED_REAL
	f=$dir/report.json
	rm -f -- "$dir"/.report.*
	tmp=$(mktemp "$dir/.report.XXXXXXXX") || return 1
	if ! jq -cn --arg collected "$(date -u +%Y-%m-%dT%H:%M:%SZ)" --argjson archives "$archives" --argjson fs "$filesystem" --argjson images "$images" '
		{version: 1, collected: $collected}
		+ (if $archives == null then {} else {archives: $archives} end)
		+ (if $fs == null then {} else {archive_filesystem: $fs} end)
		+ (if $images == null then {} else {docker_images_bytes: $images} end)' >"$tmp" ||
		! chmod 644 "$tmp" || ! sync -- "$tmp" || ! mv -f -T "$tmp" "$f"; then
		rm -f "$tmp"
		return 1
	fi
	sync -- "$dir" || {
		log "$f is in place, but its directory couldn't be synced: it may not survive a crash"
		return 1
	}
}

measure "the update archives" measure_archives
measure "the archive filesystem" measure_filesystem
measure "Docker's images" measure_images
write_report || {
	log "can't write $REPORT/report.json"
	exit 1
}
log "wrote $REPORT/report.json"
