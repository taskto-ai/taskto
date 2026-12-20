#!/usr/bin/env bash
#
# Runs a command, as root, while a person's account has no passwordless sudo, and puts the sudoers
# rules back when the command ends, however it ends.
#
#   sudo bash macos-without-sudo.sh <person> <command> [args...]
#   sudo bash macos-without-sudo.sh --restore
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
# them from there, and fails unless the person can then no longer run sudo without a password. Every
# file is replaced by renaming a complete copy made beside it over it, so sudo never reads a half-written
# one, and the copies are made so that a rewrite or a restore that dies leaves the original in place.
# Only regular files are rewritten or restored: a link is left as it is, and a restore whose target is
# no longer a regular file fails and keeps the backup.
#
# The command runs in the background and the script waits for it, because bash runs a trap only after
# a foreground command ends: a TERM, INT or HUP puts the rules back at once, then stops the command.
# `--restore` puts the rules back from a backup an earlier run left (a run that was killed without a
# chance to clean up), and does nothing when there is no backup; the job runs it as a step that always
# runs, whatever happened to the test.
# SUDOERS_FILE, SUDOERS_DIR, SUDOERS_BACKUP_DIR, VISUDO and PERSON_SUDO_PROBE replace what the
# job uses, for the script's own tests.

set -euo pipefail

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

restored=1
child=

replace_atomically() {
	local source=$1 target=$2 staged
	if [ -L "$target" ] || { [ -e "$target" ] && [ ! -f "$target" ]; }; then
		echo "macos-without-sudo: $target is not a regular file" >&2
		return 1
	fi
	staged=$(mktemp "$(dirname "$target")/.taskto-ci.XXXXXX") || return 1
	if ! cp -p "$source" "$staged" || ! mv -f "$staged" "$target"; then
		rm -f "$staged"
		return 1
	fi
}

restore() {
	set +e
	local original saved status=0
	[ "$restored" -eq 0 ] || return 0
	for saved in "$backup"/*.rules; do
		[ -e "$saved" ] || continue
		original=$(cat "${saved%.rules}.path")
		if ! replace_atomically "$saved" "$original"; then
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

if [ "${1:-}" = --restore ]; then
	[ "$#" -eq 1 ] || fail "--restore takes no other argument"
	if [ -d "$backup" ]; then
		restored=0
		restore || fail "the sudoers rules could not be put back from $backup, which is kept"
		echo "macos-without-sudo: put the sudoers rules back from an earlier run's backup" >&2
	fi
	exit 0
fi

person=${1:?usage: macos-without-sudo.sh <person> <command> [args...] | --restore}
shift
[ "$#" -gt 0 ] || { echo "macos-without-sudo: no command to run" >&2; exit 64; }

if [ -e "$backup" ]; then
	fail "$backup is already there: a run did not put the sudoers rules back"
fi

stop_child() {
	local target=$1 waited=0
	[ -n "$target" ] || return 0
	kill -TERM "$target" 2>/dev/null || return 0
	while kill -0 "$target" 2>/dev/null && [ "$waited" -lt 20 ]; do
		sleep 0.5
		waited=$((waited + 1))
	done
	kill -KILL "$target" 2>/dev/null || true
	wait "$target" 2>/dev/null || true
}

on_signal() {
	local status=$1 started=$!
	trap - TERM INT HUP
	restore || true
	stop_child "${child:-$started}"
	exit "$status"
}

finish() {
	local status=$?
	restore || status=1
	exit "$status"
}
trap finish EXIT
trap 'on_signal 143' TERM
trap 'on_signal 130' INT
trap 'on_signal 129' HUP

candidates=()
[ -f "$sudoers_file" ] && [ ! -L "$sudoers_file" ] && candidates+=("$sudoers_file")
if [ -d "$sudoers_dir" ]; then
	for file in "$sudoers_dir"/*; do
		[ -f "$file" ] && [ ! -L "$file" ] && candidates+=("$file")
	done
fi

mkdir -m 700 "$backup"
restored=0
count=0
for file in "${candidates[@]}"; do
	grep -q -E 'NOPASSWD|!authenticate' "$file" || continue
	count=$((count + 1))
	printf '%s' "$file" >"$backup/$count.path"
	cp -p "$file" "$backup/$count.rules.partial"
	mv "$backup/$count.rules.partial" "$backup/$count.rules"
	rewritten=$(mktemp "$(dirname "$file")/.taskto-ci.XXXXXX")
	cp -p "$file" "$rewritten"
	sed -E 's/NOPASSWD:[[:space:]]*//g; s/!authenticate/authenticate/g' "$file" >"$rewritten"
	if ! "$visudo" -cf "$rewritten" >/dev/null; then
		rm -f "$rewritten"
		fail "visudo refuses the rewrite of $file, which was left as it is"
	fi
	mv -f "$rewritten" "$file"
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
status=0
"$@" &
child=$!
wait "$child" || status=$?
child=
exit "$status"
