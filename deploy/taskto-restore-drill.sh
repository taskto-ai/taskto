#!/usr/bin/env bash
# The host's restore drill (docs/restore-drill-report.md, runbook step 17). Run on the host, as
# root, by hand or by taskto-restore-drill.timer; never from the server, which has no Docker
# socket, no restic and no way to start it.
#
#   taskto-restore-drill
#
# It takes the latest snapshot out of the backup repository, restores it into a scratch volume
# with `taskto restore -verify -require-sealed` in a container with no network, starts a server on
# that copy (no network, no agent runtime, no environment but TASKTO_AGENT=false), checks that it
# becomes healthy and holds an owner account, removes everything it made, and writes the result to
# $REPORT/drill.json as numbers and one closed result code (docs/restore-drill-report.md):
#
#   no_snapshot     the repository has no snapshot
#   restore_failed  the snapshots couldn't be listed, the snapshot couldn't be fetched, or the
#                   restore failed before its verification ran, or the restored size or the
#                   verification's time couldn't be read
#   verify_failed   `taskto restore -verify` refused the restored data
#   not_healthy     the restored server didn't become healthy, or didn't answer
#   no_owner        it started with no owner account: an empty snapshot
#   cleanup_failed  everything passed, but the scratch container or volume couldn't be removed
#   interrupted     the run was stopped (a signal) or ended by an error of its own
#   passed          every step passed and everything it made is gone
#
# The drill container gets no production secret: nothing is copied or mounted into it but the
# restored scratch volume, and its only variable is TASKTO_AGENT=false. The restore container also
# gets the install's removals log (docs/install.md#the-removals-log), the volume
# taskto_removals-log, read-only, so the restore replays it as a real one would; on an install
# that has no such volume it restores with -without-removals-log, and says so. It never mounts the drill
# report directory (deploy/safety-check.sh allows only the server to): this script writes
# drill.json itself, after every container has ended. It never touches the live data volume or
# the install's own containers: what it creates is named taskto-restore-drill-RUN (RUN is the time
# and process of the run) and labelled ai.taskto.restore-drill, and it removes only that, and the
# leftovers of an earlier run of its own that was killed (the same label and the same name form).
#
# The snapshot is fetched into a file in $WORK (root's, mode 700) first, so the fetch and the
# restore are timed apart; it is removed at the end. It needs the disk for the archive and for one
# more copy of the data.
#
# The report directory is the drill's alone, checked as the capacity collector checks its own
# (deploy/taskto-capacity.sh): owned by $OWNER with every directory above it and every link on the
# way, and nobody else may write any of them (trusted_walk), checked before the drill starts and
# again before it writes; the file is made in a new temporary file there (mktemp), synced and
# moved into place, and the directory is synced after, so the server sees the old report or the
# new one, never part of one. A path that isn't trusted means the drill doesn't run.
#
# Settings: /etc/taskto/install.env (or the environment, which wins):
#   TASKTO_BACKUPS               must be "on", or there is no drill
#   TASKTO_REGISTRY, TASKTO_VERSION   the image the drill restores and starts: REGISTRY/taskto:VERSION
#   TASKTO_RESTORE_DRILL_REPORT  the report directory (default /var/lib/taskto-restore-drill/report;
#                                set TASKTO_RESTORE_DRILL_SOURCE in /srv/taskto/.env to the same path)
#   TASKTO_RESTORE_DRILL_WORK    where the archive is staged (default /var/lib/taskto-restore-drill/work)
# Every outside command and place is a variable (DOCKER, FLOCK, TIMEOUT, the TASKTO_* paths below),
# so cmd/taskto/restore_drill_test.go runs it against fakes.
#
# Exit status: 0 passed (or another run is going, or backups are off); 1 any other result, or
# nothing could be written; 2 a bad argument.
set -euo pipefail
export LC_ALL=C
umask 077

DOCKER=${DOCKER:-docker}
FLOCK=${FLOCK:-flock}
TIMEOUT=${TIMEOUT:-timeout}
INSTALL_ENV=${TASKTO_UPDATE_INSTALL_ENV:-/etc/taskto/install.env}
COMPOSE_DIR=${TASKTO_RESTORE_DRILL_COMPOSE_DIR:-/srv/taskto}
LOCK=${TASKTO_RESTORE_DRILL_LOCK:-/run/taskto-restore-drill.lock}
OWNER=${TASKTO_RESTORE_DRILL_OWNER:-0}
TRUSTED_ROOT=${TASKTO_RESTORE_DRILL_TRUSTED_ROOT:-/}
FETCH_TIMEOUT=${TASKTO_RESTORE_DRILL_FETCH_TIMEOUT:-3600}
RESTORE_TIMEOUT=${TASKTO_RESTORE_DRILL_RESTORE_TIMEOUT:-3600}
HEALTH_TIMEOUT=${TASKTO_RESTORE_DRILL_HEALTH_TIMEOUT:-180}
DOCKER_TIMEOUT=${TASKTO_RESTORE_DRILL_DOCKER_TIMEOUT:-120}
POLL=${TASKTO_RESTORE_DRILL_POLL:-3}
MAX_INT=${TASKTO_RESTORE_DRILL_MAX_INT:-9007199254740991}
LABEL=ai.taskto.restore-drill
REMOVALS_VOLUME=taskto_removals-log
NAME_RE='^taskto-restore-drill-[0-9]{14}-[0-9]+(-restore|-size)?$'

log() { printf 'taskto-restore-drill: %s\n' "$*"; }

envget() { { sed -n "s/^$2=//p" "$1" 2>/dev/null || true; } | tail -n 1 | sed "s/^'//; s/'\$//"; }
setting() {
	local v=${!1:-}
	[ -n "$v" ] || v=$(envget "$INSTALL_ENV" "$1")
	printf '%s' "${v:-$2}"
}
REPORT=$(setting TASKTO_RESTORE_DRILL_REPORT /var/lib/taskto-restore-drill/report)
WORK=$(setting TASKTO_RESTORE_DRILL_WORK /var/lib/taskto-restore-drill/work)
BACKUPS=$(setting TASKTO_BACKUPS off)
REGISTRY=$(setting TASKTO_REGISTRY "")
VERSION=$(setting TASKTO_VERSION "")

if [ $# -gt 0 ]; then
	echo "usage: taskto-restore-drill" >&2
	exit 2
fi

exec 9>"$LOCK"
"$FLOCK" -n 9 || {
	log "another run is going: nothing to do"
	exit 0
}

if [ "$BACKUPS" != on ]; then
	log "backups are off: no drill"
	exit 0
fi
IMAGE=$REGISTRY/taskto:$VERSION
if [ -z "$REGISTRY" ] || [ -z "$VERSION" ] || ! [[ $IMAGE =~ ^[A-Za-z0-9_./:@-]+$ ]]; then
	log "TASKTO_REGISTRY and TASKTO_VERSION don't name an image: nothing to restore with"
	exit 1
fi

TRUSTED_REAL=/
TRUSTED_MISSING=()
MAX_HOPS=40

# trusted_walk PATH: resolves PATH one component at a time, in the drill's own steps, never the
# kernel's: every directory entered (and every directory a link leads through) up to $TRUSTED_ROOT
# is owned by $OWNER and not writable by its group or others, and every link on the way is
# $OWNER's. A path or a link's target with a newline or any other control character is refused,
# and a target is read with its last character kept (command substitution would drop a newline
# there and lead somewhere else). On success TRUSTED_REAL is the real path of the deepest
# directory that exists (no link in it) and TRUSTED_MISSING the plain names that don't exist below
# it; nothing is made. It is the capacity collector's, word for word.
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

# trusted_dir PATH MODE: PATH is a directory only $OWNER can write, as trusted_walk says. A
# directory that exists is never given other permissions; only what is missing is made, with MODE,
# after everything that exists has been checked, and the whole path is checked again.
trusted_dir() {
	local path=$1 mode=$2 dir part
	[[ $path =~ ^/[A-Za-z0-9_./-]+$ ]] || return 1
	trusted_walk "$path" || return 1
	if [ "${#TRUSTED_MISSING[@]}" -gt 0 ]; then
		dir=$TRUSTED_REAL
		for part in "${TRUSTED_MISSING[@]}"; do
			dir=${dir%/}/$part
			mkdir -m "$mode" -- "$dir" || return 1
		done
		trusted_walk "$path" && [ "${#TRUSTED_MISSING[@]}" -eq 0 ] || return 1
	fi
}

is_int() { [[ $1 =~ ^(0|[1-9][0-9]{0,15})$ ]] && [ "$1" -le "$MAX_INT" ]; }
now_ms() {
	local n
	n=$(date +%s%N) && is_int "$((n / 1000000))" && echo $((n / 1000000))
}

RUN=$(date -u +%Y%m%d%H%M%S)-$$
NAME=taskto-restore-drill-$RUN
RESULT=interrupted
AGE=null FETCH=null RESTORE=null VERIFY=null HEALTHY=null BYTES=null
CREATED=0
WORK_RUN=

trusted_dir "$REPORT" 755 || {
	log "$REPORT isn't an absolute path of plain characters, or it or a directory above it isn't owned by uid $OWNER or can be written by others: no drill"
	exit 1
}
trusted_dir "$WORK" 700 || {
	log "$WORK isn't an absolute path of plain characters, or it or a directory above it isn't owned by uid $OWNER or can be written by others: no drill"
	exit 1
}
WORK_REAL=$TRUSTED_REAL

docker_quiet() { "$TIMEOUT" "$DOCKER_TIMEOUT" "$DOCKER" "$@" </dev/null >/dev/null 2>&1; }

# remove_own NAME...: removes the containers and the volume this run made, by their names. A thing
# that is still there afterwards is a failure.
remove_own() {
	local n failed=0
	for n in "$@"; do
		for _ in 1 2; do
			docker_quiet rm -f "$n" || true
			docker_quiet container inspect "$n" || break
			sleep 1
		done
		if docker_quiet container inspect "$n"; then failed=1; fi
	done
	return $failed
}

remove_volume() {

	for _ in 1 2; do
		docker_quiet volume rm "$1" || true
		docker_quiet volume inspect "$1" || return 0
		sleep 1
	done
	return 1
}

cleanup() {
	local ok=0
	if [ "$CREATED" = 1 ]; then
		remove_own "$NAME-size" "$NAME-restore" "$NAME" || ok=1
		remove_volume "$NAME" || ok=1
	fi
	if [ -n "$WORK_RUN" ]; then rm -rf -- "$WORK_RUN" || ok=1; fi
	return $ok
}

# sweep_leftovers: the containers and volumes an earlier run of this script made and was killed
# before it removed (the lock says no other run is going): only those with the drill's label and
# the form of its names, and never this run's.
sweep_leftovers() {
	local n
	while read -r n; do
		[[ $n =~ $NAME_RE ]] && [ "${n%-restore}" != "$NAME" ] && [ "${n%-size}" != "$NAME" ] && [ "$n" != "$NAME" ] || continue
		log "removing the leftover container $n of an earlier run"
		docker_quiet rm -f "$n" || true
	done < <("$TIMEOUT" "$DOCKER_TIMEOUT" "$DOCKER" ps -a --filter "label=$LABEL" --format '{{.Names}}' </dev/null 2>/dev/null || true)
	while read -r n; do
		[[ $n =~ $NAME_RE ]] && [ "$n" != "$NAME" ] || continue
		log "removing the leftover volume $n of an earlier run"
		docker_quiet volume rm "$n" || true
	done < <("$TIMEOUT" "$DOCKER_TIMEOUT" "$DOCKER" volume ls -q --filter "label=$LABEL" </dev/null 2>/dev/null || true)
}

write_report() {
	local dir tmp
	trusted_dir "$REPORT" 755 || {
		log "$REPORT, or a directory above it, isn't owned by uid $OWNER or can be written by others: nothing is written there"
		return 1
	}
	dir=$TRUSTED_REAL
	rm -f -- "$dir"/.drill.*
	tmp=$(mktemp "$dir/.drill.XXXXXXXX") || return 1
	if ! jq -cn --arg collected "$(date -u +%Y-%m-%dT%H:%M:%SZ)" --arg result "$RESULT" \
		--argjson age "$AGE" --argjson fetch "$FETCH" --argjson restore "$RESTORE" \
		--argjson verify "$VERIFY" --argjson healthy "$HEALTHY" --argjson bytes "$BYTES" '
		{version: 1, collected: $collected, result: $result}
		+ ([["snapshot_age_seconds", $age], ["fetch_ms", $fetch], ["restore_ms", $restore], ["verify_ms", $verify],
		    ["healthy_ms", $healthy], ["bytes", $bytes]]
		   | map(select(.[1] != null) | {(.[0]): .[1]}) | add // {})' >"$tmp" ||
		! chmod 644 "$tmp" || ! sync -- "$tmp" || ! mv -f -T "$tmp" "$dir/drill.json"; then
		rm -f "$tmp"
		return 1
	fi
	sync -- "$dir" || {
		log "$dir/drill.json is in place, but its directory couldn't be synced: it may not survive a crash"
		return 1
	}
}

finish() {
	local status=$?
	trap - EXIT
	trap '' INT TERM HUP
	cleanup || {
		log "couldn't remove everything the drill made"
		[ "$RESULT" != passed ] || RESULT=cleanup_failed
	}
	if [ "$RESULT" = passed ] && [[ $AGE$FETCH$RESTORE$VERIFY$HEALTHY$BYTES == *null* ]]; then
		RESULT=restore_failed
	fi
	if ! write_report; then
		log "can't write $REPORT/drill.json"
		exit 1
	fi
	log "result $RESULT, written to $REPORT/drill.json"
	[ "$RESULT" = passed ] || exit 1
	exit 0
}

stop() {
	RESULT=$1
	shift
	log "$*"
	return 1
}

ask() {
	"$TIMEOUT" "$DOCKER_TIMEOUT" "$DOCKER" exec "$NAME" /nodejs/bin/node -e "fetch('http://127.0.0.1:8080$1').then(r => r.text()).then(console.log, () => process.exit(1))" </dev/null
}

SIZE_JS="const fs=require('fs'),p=require('path');let n=0;const w=d=>{for(const e of fs.readdirSync(d,{withFileTypes:true})){const f=p.join(d,e.name);if(e.isDirectory())w(f);else if(e.isFile())n+=fs.lstatSync(f).size}};w('/data');console.log(n)"

drill() {
	local listed count taken epoch archive errlog t0 t1 elapsed total out needed deadline status

	listed=$(cd "$COMPOSE_DIR" && "$TIMEOUT" "$DOCKER_TIMEOUT" "$DOCKER" compose run --rm -T backup snapshots --latest 1 --json </dev/null 2>/dev/null) ||
		{ stop restore_failed "the repository's snapshots can't be listed"; return 1; }
	count=$(jq -e 'if type == "array" then length else error("not a list") end' <<<"$listed" 2>/dev/null) ||
		{ stop restore_failed "the repository's snapshot list isn't understood"; return 1; }
	[ "$count" -gt 0 ] || { stop no_snapshot "the repository has no snapshot"; return 1; }
	taken=$(jq -r '.[-1].time | capture("^(?<d>[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2})(\\.[0-9]+)?(?<z>Z|[+-][0-9]{2}:[0-9]{2})$")
		| ((.d + "Z") | fromdateiso8601) - (if .z == "Z" then 0 else ((.z[0:1] + "1") | tonumber) * ((.z[1:3] | tonumber) * 3600 + (.z[4:6] | tonumber) * 60) end)' <<<"$listed" 2>/dev/null) ||
		{ stop restore_failed "the snapshot's time isn't understood"; return 1; }
	epoch=$(date +%s)
	AGE=$((epoch - taken))
	{ is_int "$AGE" && [ "$AGE" -ge 0 ]; } || { AGE=null; stop restore_failed "the snapshot's time is in the future or out of range"; return 1; }

	WORK_RUN=$(mktemp -d "$WORK_REAL/run.XXXXXXXX") || { stop restore_failed "can't make a staging directory in $WORK"; return 1; }
	archive=$WORK_RUN/snapshot.tar
	errlog=$WORK_RUN/restore.log
	CREATED=1

	t0=$(now_ms)
	(cd "$COMPOSE_DIR" && "$TIMEOUT" "$FETCH_TIMEOUT" "$DOCKER" compose run --rm -T backup dump latest /taskto.tar </dev/null >"$archive") &&
		[ -s "$archive" ] || { stop restore_failed "the snapshot couldn't be fetched"; return 1; }
	t1=$(now_ms)
	FETCH=$((t1 - t0))

	"$TIMEOUT" "$DOCKER_TIMEOUT" "$DOCKER" volume create --label "$LABEL=$RUN" "$NAME" </dev/null >/dev/null ||
		{ stop restore_failed "the scratch volume couldn't be made"; return 1; }

	removals_mount=() removals_flag=()
	if docker_quiet volume inspect "$REMOVALS_VOLUME"; then
		removals_mount=(-v "$REMOVALS_VOLUME:/removals-log:ro" -e TASKTO_REMOVALS_LOG_DIR=/removals-log)
	else
		log "there is no removals log volume ($REMOVALS_VOLUME): the drill restores without it"
		removals_flag=(-without-removals-log)
	fi

	t0=$(now_ms)
	if ! "$TIMEOUT" "$RESTORE_TIMEOUT" "$DOCKER" run --rm -i --name "$NAME-restore" --label "$LABEL=$RUN" --network none \
		--cap-drop ALL --security-opt no-new-privileges:true -v "$NAME":/data "${removals_mount[@]}" "$IMAGE" restore -verify -require-sealed "${removals_flag[@]}" - <"$archive" 2>"$errlog"; then
		sed 's/^/taskto-restore-drill: restore: /' "$errlog" || true
		if grep -q '^taskto restore: verify ' "$errlog"; then
			stop verify_failed "taskto restore -verify refused the restored data" || true
		else
			stop restore_failed "the restore failed" || true
		fi
		return 1
	fi
	t1=$(now_ms)
	elapsed=$((t1 - t0))
	grep '^taskto restore: verify' "$errlog" | sed 's/^/taskto-restore-drill: /' || true
	total=$(sed -n 's/^  "total_ms": \([0-9]\{1,\}\),\{0,1\}$/\1/p' "$errlog" | tail -n 1)
	{ is_int "${total:-x}" && [ "$total" -le "$elapsed" ]; } || { stop restore_failed "the verification's time can't be read"; return 1; }
	VERIFY=$total
	RESTORE=$((elapsed - total))

	out=$("$TIMEOUT" "$DOCKER_TIMEOUT" "$DOCKER" run --rm --name "$NAME-size" --label "$LABEL=$RUN" --network none \
		--cap-drop ALL --security-opt no-new-privileges:true -v "$NAME":/data:ro --entrypoint /nodejs/bin/node "$IMAGE" -e "$SIZE_JS" </dev/null 2>/dev/null) ||
		{ stop restore_failed "the restored data's size can't be measured"; return 1; }
	is_int "${out:-x}" || { stop restore_failed "the restored data's size isn't understood"; return 1; }
	BYTES=$out

	t0=$(now_ms)
	"$TIMEOUT" "$DOCKER_TIMEOUT" "$DOCKER" run -d --name "$NAME" --label "$LABEL=$RUN" --network none \
		--cap-drop ALL --security-opt no-new-privileges:true -e TASKTO_AGENT=false -v "$NAME":/data "$IMAGE" </dev/null >/dev/null ||
		{ stop not_healthy "the restored server couldn't be started"; return 1; }
	deadline=$((SECONDS + HEALTH_TIMEOUT))
	while :; do
		status=$("$TIMEOUT" "$DOCKER_TIMEOUT" "$DOCKER" inspect -f '{{.State.Health.Status}}' "$NAME" </dev/null 2>/dev/null || true)
		[ "$status" != healthy ] || break
		if [ "$SECONDS" -ge "$deadline" ]; then
			"$TIMEOUT" "$DOCKER_TIMEOUT" "$DOCKER" logs --tail 20 "$NAME" </dev/null 2>&1 | sed 's/^/taskto-restore-drill: server: /' || true
			stop not_healthy "the restored server isn't healthy after ${HEALTH_TIMEOUT}s"
			return 1
		fi
		sleep "$POLL"
	done
	ask /healthz >/dev/null || { stop not_healthy "the restored server doesn't answer"; return 1; }
	needed=$(ask /api/setup | jq -r '.needed' 2>/dev/null) || needed=
	t1=$(now_ms)
	HEALTHY=$((t1 - t0))
	case $needed in
	false) ;;
	true) stop no_owner "the restored server has no owner: the snapshot is empty"; return 1 ;;
	*) stop not_healthy "the restored server's setup state isn't understood"; return 1 ;;
	esac
	return 0
}

trap finish EXIT
trap 'exit 143' INT TERM HUP
sweep_leftovers
if drill; then RESULT=passed; fi
