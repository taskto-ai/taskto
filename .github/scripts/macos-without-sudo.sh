#!/usr/bin/env bash
#
# Runs a command, as root, while a person's account has no passwordless sudo, and puts the sudoers
# rules back when the command ends, however it ends.
#
#   sudo bash macos-without-sudo.sh <person> <command> [args...]
#
# The node refuses to start for an account that can run a command as root without a password, and
# a hosted macOS runner's account can (NOPASSWD in /etc/sudoers or a file of /etc/sudoers.d). The
# full-install job needs the production node to start in the runner's own graphical session, which
# is the only one a hosted runner has, so this makes the runner what a person's account is on a real
# Mac (an administrator who has to type a password for sudo) for as long as the test runs, and the
# test itself runs as root, which is what `sudo taskto node install` is. The refusal in the program
# is not touched.
#
# It rewrites every sudoers file that says NOPASSWD (and `!authenticate`) without the word, checks each
# with visudo before it replaces the file, keeps the originals in a root-owned directory and restores
# them from there, and fails unless the person can then no longer run sudo without a password.
# SUDOERS_FILE, SUDOERS_DIR, SUDOERS_BACKUP_DIR, VISUDO and PERSON_SUDO_PROBE replace what the
# job uses, for the script's own tests.

set -euo pipefail

person=${1:?usage: macos-without-sudo.sh <person> <command> [args...]}
shift
[ "$#" -gt 0 ] || { echo "macos-without-sudo: no command to run" >&2; exit 64; }

sudoers_file=${SUDOERS_FILE-/etc/sudoers}
sudoers_dir=${SUDOERS_DIR-/etc/sudoers.d}
backup=${SUDOERS_BACKUP_DIR-/Library/taskto-ci-sudoers}
visudo=${VISUDO-/usr/sbin/visudo}
probe=${PERSON_SUDO_PROBE-/usr/bin/sudo}

fail() {
	echo "macos-without-sudo: $*" >&2
	exit 1
}

if [ "${SUDOERS_FILE+x}" != x ] && [ "$(id -u)" -ne 0 ]; then
	fail "this runs as root"
fi
if [ -e "$backup" ]; then
	fail "$backup is already there: a run did not put the sudoers rules back"
fi

restored=1

restore() {
	set +e
	local original saved status=0
	[ "$restored" -eq 0 ] || return 0
	for saved in "$backup"/*.rules; do
		[ -e "$saved" ] || continue
		original=$(cat "${saved%.rules}.path")
		if ! cp -p "$saved" "$original"; then
			echo "macos-without-sudo: could not put $original back from $saved" >&2
			status=1
		fi
	done
	if [ "$status" -eq 0 ]; then
		rm -rf "$backup"
		restored=1
	fi
	return "$status"
}

finish() {
	local status=$?
	restore || status=1
	exit "$status"
}
trap finish EXIT
trap 'exit 143' TERM
trap 'exit 130' INT
trap 'exit 129' HUP

candidates=()
[ -f "$sudoers_file" ] && candidates+=("$sudoers_file")
if [ -d "$sudoers_dir" ]; then
	for file in "$sudoers_dir"/*; do
		[ -f "$file" ] && candidates+=("$file")
	done
fi

mkdir -m 700 "$backup"
restored=0
count=0
for file in "${candidates[@]}"; do
	grep -q -E 'NOPASSWD|!authenticate' "$file" || continue
	count=$((count + 1))
	cp -p "$file" "$backup/$count.rules"
	printf '%s' "$file" >"$backup/$count.path"
	rewritten=$(mktemp "$backup/rewrite.XXXXXX")
	sed -E 's/NOPASSWD:[[:space:]]*//g; s/!authenticate/authenticate/g' "$file" >"$rewritten"
	chmod 440 "$rewritten"
	"$visudo" -cf "$rewritten" >/dev/null || fail "visudo refuses the rewrite of $file, which was left as it is"
	cp "$rewritten" "$file"
	rm -f "$rewritten"
done

if [ "$count" -eq 0 ]; then
	rm -rf "$backup"
	restored=1
	fail "no sudoers file says NOPASSWD, so the layout of this runner is not the one this script was written for: look at /etc/sudoers and /etc/sudoers.d"
fi

for file in "${candidates[@]}"; do
	if grep -q -E 'NOPASSWD|!authenticate' "$file"; then
		fail "$file still allows sudo without a password"
	fi
done
if "$probe" -n -u "$person" /usr/bin/sudo -n true >/dev/null 2>&1; then
	fail "$person can still run sudo without a password"
fi
if "$probe" -n -u "$person" /usr/bin/sudo -n -l 2>/dev/null | grep -q NOPASSWD; then
	fail "$person's sudo rules still list NOPASSWD"
fi

echo "macos-without-sudo: $person has no passwordless sudo; the rules go back when the command ends" >&2
"$@"
