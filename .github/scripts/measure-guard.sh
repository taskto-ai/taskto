#!/usr/bin/env bash
# Temporary: repeats the real Chrome test with the old and the new step bound, in turn, with
# Chrome copied afresh and the disk cache dropped before each run, beside the CI's other packages.
set -u
mkdir -p measure
app="/Applications/Google Chrome.app"
test -d "$app" || brew install --cask google-chrome
sysctl -n hw.ncpu hw.memsize
sudo ditto "$app" /Applications/kept.app
go test -c -o measure/browser.test ./internal/browser
go test -count=1 -run XXX ./internal/nodes/... ./internal/cliworker/... ./cmd/taskto >/dev/null 2>&1
(while :; do go test -count=1 -timeout 10m ./internal/nodes/... ./internal/nodejobs/... ./internal/cliworker/... ./cmd/taskto >/dev/null 2>&1; done) &
load=$!
end=$(( $(date +%s) + 48 * 60 ))
i=0
while [ "$(date +%s)" -lt "$end" ]; do
  i=$((i + 1))
  for old in 1 0; do
    sudo rm -rf "$app"
    sudo ditto /Applications/kept.app "$app"
    sudo purge
    out="measure/run-$i-old$old.txt"
    begun=$(date +%s)
    (cd internal/browser && GUARD_OLD=$old TASKTO_MACOS_BROWSER_IT=1 ../../measure/browser.test -test.v -test.timeout 8m -test.run 'TestRealChromeBehindTheFilter') >"$out" 2>&1
    code=$?
    max=$(awk '/^GUARDSTEP/ && $3 > m { m = $3; n = $2 } END { print m, n }' "$out")
    echo "RUN $i old=$old exit=$code seconds=$(( $(date +%s) - begun )) slowest_step_ms=$max load=$(sysctl -n vm.loadavg | tr -d '{}')" | tee -a measure/summary.txt
    [ "$code" = 0 ] || grep -E 'desktop_real|could not start|GUARDSTEP' "$out" | head -30
  done
done
kill "$load"
rm -f measure/browser.test
