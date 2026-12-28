#!/usr/bin/env bash
# The agent safety rules (docs/agent-safety.md, AGENTS.md), checked in the RUNNING containers of
# a Compose install. One script, two callers, so they can't drift: step 12 of deploy/INSTALL.md
# runs it over SSH (`vm < deploy/safety-check.sh`), and deploy/taskto-update.sh runs it after
# every update, and after a rollback. It changes nothing; it prints OK, or FAIL: and the
# first rule that doesn't hold, and exits 1. It never prints a value from a container's
# environment, only the names.
#
#   safety-check.sh                the running containers
#   safety-check.sh --static DIR   the same rules, on the Compose settings of the project
#                                  directory DIR as `docker compose config` renders them, with
#                                  nothing started: the updater runs it on a new version's
#                                  settings (with this install's .env and override) before
#                                  it changes anything. What only a running container shows
#                                  (a setuid program in the image, the network Docker made)
#                                  is left to the live check, which still runs after the start.
#
#   TASKTO_ROOT          the Compose project (default /srv/taskto)
#   DOCKER               the docker command (default docker)
#   TASKTO_UPDATE_STATE  the updater's state directory (default /var/lib/taskto-update), which the
#                        server may not see, except its public directory, read-only
#   TASKTO_UPDATE_PUBLIC the updater's public directory, where it writes the status the server
#                        reads (default: the setting of that name in TASKTO_UPDATE_INSTALL_ENV,
#                        /etc/taskto/install.env, which the updater reads too, else
#                        $TASKTO_UPDATE_STATE/public): the server may mount it read-only, never
#                        writable, whatever path or alias it is mounted by
#   TASKTO_UPDATE_REQUEST the directory where an operator's "Update now" puts its request (default:
#                        the setting of that name in install.env, else $TASKTO_UPDATE_STATE/request):
#                        the one place of the updater's that the server may write, and so the one
#                        host path it may mount read-write besides the public directory's read-only
#                        mount. Exactly that directory: not one above it or inside it, and no other
#                        service (the worker least of all) may mount it or anything that holds it
#   TASKTO_CAPACITY_REPORT the directory where the host's capacity collector writes its report
#                        (default: the setting of that name in install.env, else
#                        /var/lib/taskto-capacity/report): the server may mount exactly that
#                        directory, read-only, and nothing above it or inside it, and no other
#                        service may mount it or anything that holds it or is inside it, and what
#                        the server has at /capacity-report must be a read-only bind mount of exactly
#                        that directory (its resolved host path, type and mode are compared). It is a
#                        place of its own: not the updater's state, public or request directory,
#                        nor one above or inside any of them
#   TASKTO_RESTORE_DRILL_REPORT the directory where the host's restore drill writes drill.json
#                        (default: the setting of that name in install.env, else
#                        /var/lib/taskto-restore-drill/report): the same rules as the capacity
#                        report directory, with /restore-drill as the server's mount, and it is
#                        also a place apart from the capacity report directory
#
# The removals log (docs/install.md#the-removals-log) is the server's alone to write:
# TASKTO_REMOVALS_LOG_DIR is /removals-log, and what the server has there is exactly one named volume,
# writable, that is not the data volume a restore replaces, mounted once. The backup job (the services
# backup and backup-schedule, which send a copy with each backup) may mount that volume once,
# read-only, at /removals-log; no other service mounts it at all.
#
# Host paths are compared as the kernel reaches them: each path a container mounts (a bind
# mount, a named volume's `device`, a file-backed config or secret) and the two above are
# resolved first (`realpath -m`: symbolic links followed, `.` and `..` worked out, a part that
# doesn't exist yet taken as it is), so a link to the state is the state, and a path that only
# spells `..` but leads elsewhere is that other place.
#
# Compose is always given its inputs: the project name, DIR's .env, and DIR's compose.yaml and,
# when it exists, compose.override.yaml, and no other file (the updater refuses an install that
# has one). The same list the updater starts the stack with.
set -euo pipefail

DOCKER=${DOCKER:-docker}
mode=live dir=""
case ${1:-} in
"") ;;
--static)
	mode=static dir=${2:-}
	[ $# -eq 2 ] && [ -n "$dir" ] || {
		echo "usage: safety-check.sh [--static PROJECT-DIRECTORY]" >&2
		exit 2
	}
	dir=$(cd "$dir" && pwd)
	;;
*)
	echo "usage: safety-check.sh [--static PROJECT-DIRECTORY]" >&2
	exit 2
	;;
esac
cd "${TASKTO_ROOT:-/srv/taskto}"
base=${dir:-$PWD}
cargs=(--project-directory "$base" --project-name taskto --env-file "$base/.env" -f "$base/compose.yaml")
[ ! -e "$base/compose.override.yaml" ] || cargs+=(-f "$base/compose.override.yaml")
fail() {
	echo "FAIL: $*"
	exit 1
}
# docker, away from this script's own standard input (it may be the script itself).
d() { "$DOCKER" "$@" </dev/null; }
# docker compose, on the project's explicit inputs.
c() { d compose "${cargs[@]}" "$@"; }
# The protected paths, resolved: the updater's state, and its public directory.
state=$(realpath -m -- "${TASKTO_UPDATE_STATE:-/var/lib/taskto-update}") || fail "can't resolve the updater's state directory"
# Where the updater publishes is its setting in install.env, which a run by hand (step 12) doesn't
# have in its environment: the same source the updater reads, the environment first.
public=${TASKTO_UPDATE_PUBLIC:-}
if [ -z "$public" ]; then
	public=$({ sed -n "s/^TASKTO_UPDATE_PUBLIC=//p" "${TASKTO_UPDATE_INSTALL_ENV:-/etc/taskto/install.env}" 2>/dev/null || true; } | tail -n 1 | sed "s/^'//; s/'\$//")
fi
public=$(realpath -m -- "${public:-$state/public}") || fail "can't resolve the updater's public directory"
request=${TASKTO_UPDATE_REQUEST:-}
if [ -z "$request" ]; then
	request=$({ sed -n "s/^TASKTO_UPDATE_REQUEST=//p" "${TASKTO_UPDATE_INSTALL_ENV:-/etc/taskto/install.env}" 2>/dev/null || true; } | tail -n 1 | sed "s/^'//; s/'\$//")
fi
request=$(realpath -m -- "${request:-$state/request}") || fail "can't resolve the updater's request directory"
capacity=${TASKTO_CAPACITY_REPORT:-}
if [ -z "$capacity" ]; then
	capacity=$({ sed -n "s/^TASKTO_CAPACITY_REPORT=//p" "${TASKTO_UPDATE_INSTALL_ENV:-/etc/taskto/install.env}" 2>/dev/null || true; } | tail -n 1 | sed "s/^'//; s/'\$//")
fi
capacity=$(realpath -m -- "${capacity:-/var/lib/taskto-capacity/report}") || fail "can't resolve the capacity report directory"
drill=${TASKTO_RESTORE_DRILL_REPORT:-}
if [ -z "$drill" ]; then
	drill=$({ sed -n "s/^TASKTO_RESTORE_DRILL_REPORT=//p" "${TASKTO_UPDATE_INSTALL_ENV:-/etc/taskto/install.env}" 2>/dev/null || true; } | tail -n 1 | sed "s/^'//; s/'\$//")
fi
drill=$(realpath -m -- "${drill:-/var/lib/taskto-restore-drill/report}") || fail "can't resolve the restore drill report directory"
# jq: holds(PATH; READ_ONLY), on resolved paths (no `.`, `..` or links left in them): a mount of
# host path PATH lets the server see what is in the updater's state directory $state, other than
# its public directory read-only: the state itself, a directory above it, or anything under it; or
# lets it write the public directory $public, which may be outside the state: that directory, one
# above it, or one inside it, writable. Paths are compared by their parts.
# The request directory is the one exception: it is the server's to write, so a mount of exactly it
# holds nothing (whether it is inside the state or beside it); one above it that can write, or one
# inside it, does.
PARTS='def parts: split("/") | map(select(. != ""));
	def within($a; $b): ($a | length) <= ($b | length) and $b[0:($a | length)] == $a; '
HOLDS="$PARTS"'def holds($p; $ro): ($p | parts) as $p | ($state | parts) as $s | ($public | parts) as $u | ($request | parts) as $q
		| if $p == $q then false else
		  within($p; $s)
		or (within($s; $p) and ($p != $u or $ro != true))
		or ($ro != true and (within($p; $u) or within($u; $p)))
		or within($q; $p)
		or ($ro != true and within($p; $q)) end; '
# The request directory has to be a place of its own: not the state, the public directory, one above
# either, or inside the public directory (the server may write it, and may not write those).
jq -en --arg state "$state" --arg public "$public" --arg request "$request" "$PARTS"'($request | parts) as $q | ($state | parts) as $s | ($public | parts) as $u
	| (within($q; $s) | not) and (within($q; $u) | not) and (within($u; $q) | not)' >/dev/null ||
	fail "the updater's request directory ($request) is, holds or is inside the updater's state or its public directory: it must be a place of its own"
# The capacity report's directory is a place of its own too: the server may mount it read-only, so it
# can't be, hold or be inside anything of the updater's, which the server may not see or may write.
jq -en --arg state "$state" --arg public "$public" --arg request "$request" --arg capacity "$capacity" "$PARTS"'($capacity | parts) as $c
	| [$state, $public, $request | parts | select(within($c; .) or within(.; $c))] | length == 0' >/dev/null ||
	fail "the capacity report directory ($capacity) is, holds or is inside the updater's state, public or request directory: it must be a place of its own"
jq -en --arg state "$state" --arg public "$public" --arg request "$request" --arg capacity "$capacity" --arg drill "$drill" "$PARTS"'($drill | parts) as $c
	| [$state, $public, $request, $capacity | parts | select(within($c; .) or within(.; $c))] | length == 0' >/dev/null ||
	fail "the restore drill report directory ($drill) is, holds or is inside the updater's state, public or request directory or the capacity report directory: it must be a place of its own"

# exact_realpath PATH: `realpath -m` of PATH with its last character kept (command substitution
# would drop a newline there and lead somewhere else), refused when the result, or PATH, has a
# newline or any other control character.
exact_realpath() {
	local r
	[[ $1 != *[[:cntrl:]]* ]] || return 1
	r=$(
		realpath -m -- "$1" || exit 1
		printf x
	) || return 1
	r=${r%x}
	r=${r%$'\n'}
	[[ $r != *[[:cntrl:]]* ]] || return 1
	printf '%s' "$r"
}

# resolved: the host paths on standard input, a JSON array of {p, ro}, with each p resolved (a
# path that is empty is a mount that has none, and is dropped).
resolved() {
	local out='[]' p ro r
	while IFS= read -r -d '' p && IFS= read -r -d '' ro; do
		# Docker hands a relative `device` to the kernel as it is, which reads it from the daemon's
		# own directory, not this one: where it leads can't be told here, so it is refused.
		[[ $p == /* ]] || {
			echo "the host path '$p' isn't absolute" >&2
			return 1
		}
		r=$(exact_realpath "$p") || return 1
		out=$(jq -c --arg r "$r" --argjson ro "$ro" '. + [{p: $r, ro: $ro}]' <<<"$out") || return 1
	done < <(jq -j '.[] | select(.p != "") | .p, "\u0000", (.ro | tostring), "\u0000"')
	printf '%s' "$out"
}
# only_public_readonly: the host paths on standard input, a JSON array of {p, ro}, are the
# server's: it may see the updater's public directory, read-only, write its request directory, and
# nothing else of its state.
only_public_readonly() {
	local r
	r=$(resolved) || fail "a host path of the server's mounts can't be resolved: it isn't absolute, or isn't a path"
	jq -e --arg state "$state" --arg public "$public" --arg request "$request" "$HOLDS"'[.[] | select(holds(.p; .ro))] | length == 0' <<<"$r" >/dev/null ||
		fail "the server has a host path that holds the updater's state, or can write where it publishes its status (only $public, read-only, and the request directory $request may be mounted)"
}
# only_readonly_dir LABEL DIR: the host paths on standard input, a JSON array of {p, ro}, are the
# server's: the report directory DIR (LABEL names it) may be mounted as exactly itself and
# read-only, and no other mount of the server may reach it, writable or not: not one above it and
# not one inside it.
only_readonly_dir() {
	local r
	r=$(resolved) || fail "a host path of the server's mounts can't be resolved: it isn't absolute, or isn't a path"
	jq -e --arg dir "$2" "$PARTS"'($dir | parts) as $c | [.[] | (.p | parts) as $p | select((within($p; $c) or within($c; $p)) and ($p != $c or .ro != true))] | length == 0' <<<"$r" >/dev/null ||
		fail "the server has the $1 directory ($2) other than as exactly that path, read-only, or a path above it or inside it"
}
# report_mount_ok LABEL DEST DIR: everything the server has at DEST or inside it (a volume, a
# config or a secret, static or running), one JSON object each ({d, t, ro, p}: the destination, the
# type, whether it is read-only and the host path) on standard input, is what compose.yaml says and
# the host job writes: one bind mount at exactly DEST, read-only, of exactly the report directory
# DIR, compared after the host path is resolved; a config, a secret, a tmpfs, a volume or anything
# beneath it is refused. Without any, nothing is shared, which is safe.
report_mount_ok() {
	local m t ro p r d
	while IFS= read -r m; do
		[ -n "$m" ] || continue
		t=$(jq -r '.t // ""' <<<"$m") && ro=$(jq -r '.ro' <<<"$m") && p=$(jq -r '.p // ""' <<<"$m") && d=$(jq -r '.d // ""' <<<"$m") ||
			fail "can't read the server's mount at $2"
		{ [ "$d" = "$2" ] && [ "$t" = bind ] && [ "$ro" = true ]; } ||
			fail "the server's $2 isn't a read-only bind mount of the $1 directory ($3)"
		[[ $p == /* ]] || fail "the server's $2 mount has no absolute host path: it must be the $1 directory ($3)"
		r=$(exact_realpath "$p") || fail "can't resolve the host path of the server's $2 mount, or it has a control character: it must be the $1 directory ($3)"
		[ "$r" = "$3" ] ||
			fail "the server's $2 mount isn't the $1 directory ($3)"
	done
}
# No other service may see a report directory either, or one above or inside it.
only_server_dir() {
	local r
	r=$(resolved) || fail "a host path of another service's mounts can't be resolved: it isn't absolute, or isn't a path"
	jq -e --arg dir "$2" "$PARTS"'($dir | parts) as $c | [.[] | (.p | parts) as $p | select(within($c; $p) or within($p; $c))] | length == 0' <<<"$r" >/dev/null ||
		fail "a service other than the server has the $1 directory ($2), or one above or inside it, mounted"
}
# No other service may see the request directory, even read-only or through an alias.
only_server_requests() {
	local r
	r=$(resolved) || fail "a host path of another service's mounts can't be resolved: it isn't absolute, or isn't a path"
	jq -e --arg request "$request" "$PARTS"'($request | parts) as $q | [.[] | (.p | parts) as $p | select(within($q; $p) or within($p; $q))] | length == 0' <<<"$r" >/dev/null ||
		fail "a service other than the server has the updater's request directory ($request), or one above or inside it, mounted"
}
# volume_device NAME: the host path a named volume binds, as Docker has it (its effective options,
# whatever the Compose file says: a volume that exists keeps the options it was made with, an
# external one has only those), or nothing.
volume_device() {
	local o
	o=$(d volume inspect --format '{{json .Options}}' "$1") || return 1
	jq -r '.device // ""' <<<"$o"
}
# removals_volume_ok NAME DATA: NAME, the volume the server has at /removals-log (empty when what it
# has there isn't exactly one writable named volume), is one, and isn't the data volume DATA.
removals_volume_ok() {
	[ -n "$1" ] && [ "$1" != "$2" ] ||
		fail "the server's /removals-log isn't one writable named volume of its own, apart from the data volume"
}
# removals_readers_ok VOLUME: standard input is every mount of VOLUME by a service other than the
# server, as {s: service, d: where, ro: read-only}, one container's or one service's or several's.
removals_readers_ok() {
	local m
	m=$(jq -cs .) || fail "can't read the other services' mounts of the removals log's volume $1"
	jq -e 'all(.[]; .s == "backup" or .s == "backup-schedule")' <<<"$m" >/dev/null ||
		fail "a service other than the server and the backup job has the removals log's volume mounted"
	jq -e 'all(.[]; .d == "/removals-log" and .ro == true) and (group_by(.s) | all(.[]; length == 1))' <<<"$m" >/dev/null ||
		fail "the backup job has the removals log's volume mounted otherwise than once, read-only, at /removals-log"
}
# terminal_ok: the terminal worker on standard input, {privileged, drop, add, opt, net, ro, env: names,
# mounts: [{t: type, d: destination, n: volume}]}, is as isolated as compose.yaml makes it. A tmpfs
# holds nothing of anyone's. terminal_volume_ok checks the volume itself.
terminal_ok() {
	local i
	i=$(cat)
	jq -e '(.privileged == false) and (.drop == ["ALL"]) and (.opt == ["no-new-privileges:true"])
		and ([.add[] | ltrimstr("CAP_")] | sort == ["CHOWN","KILL","SETGID","SETUID"])' <<<"$i" >/dev/null ||
		fail "the terminal worker has more privilege than SETUID, SETGID, CHOWN and KILL with no-new-privileges"
	jq -e '.net == "none" and .ro == true' <<<"$i" >/dev/null || fail "the terminal worker has a network or a writable root"
	jq -e '[.mounts[] | select(.t != "tmpfs")] | length == 1 and .[0].t == "volume" and .[0].d == "/run/taskto-terminal" and (.[0].n | endswith("terminal-run"))' <<<"$i" >/dev/null ||
		fail "the terminal worker has something mounted besides its socket's volume"
	jq -e '[.env[] | select(test("INSECURE|UNSAFE|TOKEN|SECRET|PASSWORD|API_KEY"; "i"))] | length == 0' <<<"$i" >/dev/null ||
		fail "a development switch or a secret is in the terminal worker's environment"
}
# terminal_volume_ok NAME: the volume of the terminal worker's socket, as Docker has it, is a plain
# local one. A volume keeps the options it was made with, and they can bind a host directory.
terminal_volume_ok() {
	local v
	v=$(d volume inspect --format '{{json .Options}}' "$1") || fail "can't inspect the volume $1 of the terminal worker's socket"
	jq -e '(. // {}) == {}' <<<"$v" >/dev/null || fail "the volume of the terminal worker's socket ($1) isn't a plain one: it has driver options"
}

# An updater that doesn't say TASKTO_UPDATE_AGENT_OFF=1 takes an agent that is off for a failed update,
# after the new version has started, and stops the server. Refused here, where nothing has changed.
if [ "$mode" = static ] && [ -n "${TASKTO_UPDATE_STATE:-}" ] && [ "${TASKTO_UPDATE_AGENT_OFF:-}" != 1 ]; then
	port=$({ sed -n 's/^TASKTO_PORT=//p' "$base/.env" 2>/dev/null || true; } | tail -n 1 | sed "s/^'//; s/'\$//")
	health=$(curl -q -fsS --max-time 10 "${TASKTO_UPDATE_HEALTH:-http://127.0.0.1:${port:-8080}/healthz}" 2>/dev/null) || health='{}'
	jq -e '(.agent | type) == "string"' <<<"$health" >/dev/null 2>&1 ||
		fail "can't read from the server whether its built-in agent is on, which this host's updater needs: install the new updater first (deploy/INSTALL.md, step 16)"
	! jq -e '.agent == "off" or .agent_after_restart == "off"' <<<"$health" >/dev/null 2>&1 ||
		fail "the built-in agent is turned off, which this host's updater would take for a failed update: install the new updater first (deploy/INSTALL.md, step 16)"
fi

if [ "$mode" = static ]; then
	cfg=$(c config --format json) || fail "can't render the Compose settings"
	# A jq test on the settings, for one service (S): `t S 'filter'`.
	t() { jq -e --arg s "$1" "$2" >/dev/null <<<"$cfg"; }
	t taskto '.services[$s] != null' && t cli-worker '.services[$s] != null' || fail "the server or the CLI worker isn't in the Compose settings (is the cli profile on?)"

	# The server runs as 65532:65532, exactly as the running container check wants it: the
	# Compose file's user if it sets one, else the image's.
	user=$(jq -r '.services.taskto.user // empty' <<<"$cfg")
	if [ -z "$user" ]; then
		img=$(jq -r '.services.taskto.image // empty' <<<"$cfg")
		[ -n "$img" ] || fail "the server has no image"
		user=$(d image inspect --format '{{.Config.User}}' "$img") || fail "can't tell the server's user"
	fi
	[ "$user" = 65532:65532 ] || fail "the server wouldn't run as 65532:65532 (its user is '${user:-root}')"

	# An updater that says it knows an agent that is off, but not TASKTO_UPDATE_TERMINAL_IMAGE=1, takes
	# the terminal worker for one built on this machine and its published image for a tag that moved.
	if [ -n "${TASKTO_UPDATE_STATE:-}" ] && [ "${TASKTO_UPDATE_AGENT_OFF:-}" = 1 ] && [ "${TASKTO_UPDATE_TERMINAL_IMAGE:-}" != 1 ]; then
		t terminal-worker '(.services[$s].image // "") == ""' ||
			fail "this host's updater doesn't know the terminal worker's published image: install the new updater first (deploy/INSTALL.md, step 16)"
	fi

	# The terminal worker, where the settings have one: the CLI worker's four capabilities, no
	# network, a read-only root, and no mount but its socket's volume.
	if t terminal-worker '.services[$s] != null'; then
		terminal_ok < <(jq -c '. as $c | .services["terminal-worker"] | {
			privileged: (.privileged // false), drop: (.cap_drop // []), add: (.cap_add // []), opt: (.security_opt // []),
			net: (.network_mode // ""), ro: (.read_only // false), env: ((.environment // {}) | keys),
			mounts: ([.volumes[]? | {t: .type, d: .target, n: ($c.volumes[.source // ""].name // .source // "")}]
				+ [(.configs // [])[]?, (.secrets // [])[]? | {t: "file", d: "", n: ""}])}' <<<"$cfg")
	fi

	# No capabilities, no new privileges, not privileged, in both; and beyond that nothing added:
	# none for the server, exactly SETUID, SETGID, CHOWN and KILL for the worker. (The worker's own
	# user is root, which makes the CLIs' Unix users; the CLIs never run as root.)
	for s in taskto cli-worker; do
		t "$s" '.services[$s] | ((.privileged // false) == false) and ((.cap_drop // []) == ["ALL"]) and ((.security_opt // []) == ["no-new-privileges:true"])' ||
			fail "$s isn't capability-free with no-new-privileges, or is privileged"
	done
	t taskto '(.services[$s].cap_add // []) | length == 0' || fail "the server has capabilities added"
	t cli-worker '[(.services[$s].cap_add // [])[] | ltrimstr("CAP_")] | sort == ["CHOWN","KILL","SETGID","SETUID"]' ||
		fail "the worker has capabilities beyond SETUID, SETGID, CHOWN and KILL"
	t taskto '[.services.taskto, .services["cli-worker"] | ((.command // []), (.entrypoint // [])) | if type == "array" then join(" ") else tostring end] | join(" ") | test("unsafe"; "i") | not' ||
		fail "a container's command has a development switch"

	# No development switch and no secret in either environment (names only are shown); the
	# server's own environment has the CLI workers in container mode. The one name that says
	# PASSWORD and is allowed is the server's TASKTO_SMTP_PASSWORD_FILE, whose value is the path of
	# a file (empty when email is off, as Compose renders an unset variable): never the worker's,
	# and never a value that isn't a path.
	bad=$(jq -r 'def risky: (.key | test("INSECURE|UNSAFE|TOKEN|SECRET|PASSWORD|API_KEY"; "i")) and .key != "TASKTO_DISABLE_PASSWORD_LOGIN";
		def smtpfile: .key == "TASKTO_SMTP_PASSWORD_FILE" and ((.value // "" | tostring) | test("^(/[^\\s]*)?$"));
		((.services.taskto.environment // {}) | to_entries[] | select(risky and (smtpfile | not)) | .key),
		((.services["cli-worker"].environment // {}) | to_entries[] | select(risky) | .key)' <<<"$cfg")
	[ -z "$bad" ] || fail "a development switch or a secret is in a container's environment: $(tr '\n' ' ' <<<"$bad")"
	# Empty leaves the choice to Server admin, which can choose the worker container or off and
	# nothing else once the worker's socket is named.
	t taskto '.services.taskto.environment | .TASKTO_CLI_WORKERS == "container" or
		((.TASKTO_CLI_WORKERS // "") == "" and ((.TASKTO_CLI_WORKER_SOCKET // "") | startswith("/")))' || fail "CLI workers aren't in container mode"

	# The worker can't see the server's data, has no host path and no Docker socket. A volume is
	# its effective Docker name, which is what the same name in two services shares. No service
	# takes another's mounts (volumes_from), and no file is mounted into the worker as a config or
	# a secret (the running check sees both as host paths).
	t taskto '[.services[] | select((.volumes_from // []) | length > 0)] | length == 0' || fail "a service takes another's mounts (volumes_from)"
	t cli-worker '((.services[$s].configs // []) | length == 0) and ((.services[$s].secrets // []) | length == 0)' ||
		fail "the worker has a config or a secret mounted"
	dv=$(jq -r '. as $c | [.services.taskto.volumes[]? | select(.target == "/data" and .type == "volume") | ($c.volumes[.source // ""].name // .source)][0] // empty' <<<"$cfg")
	[ -n "$dv" ] || fail "can't tell the server's data volume"
	jq -e --arg v "$dv" '. as $c | [.services["cli-worker"].volumes[]? | select(.type == "bind" or (.type == "volume" and (($c.volumes[.source // ""].name // .source) == $v)))] | length == 0' <<<"$cfg" >/dev/null ||
		fail "the worker can see the server's data, or has a host path"
	for s in taskto cli-worker; do
		t "$s" '[.services[$s].volumes[]? | select(((.source // "") + (.target // "")) | contains("docker.sock"))] | length == 0' ||
			fail "a container has the Docker socket"
	done
	# The server reads one thing of the host's updater, its status for admins: the public
	# directory, read-only. Nothing that holds the updater's own state (the transaction, the old
	# files and .env, the backups), no directory above it, and nothing that can write the public
	# directory. A host path comes as a bind mount; as a named volume whose driver options bind
	# one (`device`), in the Compose file or, for a volume that exists already or is external,
	# in Docker (a volume keeps the options it was made with); or as a file a config or a secret
	# of the server is made from. All of them are resolved (links followed) before they are compared.
	hostpaths=$(jq -c '. as $c | [.services.taskto.volumes[]?
			| select(.type == "bind") | {p: (.source // ""), ro: (.read_only == true)}]
		+ [.services.taskto.volumes[]? | select(.type == "volume")
			| {p: ($c.volumes[.source // ""].driver_opts.device // ""), ro: (.read_only == true)}]
		+ [(.services.taskto.configs // [])[]? | {p: ($c.configs[.source // ""].file // ""), ro: true}]
		+ [(.services.taskto.secrets // [])[]? | {p: ($c.secrets[.source // ""].file // ""), ro: true}]' <<<"$cfg") || fail "can't read the server's mounts"
	existing=$(d volume ls --format '{{.Name}}') || fail "can't list the Docker volumes"
	while IFS= read -r m; do
		[ -n "$m" ] || continue
		vn=$(jq -r '.n' <<<"$m")
		grep -qxF -- "$vn" <<<"$existing" || continue
		dev=$(volume_device "$vn") || fail "can't inspect the server's volume $vn"
		hostpaths=$(jq -c --arg p "$dev" --argjson m "$m" '. + [{p: $p, ro: $m.ro}]' <<<"$hostpaths") || fail "can't read the options of the server's volume $vn"
	done < <(jq -c '. as $c | .services.taskto.volumes[]? | select(.type == "volume") | {n: ($c.volumes[.source // ""].name // .source), ro: (.read_only == true)}' <<<"$cfg")
	only_public_readonly <<<"$hostpaths"
	only_readonly_dir "capacity report" "$capacity" <<<"$hostpaths"
	only_readonly_dir "restore drill report" "$drill" <<<"$hostpaths"
	for dest in /capacity-report /restore-drill; do
		case $dest in /capacity-report) label="capacity report" rdir=$capacity ;; *) label="restore drill report" rdir=$drill ;; esac
		report_mount_ok "$label" "$dest" "$rdir" < <(jq -c --arg dest "$dest" 'def at: . == $dest or startswith($dest + "/");
			[.services.taskto.volumes[]? | {d: (.target // ""), t: .type, ro: (.read_only == true), p: (.source // "")}]
			+ [.services.taskto.configs[]? | {d: (.target // ("/" + .source)), t: "config", ro: true, p: ""}]
			+ [.services.taskto.secrets[]? | {d: (.target // ("/run/secrets/" + .source)), t: "secret", ro: true, p: ""}]
			| .[] | select(.d | at)' <<<"$cfg")
	done
	# The request directory is the server's alone: no other service mounts it, or a directory that
	# holds it or is inside it, as a bind mount or as a named volume's `device`.
	others=$(jq -c '. as $c | [.services | to_entries[] | select(.key != "taskto") | .value.volumes[]?
		| if .type == "bind" then {p: (.source // ""), ro: (.read_only == true)}
		  elif .type == "volume" then {p: ($c.volumes[.source // ""].driver_opts.device // ""), ro: false} else empty end]
		+ [.services | to_entries[] | select(.key != "taskto") | .value.configs[]? | {p: ($c.configs[.source // ""].file // ""), ro: true}]
		+ [.services | to_entries[] | select(.key != "taskto") | .value.secrets[]? | {p: ($c.secrets[.source // ""].file // ""), ro: true}]' <<<"$cfg") ||
		fail "can't read the other services' mounts"
	# A named volume that exists already, or an external one, keeps the options it was made with
	# whatever the Compose file says: its device, as Docker has it, counts too.
	while IFS= read -r vn; do
		[ -n "$vn" ] || continue
		grep -qxF -- "$vn" <<<"$existing" || continue
		dev=$(volume_device "$vn") || fail "can't inspect the volume $vn of a service other than the server"
		others=$(jq -c --arg p "$dev" '. + [{p: $p, ro: false}]' <<<"$others") || fail "can't read the options of the volume $vn"
	done < <(jq -r '. as $c | .services | to_entries[] | select(.key != "taskto") | .value.volumes[]? | select(.type == "volume") | ($c.volumes[.source // ""].name // .source)' <<<"$cfg")
	only_server_requests <<<"$others"
	only_server_dir "capacity report" "$capacity" <<<"$others"
	only_server_dir "restore drill report" "$drill" <<<"$others"
	if t terminal-worker '.services[$s] != null'; then
		t terminal-worker '. as $c | [.services[$s].volumes[]? | select(.type == "volume") | $c.volumes[.source // ""] // {}]
			| all(.[]; (.driver // "local") == "local" and (.driver_opts // {}) == {})' ||
			fail "the volume of the terminal worker's socket isn't a plain one: it has a driver or driver options"
		while IFS= read -r vn; do
			[ -n "$vn" ] || continue
			! grep -qxF -- "$vn" <<<"$existing" || terminal_volume_ok "$vn"
		done < <(jq -r '. as $c | .services["terminal-worker"].volumes[]? | select(.type == "volume") | ($c.volumes[.source // ""].name // .source)' <<<"$cfg")
	fi

	# The removals log: a volume of its own, the server's alone to write, never the data volume.
	t taskto '.services.taskto.environment.TASKTO_REMOVALS_LOG_DIR == "/removals-log"' ||
		fail "the server's removals log isn't at /removals-log (TASKTO_REMOVALS_LOG_DIR)"
	rv=$(jq -r '. as $c | def at: . == "/removals-log" or startswith("/removals-log/");
		[.services.taskto.volumes[]? | select((.target // "") | at)] as $m
		| [(.services.taskto.configs // [])[]?, (.services.taskto.secrets // [])[]? | select((.target // "") | at)] as $f
		| if ($m | length) == 1 and ($f | length) == 0 and $m[0].target == "/removals-log" and $m[0].type == "volume" and ($m[0].read_only // false) == false
		  then ($c.volumes[$m[0].source // ""].name // $m[0].source // "") else "" end' <<<"$cfg") ||
		fail "can't read the server's /removals-log mount"
	removals_volume_ok "$rv" "$dv"
	jq -e --arg v "$rv" '. as $c | [.services.taskto.volumes[]? | select(.type == "volume" and (($c.volumes[.source // ""].name // .source) == $v))] | length == 1' <<<"$cfg" >/dev/null ||
		fail "the server mounts the removals log's volume more than once"
	# The backup services run only with their profiles, and one started by hand is held to the same
	# rule: they are read from the settings rendered with both profiles on.
	bcfg=$(c --profile backup --profile backup-schedule config --format json) || fail "can't render the backup services' Compose settings"
	readers=$({
		jq -c 'del(.services.backup, .services["backup-schedule"])' <<<"$cfg"
		jq -c '.services |= with_entries(select(.key == "backup" or .key == "backup-schedule"))' <<<"$bcfg"
	} | jq -c --arg v "$rv" '. as $c | .services | to_entries[] | select(.key != "taskto") | .key as $s | .value.volumes[]?
		| select(.type == "volume" and (($c.volumes[.source // ""].name // .source) == $v)) | {s: $s, d: (.target // ""), ro: (.read_only == true)}') ||
		fail "can't read the other services' mounts"
	removals_readers_ok "$rv" <<<"$readers"

	# The worker is on one network, its own, which the server isn't on, and the firewall's bridge.
	t cli-worker '(.services[$s].networks // {default: null}) | length == 1' || fail "the worker isn't on one network only"
	net=$(jq -r '(.services["cli-worker"].networks // {default: null}) | keys[0]' <<<"$cfg")
	jq -e --arg n "$net" '(.services.taskto.networks // {default: null}) | has($n) | not' <<<"$cfg" >/dev/null || fail "the server is on the worker's network"
	jq -e --arg n "$net" '.networks[$n].driver_opts["com.docker.network.bridge.name"] == "taskto-worker"' <<<"$cfg" >/dev/null ||
		fail "the worker's bridge isn't taskto-worker, the firewall's"
	echo OK
	exit 0
fi

s=$(c ps -q taskto) || fail "can't list the server's container"
w=$(c ps -q cli-worker) || fail "can't list the CLI worker's container"
[ -n "$s" ] && [ -n "$w" ] || fail "the server or the CLI worker isn't running"
# Whole `docker inspect` output of each, captured so a failure is a failure, not an empty pipe.
si=$(d inspect "$s") || fail "can't inspect the server's container"
wi=$(d inspect "$w") || fail "can't inspect the CLI worker's container"
q() { jq -e "$1" >/dev/null; } # a jq test on standard input

[ "$(jq -r '.[0].Config.User' <<<"$si")" = 65532:65532 ] || fail "the server doesn't run as 65532"

# No capabilities, no new privileges, not privileged, in both; and beyond that nothing added:
# none for the server, exactly SETUID, SETGID, CHOWN and KILL for the worker.
for i in "$si" "$wi"; do
	q '.[0].HostConfig | (.CapDrop == ["ALL"]) and (.SecurityOpt == ["no-new-privileges:true"]) and (.Privileged == false)' <<<"$i" ||
		fail "a container isn't capability-free with no-new-privileges"
done
q '(.[0].HostConfig.CapAdd // []) | length == 0' <<<"$si" || fail "the server has capabilities added"
q '[(.[0].HostConfig.CapAdd // [])[] | ltrimstr("CAP_")] | sort == ["CHOWN","KILL","SETGID","SETUID"]' <<<"$wi" ||
	fail "the worker has capabilities beyond SETUID, SETGID, CHOWN and KILL"

c exec -T cli-worker true || fail "can't run a command in the worker"
# Without DAC capabilities a few root-only directories are unreadable, to the CLIs too.
suid=$(c exec -T cli-worker find / -xdev -perm /6000 -type f 2>/dev/null || true)
[ -z "$suid" ] || fail "the worker image has setuid or setgid programs: $suid"

# No development switch and no secret in either environment (names only are shown).
senv=$(jq -r '.[0].Config.Env[]?' <<<"$si")
wenv=$(jq -r '.[0].Config.Env[]?' <<<"$wi")
# The rule is about names: a value that is a file's path (TASKTO_SSO_PROVIDERS=/run/secrets/sso.json)
# is not a secret in the environment. The one name that says PASSWORD and is allowed is the
# server's TASKTO_SMTP_PASSWORD_FILE, set to a path or to nothing (Compose's unset variable):
# never the worker's, and never a value that isn't a path.
senv_checked=$(grep -vE '^TASKTO_SMTP_PASSWORD_FILE=(/[^[:space:]]*)?$' <<<"$senv" || true)
bad=$(printf '%s\n%s\n' "$senv_checked" "$wenv" | grep -v '^TASKTO_DISABLE_PASSWORD_LOGIN=' | cut -d= -f1 | grep -iE 'INSECURE|UNSAFE|TOKEN|SECRET|PASSWORD|API_KEY' || true)
[ -z "$bad" ] || fail "a development switch or a secret is in a container's environment: $(tr '\n' ' ' <<<"$bad")"
# The server's own environment, not the worker's.
grep -qx 'TASKTO_CLI_WORKERS=container' <<<"$senv" ||
	{ ! grep -q '^TASKTO_CLI_WORKERS=.' <<<"$senv" && grep -q '^TASKTO_CLI_WORKER_SOCKET=/' <<<"$senv"; } || fail "CLI workers aren't in container mode"

# The worker can't see the server's data, has no host path and no Docker socket.
dv=$(jq -r '[.[0].Mounts[]? | select(.Destination == "/data") | .Name][0] // empty' <<<"$si")
[ -n "$dv" ] || fail "can't tell the server's data volume"
jq -e --arg v "$dv" '[.[0].Mounts[]? | select(.Name == $v or .Type == "bind")] | length == 0' <<<"$wi" >/dev/null ||
	fail "the worker can see the server's data, or has a host path"
for i in "$si" "$wi"; do
	q '[.[0].Mounts[]? | select(((.Source // "") + (.Destination // "")) | contains("docker.sock"))] | length == 0' <<<"$i" ||
		fail "a container has the Docker socket"
done
# The same for the updater's state as in the static check: the server may mount the public
# directory, read-only. A named volume that binds a host path shows in the volume's options, not
# the mount's.
hostpaths=$(jq -c '[.[0].Mounts[]? | select(.Type == "bind") | {p: (.Source // ""), ro: (.RW == false)}]' <<<"$si")
# Each mount keeps its own read-only flag: a volume can be mounted twice.
while IFS= read -r m; do
	[ -n "$m" ] || continue
	vn=$(jq -r '.n' <<<"$m")
	dev=$(volume_device "$vn") || fail "can't inspect the server's volume $vn"
	hostpaths=$(jq -c --arg p "$dev" --argjson m "$m" '. + [{p: $p, ro: ($m.rw == false)}]' <<<"$hostpaths") ||
		fail "can't read the options of the server's volume $vn"
done < <(jq -c '.[0].Mounts[]? | select(.Type == "volume") | {n: .Name, rw: .RW}' <<<"$si")
only_public_readonly <<<"$hostpaths"
only_readonly_dir "capacity report" "$capacity" <<<"$hostpaths"
only_readonly_dir "restore drill report" "$drill" <<<"$hostpaths"
for dest in /capacity-report /restore-drill; do
	case $dest in /capacity-report) label="capacity report" rdir=$capacity ;; *) label="restore drill report" rdir=$drill ;; esac
	report_mount_ok "$label" "$dest" "$rdir" < <(jq -c --arg dest "$dest" '.[0].Mounts[]? | select(.Destination == $dest or (.Destination | startswith($dest + "/"))) | {d: .Destination, t: .Type, ro: (.RW == false), p: (.Source // "")}' <<<"$si")
done

# The removals log, as in the static check.
grep -qx 'TASKTO_REMOVALS_LOG_DIR=/removals-log' <<<"$senv" || fail "the server's removals log isn't at /removals-log (TASKTO_REMOVALS_LOG_DIR)"
rv=$(jq -r '[.[0].Mounts[]? | select(.Destination == "/removals-log" or (.Destination | startswith("/removals-log/")))]
	| if length == 1 and .[0].Destination == "/removals-log" and .[0].Type == "volume" and .[0].RW == true then .[0].Name // "" else "" end' <<<"$si") ||
	fail "can't read the server's /removals-log mount"
removals_volume_ok "$rv" "$dv"
jq -e --arg v "$rv" '[.[0].Mounts[]? | select(.Type == "volume" and .Name == $v)] | length == 1' <<<"$si" >/dev/null ||
	fail "the server mounts the removals log's volume more than once"

# Inspect what every other container actually mounts, including stopped containers which
# could be started later. Named volumes retain their Docker options independently of Compose.
containers=$(c ps -aq) || fail "can't list the project's containers"
while IFS= read -r id; do
	[ -n "$id" ] && [ "$id" != "$s" ] || continue
	i=$(d inspect "$id") || fail "can't inspect another service's container"
	others=$(jq -c '[.[0].Mounts[]? | select(.Type == "bind") | {p: (.Source // ""), ro: (.RW == false)}]' <<<"$i") ||
		fail "can't read another service's mounts"
	while IFS= read -r vn; do
		[ -n "$vn" ] || continue
		dev=$(volume_device "$vn") || fail "can't inspect another service's volume $vn"
		others=$(jq -c --arg p "$dev" '. + [{p: $p, ro: false}]' <<<"$others") || fail "can't read another service's volume options"
	done < <(jq -r '.[0].Mounts[]? | select(.Type == "volume") | .Name' <<<"$i")
	only_server_requests <<<"$others"
	only_server_dir "capacity report" "$capacity" <<<"$others"
	only_server_dir "restore drill report" "$drill" <<<"$others"
	if jq -e '.[0].Config.Labels["com.docker.compose.service"] == "terminal-worker"' <<<"$i" >/dev/null; then
		terminal_ok < <(jq -c '.[0] | {privileged: .HostConfig.Privileged, drop: (.HostConfig.CapDrop // []), add: (.HostConfig.CapAdd // []),
			opt: (.HostConfig.SecurityOpt // []), net: .HostConfig.NetworkMode, ro: .HostConfig.ReadonlyRootfs,
			env: [.Config.Env[]? | split("=")[0]], mounts: [.Mounts[]? | {t: .Type, d: .Destination, n: (.Name // "")}]}' <<<"$i")
		while IFS= read -r vn; do
			[ -z "$vn" ] || terminal_volume_ok "$vn"
		done < <(jq -r '.[0].Mounts[]? | select(.Type == "volume") | .Name' <<<"$i")
	fi
	readers=$(jq -c --arg v "$rv" '.[0] as $i | $i.Mounts[]? | select(.Type == "volume" and .Name == $v)
		| {s: ($i.Config.Labels["com.docker.compose.service"] // ""), d: .Destination, ro: (.RW == false)}' <<<"$i") ||
		fail "can't read another service's mounts"
	removals_readers_ok "$rv" <<<"$readers"
done <<<"$containers"

# The worker is on one network, its own, which the server isn't on, and the firewall's bridge.
q '.[0].NetworkSettings.Networks | length == 1' <<<"$wi" || fail "the worker isn't on one network only"
net=$(jq -r '.[0].NetworkSettings.Networks | keys[0]' <<<"$wi")
jq -e --arg n "$net" '.[0].NetworkSettings.Networks | has($n) | not' <<<"$si" >/dev/null || fail "the server is on the worker's network"
bridge=$(d network inspect "$net" --format '{{index .Options "com.docker.network.bridge.name"}}') || fail "can't inspect the worker's network"
[ "$bridge" = taskto-worker ] || fail "the worker's bridge isn't taskto-worker, the firewall's"
echo OK
