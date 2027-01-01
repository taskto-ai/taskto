#!/bin/sh
# Proves that the pinned Codex can run a tool in the CLI worker's image, on its default model:
# the real worker, as root with the capabilities compose.yaml gives it, starts the image's Codex
# as a person's Unix user, and a stand-in for OpenAI's API asks for one harmless command, which
# the person allows once and refuses once (internal/cliworker/image_codex_linux_test.go). The
# container has no network, and there is no account or key.
#
#   deploy/cli-worker-tools-test.sh <image>
#
# Needs Go and Docker. Leaves nothing behind but the image it was given.
set -eu

[ $# -eq 1 ] || { echo "usage: cli-worker-tools-test.sh <image>" >&2; exit 2; }
image=$1
repo=$(cd "$(dirname "$0")/.." && pwd)
name="taskto-cli-worker-tools-$$"
tmp=$(mktemp -d)
trap 'docker rm -f "$name" >/dev/null 2>&1 || true; rm -rf "$tmp"' EXIT
trap 'exit 1' INT TERM

arch=$(docker image inspect --format '{{.Architecture}}' "$image")
(cd "$repo" && CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go test -c -o "$tmp/cliworker.test" ./internal/cliworker)
chmod 755 "$tmp" "$tmp/cliworker.test"

s=0
docker run --name "$name" --network none --cap-drop ALL \
	--cap-add SETUID --cap-add SETGID --cap-add CHOWN --cap-add KILL \
	--security-opt no-new-privileges:true --cpus 2 --memory 2g --pids-limit 512 \
	-e TASKTO_CLI_IMAGE_TOOLS=1 -v "$tmp/cliworker.test:/cliworker.test:ro" \
	--entrypoint /usr/bin/tini "$image" -- \
	/cliworker.test -test.v -test.timeout 4m -test.run '^TestImageCodexRunsToolsOnItsDefaultModel$' > "$tmp/out" 2>&1 || s=$?
cat "$tmp/out"
if [ "$s" -ne 0 ] || ! grep -q '^--- PASS: TestImageCodexRunsToolsOnItsDefaultModel' "$tmp/out"; then
	echo "cli-worker-tools-test: the image's Codex can't run tools" >&2
	exit 1
fi
echo "cli-worker-tools-test: OK"
