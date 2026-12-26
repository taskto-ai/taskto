#!/usr/bin/env bash
set -uo pipefail
export HOME=/Users/$(id -un) USER=$(id -un)
sudo -n true 2>/dev/null && { echo "this account still has sudo without a password"; exit 1; }
mkdir -p "$ACC_WORK/data" "$ACC_WORK/removals"
"$ACC_WORK/taskto" -addr 127.0.0.1:18080 -data-dir "$ACC_WORK/data" -removals-log-dir "$ACC_WORK/removals" -insecure-cookies -paired-computers -computer-terminals -cli-workers local -agent -agent-node "$ACC_NODE" -agent-entry "$ACC_WORK/agent/dist/index.js" >"$ACC_WORK/server.log" 2>&1 &
server=$!
for _ in $(seq 60); do curl -fsS http://127.0.0.1:18080/healthz >/dev/null 2>&1 && break; sleep 1; done
export ACC_TOKEN=$(grep -o 'setup_token=[A-Za-z0-9_-]*' "$ACC_WORK/server.log" | tail -1 | cut -d= -f2)
python3 "$ACC_REPO/.acceptance/drive.py"; status=$?
grep -E 'resume=|ERROR' "$ACC_WORK/server.log" | tail -20
kill $server
exit $status
