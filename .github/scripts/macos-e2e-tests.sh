#!/usr/bin/env bash
#
# The full-install job's one test, run for real on a hosted macOS runner and checked to have run.
#
#   macos-e2e-tests.sh <test binary> <program built with -tags taskto_ci_sip> <program built without it>
#
# The test (internal/nodes/full_install_darwin_test.go, TestFullInstall) runs as root, which is what
# `sudo taskto node install` is, for the runner's account as the person: it installs the node for real,
# pairs it with an in-process server, runs a turn in the person's graphical session, kills the node,
# runs another turn on the tunnel the new node opened, uninstalls, and does it all twice. The node
# refuses to start for an account that can run sudo without a password, which a hosted runner's account can,
# so the test runs through macos-without-sudo.sh, which takes that away from the person for the length of
# the run and puts it back. A hosted runner has System Integrity Protection off, which install refuses, so
# the first program is built with the tag that points the check at a fake csrutil, which this script makes in
# a root-owned directory and removes. The second program, built without the tag, is the one the test shows
# refusing that Mac. The programs are copied into a root-owned directory first, since the install refuses a
# program that anyone but root can replace while it is copied.
#
# A test binary exits 0 when its filter matches nothing and when its test skipped, so this script fails
# unless every test and subtest named in `required` below printed its own PASS line and none skipped.
# The job claims the node's production names first (macos-ci-leftovers.sh claim-install, which refuses a
# runner where any of them is already in use and records that this job owns them in TASKTO_CI_INSTALL_CLAIM),
# and this script does nothing at all, and removes nothing, without that record. If the test dies halfway,
# the real install is uninstalled through a terminal (the daemon refuses to without one), only because the
# record says the install is the job's, and the staged program is kept unless the install is gone.
# PRIVILEGED_SUDO, E2E_ROOT_DIR, E2E_OWNER, E2E_PERSON, E2E_PTY and TASKTO_CI_INSTALL_CLAIM replace "sudo", "/Library", "root:wheel", the
# runner's account and "script -q /dev/null", and SUDOERS_FILE, SUDOERS_DIR, SUDOERS_BACKUP_DIR, VISUDO and
# PERSON_SUDO_PROBE are passed on to macos-without-sudo.sh, all for the script's own tests (the claim's path is
# /private/var/db/taskto-ci-install.claim, the same in macos-ci-leftovers.sh).

set -euo pipefail

binary=${1:?usage: macos-e2e-tests.sh <test binary> <tagged program> <plain program>}
tagged=${2:?the program built with the CI tag}
plain=${3:?the program built without it}
as_root=${PRIVILEGED_SUDO-sudo}
root_dir=${E2E_ROOT_DIR-/Library}
owner=${E2E_OWNER-root:wheel}
person=${E2E_PERSON-$(id -un)}
programs=$root_dir/taskto-ci-programs
fake=$root_dir/taskto-ci-csrutil
here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
read -r -a pty <<<"${E2E_PTY-script -q /dev/null}"
claim=${TASKTO_CI_INSTALL_CLAIM-/private/var/db/taskto-ci-install.claim}
claim_owner="run ${GITHUB_RUN_ID:-local} attempt ${GITHUB_RUN_ATTEMPT:-0} job ${GITHUB_JOB:-none}"
installed=("$root_dir/LaunchDaemons/ai.taskto.node.plist" "$root_dir/Application Support/taskto/node/install.json")

required=(
	TestFullInstall
	TestFullInstall/the_person_cannot_run_sudo_without_a_password
	TestFullInstall/a_Mac_with_System_Integrity_Protection_off_is_refused
	TestFullInstall/the_first_install
	TestFullInstall/the_same_install_again_after_an_uninstall
)

claimed() {
	$as_root test -f "$claim" && [ "$($as_root cat "$claim")" = "$claim_owner" ]
}

if ! claimed; then
	echo "this job has not claimed the node's production names (macos-ci-leftovers.sh claim-install), so the install is not run and nothing is removed" >&2
	exit 1
fi

log=$(mktemp)

cleanup() {
	local status=$? path left=0
	set +e
	if [ -x "$programs/taskto" ] && claimed; then
		$as_root "${pty[@]}" "$programs/taskto" node uninstall >/dev/null 2>&1 </dev/null
		for path in "${installed[@]}"; do
			if [ -e "$path" ] || [ -L "$path" ]; then
				echo "the node's install is still there after the fallback uninstall: $path" >&2
				left=1
			fi
		done
	fi
	if [ "$left" -eq 0 ]; then
		$as_root rm -rf "$programs" "$fake"
	else
		status=1
	fi
	rm -f "$log"
	exit "$status"
}
trap cleanup EXIT

$as_root install -d -m 755 "$programs" "$fake"
$as_root install -m 755 "$tagged" "$programs/taskto"
$as_root install -m 755 "$plain" "$programs/taskto-plain"
printf '#!/bin/sh\nprintf "System Integrity Protection status: enabled.\\n"\n' | $as_root tee "$fake/csrutil" >/dev/null
$as_root chmod 755 "$fake/csrutil"
$as_root chown -R "$owner" "$programs" "$fake"

without_sudo=(SUDOERS_BACKUP_DIR="${SUDOERS_BACKUP_DIR-$root_dir/taskto-ci-sudoers}")
for name in SUDOERS_FILE SUDOERS_DIR VISUDO PERSON_SUDO_PROBE; do
	if [ "${!name+x}" = x ]; then
		without_sudo+=("$name=${!name}")
	fi
done

status=0
$as_root env "${without_sudo[@]}" bash "$here/macos-without-sudo.sh" "$person" \
	env TASKTO_MACOS_E2E=1 TASKTO_E2E_PERSON="$person" TASKTO_E2E_PROGRAM="$programs/taskto" TASKTO_E2E_PLAIN_PROGRAM="$programs/taskto-plain" \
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
missing=0
for name in "${required[@]}"; do
	if ! grep -q -E "^[[:space:]]*--- PASS: ${name} \\(" "$log"; then
		echo "the full-install test's $name did not print a PASS line" >&2
		missing=1
	fi
done
if [ "$missing" -ne 0 ]; then
	exit 1
fi
echo "the full-install test passed with all ${#required[@]} of its parts, none skipped"
