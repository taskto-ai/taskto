#!/usr/bin/env bash
set -euo pipefail
root=$(pwd); case ${OSTYPE:-} in msys*) root=$(cygpath -m "$root") ;; esac
{ printf '{"Replace":{'; for f in clitest antigravity gauge quickexit; do printf '"%s/internal/cliworker/clitest/%s.go":"%s/.acceptance/fake/%s.go.txt",' "$root" $f "$root" $f; done
printf '"%s/cmd/acceptance-fakecli/main.go":"%s/.acceptance/fake/main.go.txt"}}' "$root" "$root"; } >"$1/overlay.json"
go build -overlay "$1/overlay.json" -o "$2" ./cmd/acceptance-fakecli
