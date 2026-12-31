#!/usr/bin/env bash
# Fails unless every test of the official gallery's entries ran and passed. They skip without
# TASKTO_GALLERY_SOURCE, and go test calls a run of skipped tests a success.
#
#   .github/scripts/gallery-tests.sh <go test -json output>
#
# The names come from the source, so a new TestOfficial… or TestContractSkill… counts by itself.
set -euo pipefail

[ $# -eq 1 ] || { echo "usage: gallery-tests.sh go-test.json" >&2; exit 2; }
names=$(git grep -hoE '^func Test(Official|ContractSkill)[A-Za-z0-9_]*' -- '*_test.go' | sed 's/^func //' | sort -u)
[ -n "$names" ] || { echo "::error::no test of the official gallery's entries is in the source"; exit 1; }
results=$(grep '^{' "$1" | jq -r 'select(.Test != null and (.Action == "pass" or .Action == "skip" or .Action == "fail"))
  | "\(.Action) \(.Test)"')
failed=0
for name in $names; do
  if grep -qE "^(skip|fail) $name(/|\$)" <<< "$results"; then
    echo "::error::$name or a part of it was skipped or failed"
    failed=1
  elif ! grep -qx "pass $name" <<< "$results"; then
    echo "::error::$name has no result"
    failed=1
  else
    echo "ran: $name"
  fi
done
exit "$failed"
