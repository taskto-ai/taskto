#!/usr/bin/env bash
# Tells a macOS job that GitHub never gave a runner apart from one that ran and failed.
#
# Hosted arm64 macOS runners are sometimes not given for hours: GitHub then cancels the queued
# job with an empty runner name. Without this report such a run reads as a failed test.
#
# Usage: macos-runner-report.sh <jobs.jsonl> <own job name> <summary.md>
#   jobs.jsonl: one JSON object per line, each a job of this run attempt as the REST API
#   lists it (name, status, conclusion, runner_name).
# Appends a Markdown table to summary.md and prints a warning annotation per job without a runner.
# Exits 1 when a job ran and failed, 2 when the input can't be read or lists no other job, and 0 otherwise.
set -euo pipefail

fail() { echo "macos-runner-report: $*" >&2; exit 2; }

[ "$#" -eq 3 ] || fail "usage: macos-runner-report.sh <jobs.jsonl> <own job name> <summary.md>"
jobs=$1
self=$2
summary=$3
[ -f "$jobs" ] || fail "no such file: $jobs"
jq -e -s 'length > 0 and all(.[]; type == "object" and (.name | type) == "string")' "$jobs" >/dev/null 2>&1 \
  || fail "the jobs file is not one job object per line"

rows=$(jq -r -s --arg self "$self" '
  map(select(.name != $self))
  | .[]
  | (if (.runner_name // "") == "" and .conclusion == "cancelled" then "no-runner"
     elif .conclusion == "success" or .conclusion == "skipped" then "ok"
     elif .status != "completed" then "running"
     else "failed" end) as $kind
  | [$kind, (.conclusion // .status), .name] | @tsv' "$jobs")
[ -n "$rows" ] || fail "the jobs file lists no job but the report's own"

no_runner=0
failed=0
{
  echo "### macOS runners"
  echo
  echo "| Job | Result |"
  echo "|---|---|"
} >>"$summary"
while IFS=$'\t' read -r kind result name; do
  [ -n "$name" ] || continue
  case $kind in
    no-runner)
      no_runner=$((no_runner + 1))
      echo "| $name | not run: GitHub gave no macOS runner |" >>"$summary"
      echo "::warning title=No macOS runner::$name never got a hosted macOS runner, so its tests did not run. This is not a test failure."
      ;;
    failed)
      failed=$((failed + 1))
      echo "| $name | $result |" >>"$summary"
      ;;
    *)
      echo "| $name | $result |" >>"$summary"
      ;;
  esac
done <<<"$rows"

if [ "$failed" -gt 0 ]; then
  verdict="$failed job(s) ran and did not pass."
elif [ "$no_runner" -gt 0 ]; then
  verdict="$no_runner job(s) did not run because GitHub gave no hosted macOS runner. Nothing that ran failed."
else
  verdict="Every macOS job got a runner."
fi
printf '\n%s\n' "$verdict" >>"$summary"
echo "$verdict"
[ "$failed" -eq 0 ] || exit 1
