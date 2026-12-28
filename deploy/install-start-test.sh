#!/bin/sh
# Proves the install starts in both supported Compose configurations, each on clean volumes:
# the default (`docker compose up -d`, no CLI workers: no worker container is made) and the
# CLI profile (TASKTO_CLI_WORKERS=container with --profile cli: the worker and the terminal
# worker run beside the server, and neither restarts). In each the server answers /healthz and keeps its removals log in its own volume.
#
#   deploy/install-start-test.sh <taskto built for linux> <cmd/terminal-worker built for linux>
#
# It needs Docker that runs privileged containers. Everything happens in a throwaway
# Docker-in-Docker container, so nothing else on the machine is started, stopped or touched,
# and the fixed names compose.yaml uses (its network and subnet) can't collide with anything.
# The real compose.yaml runs inside, with the real server and worker binaries in a Debian
# image (the server's distroless image and the worker's with the CLIs take minutes to
# build, and starting doesn't depend on them).
#
# Leaves nothing behind. The containers and images are pinned, like the rest of the install.
set -eu

DIND=docker:29.5.2-dind@sha256:6b9cd914eb9c6b342c040a49a27a5eb3804453bae6ecc90f7ff96133595a95e8
MIRROR=mirror.gcr.io
# The worker image's base (Dockerfile).
DEBIAN=debian:trixie-slim@sha256:a72b4433de1cf7d6bae0c4cee74d0547f58601a643b3375f070c51600d63b6b2

die() { echo "install-start-test: $*" >&2; exit 1; }

retry() {
	what=$1
	shift
	for attempt in 1 2 3; do
		"$@" && return 0
		[ "$attempt" = 3 ] || { echo "install-start-test: $what failed, trying again" >&2; sleep 5; }
	done
	return 1
}

# pinned <image>: pulls a pinned official image on this machine's Docker, from the mirror and
# else from Docker Hub, and prints the reference to run it by.
pinned() {
	mirrored="$MIRROR/library/${1%%:*}@${1#*@}"
	if retry "pulling $mirrored" docker pull -q "$mirrored" >/dev/null; then
		echo "$mirrored"
	else
		retry "pulling $1" docker pull -q "$1" >/dev/null || die "couldn't pull $1"
		echo "$1"
	fi
}

outer_exit() {
	status=$?
	set +e
	if [ "$status" != 0 ]; then
		echo "--- the Docker-in-Docker host's warnings and errors (the last 40)"
		docker logs "$id-host" 2>&1 | grep -E 'level=(warning|error|fatal)' | tail -40
	fi
	docker rm -f "$id-host" >/dev/null 2>&1
	exit "$status"
}

outer() {
	bin=$1 terminal=${2:-}
	{ [ -x "$bin" ] && [ -x "$terminal" ]; } || die "usage: $0 <taskto built for linux> <cmd/terminal-worker built for linux>"
	here=$(cd "$(dirname "$0")/.." && pwd)
	id="taskto-is-$$"
	trap outer_exit EXIT
	dind=$(pinned "$DIND")
	docker run -d --privileged --name "$id-host" -e DOCKER_TLS_CERTDIR= "$dind" --registry-mirror="https://$MIRROR" >/dev/null
	i=0
	until docker exec "$id-host" docker info >/dev/null 2>&1; do
		i=$((i + 1))
		[ "$i" -lt 60 ] || { docker logs "$id-host" 2>&1 | tail -20; die "the Docker-in-Docker host didn't start"; }
		sleep 1
	done
	docker exec "$id-host" mkdir -p /w/deploy
	docker cp "$here/compose.yaml" "$id-host:/w/compose.yaml"
	docker cp "$here/deploy/install-start-test.sh" "$id-host:/w/deploy/install-start-test.sh"
	docker cp "$bin" "$id-host:/w/taskto"
	docker cp "$terminal" "$id-host:/w/taskto-terminal"
	docker exec "$id-host" sh /w/deploy/install-start-test.sh inner "$id"
}

# --- Inside the Docker-in-Docker host, as root. ---

failed=0
compose="docker compose"
pass() { echo "ok    $*"; }
fail() { echo "FAIL  $*"; failed=1; }

# healthz_status <container>: the status line of GET /healthz, from inside the server's container.
healthz_status() {
	docker exec "$1" timeout 5 bash -c \
		'exec 3<>/dev/tcp/127.0.0.1/8080 && printf "GET /healthz HTTP/1.0\r\n\r\n" >&3 && head -1 <&3' </dev/null 2>/dev/null | tr -d '\r'
}

diagnose() {
	echo "--- the services"
	$compose ps -a
	echo "--- their logs (last 100 lines, setup token left out)"
	$compose logs --no-color --timestamps 2>&1 | grep -v setup_token | tail -100
	echo "--- every container"
	docker ps -a --format '{{.Names}} {{.Image}} {{.Status}}'
}

inner_exit() {
	status=$?
	set +e
	[ "$status" = 0 ] || diagnose
	exit "$status"
}

# scenario <name> <project> <profile flags...>: starts the install from nothing, waits for
# /healthz, checks which services run, and removes it with its volumes.
scenario() {
	name=$1
	project=$2
	shift 2
	workers=
	running=
	terminals=
	compose="docker compose -p $project -f compose.yaml -f test.override.yaml $*"
	echo "-- $name"
	$compose down -v --remove-orphans >/dev/null 2>&1 || true
	[ -z "$(docker volume ls -q --filter "label=com.docker.compose.project=$project")" ] || fail "$name: volumes of an earlier run were left"
	$compose up -d --no-build --pull never --quiet-pull
	server=$($compose ps -q taskto)
	[ -n "$server" ] || die "$name: the server didn't start"
	i=0
	until [ "$(healthz_status "$server")" = "HTTP/1.0 200 OK" ]; do
		i=$((i + 1))
		[ "$i" -lt 90 ] || { fail "$name: /healthz never answered 200"; return 0; }
		sleep 1
	done
	pass "$name: the server answers /healthz"
	if docker exec "$server" test -s /removals-log/removals.log </dev/null; then pass "$name: the server keeps its removals log in its own volume"; else fail "$name: the server has no removals log in /removals-log"; fi
	workers=$(docker ps -a -q --filter "label=com.docker.compose.project=$project" --filter "label=com.docker.compose.service=cli-worker")
	running=$(docker ps -q --filter "label=com.docker.compose.project=$project" --filter "label=com.docker.compose.service=cli-worker")
	terminals=$(docker ps -a -q --filter "label=com.docker.compose.project=$project" --filter "label=com.docker.compose.service=terminal-worker")
}

inner() {
	id=$1
	cd /w
	trap inner_exit EXIT
	retry "pulling $DEBIAN" docker pull -q "$DEBIAN" >/dev/null
	docker build -q -t taskto-is -f - /w >/dev/null <<EOF
FROM $DEBIAN
COPY taskto taskto-terminal /usr/local/bin/
RUN find / -xdev -perm /6000 -type f -exec chmod a-s {} + \
 && mkdir -m 700 /data /removals-log && chown 65532:65532 /data /removals-log \
 && mkdir -p /homes /run/taskto-cli /terminal-homes /run/taskto-terminal && chmod 711 /homes /run/taskto-cli /run/taskto-terminal
EOF
	cat > test.override.yaml <<EOF
services:
  taskto:
    image: taskto-is
    entrypoint: [/usr/local/bin/taskto]
    user: "65532:65532"
    environment:
      TASKTO_ADDR: 0.0.0.0:8080
      TASKTO_DATA_DIR: /data
  cli-worker:
    image: taskto-is
    entrypoint: [/usr/local/bin/taskto, cli-worker]
  terminal-worker:
    image: taskto-is
    entrypoint: [/usr/local/bin/taskto-terminal]
EOF

	unset TASKTO_CLI_WORKERS TASKTO_BROWSER COMPOSE_PROFILES || true
	scenario "the default install" "$id-default"
	if [ -z "$workers" ]; then pass "the default install makes no CLI worker"; else fail "the default install made a CLI worker"; fi
	if [ -z "$terminals" ]; then pass "the default install makes no terminal worker"; else fail "the default install made a terminal worker"; fi
	$compose down -v --remove-orphans >/dev/null 2>&1
	[ -z "$(docker volume ls -q --filter "label=com.docker.compose.project=$id-default")" ] && pass "its volumes are gone" || fail "its volumes are left"

	export TASKTO_CLI_WORKERS=container
	scenario "the CLI profile" "$id-cli" --profile cli
	if [ -n "$running" ]; then pass "the CLI profile runs the worker"; else fail "the CLI profile didn't run the worker"; fi
	# It answers on its socket, or, where this machine can't isolate it, stays up and says why.
	i=0
	state=
	while [ -n "$terminals" ] && [ "$i" -lt 30 ]; do
		if docker exec "$terminals" test -S /run/taskto-terminal/worker.sock </dev/null; then state="serves terminals"; break; fi
		if docker logs "$terminals" 2>&1 | grep -q 'terminals are unavailable'; then state="stays up without terminals"; break; fi
		i=$((i + 1))
		sleep 1
	done
	docker logs "$terminals" 2>&1 | tail -5
	if [ -n "$state" ] && [ "$(docker inspect --format '{{.State.Status}} {{.RestartCount}}' "$terminals")" = "running 0" ]; then
		pass "the CLI profile's terminal worker $state"
	else
		fail "the CLI profile's terminal worker didn't stay up"
	fi
	$compose down -v --remove-orphans >/dev/null 2>&1
	[ -z "$(docker volume ls -q --filter "label=com.docker.compose.project=$id-cli")" ] && pass "its volumes are gone" || fail "its volumes are left"

	[ "$failed" = 0 ] || exit 1
	echo "install-start-test: OK"
}

case "${1:-}" in
inner) shift; inner "$@" ;;
*) outer "$@" ;;
esac
