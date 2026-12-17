#!/usr/bin/env bash
#
# The full-install job's one test, run for real on a hosted macOS runner and checked to have run.
#
#   macos-e2e-tests.sh <test binary> <program built with -tags taskto_ci_sip> <program built without it>
#
# The test (internal/nodes/full_install_darwin_test.go, TestFullInstall) runs as the runner's own
# user and asks sudo for every privileged step: it installs the node for real, pairs it with an
# in-process server, runs a turn, kills the node, uninstalls, and does it all twice. A hosted
# runner has System Integrity Protection off, which install refuses, so the first program is
# built with the tag that points the check at a fake csrutil, which this script makes in a root-owned
# directory and removes. The second program, built without the tag, is the one the test shows
# refusing that Mac. The programs are copied into a root-owned directory first, since the install
# refuses a program that anyone but root can replace while it is copied.
#
# A test binary exits 0 when its filter matches nothing and when its test skipped, so this script
# fails unless TestFullInstall and all three of its subtests passed and none skipped.
# PRIVILEGED_SUDO, E2E_ROOT_DIR and E2E_OWNER replace "sudo", "/Library" and "root:wheel" for the
# script's own tests.

set -euo pipefail

binary=${1:?usage: macos-e2e-tests.sh <test binary> <tagged program> <plain program>}
tagged=${2:?the program built with the CI tag}
plain=${3:?the program built without it}
as_root=${PRIVILEGED_SUDO-sudo}
root_dir=${E2E_ROOT_DIR-/Library}
owner=${E2E_OWNER-root:wheel}
programs=$root_dir/taskto-ci-programs
fake=$root_dir/taskto-ci-csrutil

log=$(mktemp)

cleanup() {
	set +e
	if [ -x "$programs/taskto" ]; then
		$as_root "$programs/taskto" node uninstall >/dev/null 2>&1
	fi
	$as_root rm -rf "$programs" "$fake"
	rm -f "$log"
}
trap cleanup EXIT

$as_root install -d -m 755 "$programs" "$fake"
$as_root install -m 755 "$tagged" "$programs/taskto"
$as_root install -m 755 "$plain" "$programs/taskto-plain"
printf '#!/bin/sh\nprintf "System Integrity Protection status: enabled.\\n"\n' | $as_root tee "$fake/csrutil" >/dev/null
$as_root chmod 755 "$fake/csrutil"
$as_root chown -R "$owner" "$programs" "$fake"

status=0
TASKTO_MACOS_E2E=1 TASKTO_E2E_PROGRAM="$programs/taskto" TASKTO_E2E_PLAIN_PROGRAM="$programs/taskto-plain" \
	"$binary" -test.run '^TestFullInstall$' -test.v -test.timeout 25m >"$log" 2>&1 || status=$?
cat "$log"

if [ "$status" -ne 0 ]; then
	echo "the full-install test failed with status $status" >&2
	exit "$status"
fi
if grep -q -E '^[[:space:]]*--- SKIP: TestFullInstall' "$log"; then
	echo "the full-install test or a subtest skipped, which leaves the install unproven" >&2
	exit 1
fi
passed=$(grep -c -E '^[[:space:]]*--- PASS: TestFullInstall(/|[[:space:]])' "$log" || true)
if [ "$passed" -lt 4 ]; then
	echo "only $passed of the full-install test's 4 parts passed" >&2
	exit 1
fi
echo "the full-install test passed with all of its parts, none skipped"
