#!/bin/sh
set -eu
name="test-taskto-terminal-$$"
dir=$(mktemp -d)
cleanup() {
    docker rm -f "$name" >/dev/null 2>&1 || true
    docker volume rm "$name-run" >/dev/null 2>&1 || true
    docker image rm "$name" >/dev/null 2>&1 || true
    rm -f "$dir/cliworker" "$dir/cliaccounts"
    rmdir "$dir"
}
trap cleanup EXIT
docker build -t "$name" -f deploy/terminal.Dockerfile .
arch=$(docker image inspect "$name" --format '{{.Architecture}}')
for pkg in cliworker cliaccounts; do
    GOOS=linux GOARCH="$arch" CGO_ENABLED=0 go test -c -o "$dir/$pkg" "./internal/$pkg"
done
for pkg in cliworker cliaccounts; do
    docker volume create "$name-run"
    docker run -d --name "$name" --init --network none --read-only \
        --tmpfs /terminal-homes:rw,nosuid,nodev,size=512m,mode=0711 \
        --cap-drop ALL --cap-add SETUID --cap-add SETGID --cap-add CHOWN --cap-add KILL \
        --security-opt no-new-privileges:true -v "$name-run:/run/taskto-terminal" "$name"
    docker run --name "$name-$pkg" -i --rm --network none --user 65532:65532 \
    -v "$name-run:/run/taskto-terminal:ro" -e TASKTO_TERMINAL_IT=1 \
    --entrypoint /bin/sh "$name" -ec '
    cat > /tmp/test
    chmod 755 /tmp/test
    for attempt in 1 2 3 4 5; do
        if test -S /run/taskto-terminal/worker.sock; then break; fi
        sleep 1
    done
    exec /tmp/test -test.run "^TestTerminalContainer$" -test.v' < "$dir/$pkg"
    docker rm -f "$name" >/dev/null
    docker volume rm "$name-run" >/dev/null
done
