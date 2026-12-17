#!/usr/bin/env bash
#
# Runs the privileged macOS tests and fails when they did not really run.
#
#   macos-privileged-tests.sh <test binary> [NAME=value ...]
#
# The NAME=value arguments are put in the root environment of the tests (the paths of the fake
# programs the daemon tests install).
#
# A test binary exits 0 when its filter matches nothing and when every test it ran skipped,
# so the exit status alone proves nothing. This script counts the TestPrivileged tests the
# binary defines (-test.list, so the number follows the code), runs them as root through sudo
# (PRIVILEGED_SUDO replaces "sudo" for the script's own tests), and fails when the binary
# fails, when any TestPrivileged test or subtest skipped, or when fewer top-level
# TestPrivileged tests passed than are defined.

set -euo pipefail

binary=${1:?usage: macos-privileged-tests.sh <test binary> [NAME=value ...]}
shift
extra=("$@")
as_root=${PRIVILEGED_SUDO-sudo}
pattern='^TestPrivileged'

defined=$("$binary" -test.list "$pattern" | grep -c -E "$pattern" || true)
if [ "$defined" -eq 0 ]; then
  echo "the test binary defines no TestPrivileged test" >&2
  exit 1
fi

log=$(mktemp)
trap 'rm -f "$log"' EXIT

status=0
# shellcheck disable=SC2086
$as_root env TASKTO_MACOS_PRIVILEGED=1 ${extra[@]+"${extra[@]}"} "$binary" -test.run "$pattern" -test.v -test.timeout 40m >"$log" 2>&1 || status=$?
cat "$log"

if [ "$status" -ne 0 ]; then
  echo "the privileged tests failed with status $status" >&2
  exit "$status"
fi

skipped=$(grep -c -E '^[[:space:]]*--- SKIP: TestPrivileged' "$log" || true)
if [ "$skipped" -ne 0 ]; then
  echo "$skipped privileged test(s) skipped, which leaves them unproven:" >&2
  grep -E '^[[:space:]]*--- SKIP: TestPrivileged' "$log" >&2
  exit 1
fi

passed=$(grep -c -E '^--- PASS: TestPrivileged' "$log" || true)
if [ "$passed" -lt "$defined" ]; then
  echo "only $passed of the $defined TestPrivileged tests passed" >&2
  exit 1
fi
echo "$passed of $defined privileged tests passed, none skipped"
