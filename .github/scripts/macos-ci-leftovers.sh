#!/usr/bin/env bash
#
# What the privileged macOS tests may leave behind, and how the job finds and removes it.
#
#   macos-ci-leftovers.sh check   fails if a test-made user, group or directory is left
#   macos-ci-leftovers.sh clean   removes every one it can, then runs the check
#
# Every name the tests make starts with _taskto-ci- (users and groups, and the directories
# under /Library/Application Support) or taskto-ci- (the directories directly in /Library,
# the daemon and agent plists in /Library/LaunchDaemons and /Library/LaunchAgents, the log in
# /Library/Logs, the rotation entry in /etc/newsyslog.d, and the launchd jobs of those plists,
# loaded in the system domain or in the runner's own session).
# A listing that cannot be read is an error, never an empty listing, grep's "no match" (1)
# is told apart from its errors (2 and above), and every deletion is attempted before the
# script fails. The runner's session domain may not exist, and then no job can be in it: only
# launchctl's status 112 (no such domain) says so, and any other failure of the probe fails the script.

set -euo pipefail

record_pattern='^_taskto-ci-[A-Za-z0-9-]+$'
directory_roots=("/Library" "/Library/Application Support" "/Library/LaunchDaemons" "/Library/LaunchAgents" "/Library/Logs" "/etc/newsyslog.d")
directory_patterns=('^taskto-ci-[A-Za-z0-9-]+$' '^_taskto-ci-[A-Za-z0-9-]+$' '^taskto-ci-[A-Za-z0-9.-]+$' '^taskto-ci-[A-Za-z0-9.-]+$' '^taskto-ci-[A-Za-z0-9.-]+$' '^taskto-ci-[A-Za-z0-9.-]+$')
job_pattern='^taskto-ci-[A-Za-z0-9.-]+$'
session_domain="gui/$(id -u)"

failures=0

fail() {
  echo "$*" >&2
  failures=1
}

matching_lines() {
  local pattern=$1 listing=$2 matches status=0
  matches=$(grep -E -- "$pattern" <<<"$listing") || status=$?
  if [ "$status" -gt 1 ]; then
    echo "grep failed with status $status" >&2
    return 2
  fi
  if [ -n "$matches" ]; then
    printf '%s\n' "$matches"
  fi
  return 0
}

list_records() {
  local kind=$1 listing
  if ! listing=$(dscl . -list "/$kind"); then
    echo "could not list /$kind" >&2
    return 2
  fi
  matching_lines "$record_pattern" "$listing"
}

list_directories() {
  local root=$1 pattern=$2 listing
  if [ ! -d "$root" ] || [ ! -r "$root" ] || [ ! -x "$root" ]; then
    echo "cannot read the directory $root" >&2
    return 2
  fi
  if ! listing=$(ls -A "$root"); then
    echo "could not list $root" >&2
    return 2
  fi
  matching_lines "$pattern" "$listing"
}

list_jobs() {
  local domain=$1 listing fields
  if ! listing=$(sudo launchctl print "$domain"); then
    echo "could not list the jobs of $domain" >&2
    return 2
  fi
  fields=$(awk '{ print $NF }' <<<"$listing")
  matching_lines "$job_pattern" "$fields" | sort -u
}

list_session_jobs() {
  local status=0
  sudo launchctl print "$session_domain" >/dev/null 2>&1 || status=$?
  case "$status" in
    0) list_jobs "$session_domain" ;;
    112) return 0 ;;
    *)
      echo "could not tell whether $session_domain exists: launchctl exited with status $status" >&2
      return 2
      ;;
  esac
}

remove_jobs() {
  local domain names name
  for domain in system "$session_domain"; do
    if [ "$domain" = system ]; then
      names=$(list_jobs system) || { fail "could not list the jobs of system to clean it"; continue; }
    else
      names=$(list_session_jobs) || { fail "could not list the jobs of $domain to clean it"; continue; }
    fi
    while IFS= read -r name; do
      [ -n "$name" ] || continue
      if ! sudo launchctl bootout "$domain/$name"; then
        fail "could not boot out $domain/$name"
      fi
    done <<<"$names"
  done
}

report_leftovers() {
  local label=$1 found=0 kind root index names domain
  for domain in system "$session_domain"; do
    if [ "$domain" = system ]; then
      names=$(list_jobs system) || { fail "could not check the jobs of system"; continue; }
    else
      names=$(list_session_jobs) || { fail "could not check the jobs of $domain"; continue; }
    fi
    if [ -n "$names" ]; then
      echo "$label as jobs of $domain:" >&2
      sed 's/^/  /' <<<"$names" >&2
      found=1
    fi
  done
  for kind in Users Groups; do
    if ! names=$(list_records "$kind"); then
      fail "could not check /$kind"
      continue
    fi
    if [ -n "$names" ]; then
      echo "$label in /$kind:" >&2
      sed 's/^/  /' <<<"$names" >&2
      found=1
    fi
  done
  for index in "${!directory_roots[@]}"; do
    root=${directory_roots[$index]}
    if ! names=$(list_directories "$root" "${directory_patterns[$index]}"); then
      fail "could not check $root"
      continue
    fi
    if [ -n "$names" ]; then
      echo "$label in $root:" >&2
      sed 's/^/  /' <<<"$names" >&2
      found=1
    fi
  done
  if [ "$found" -ne 0 ]; then
    failures=1
  fi
}

remove_records() {
  local kind names name
  for kind in Users Groups; do
    if ! names=$(list_records "$kind"); then
      fail "could not list /$kind to clean it"
      continue
    fi
    while IFS= read -r name; do
      [ -n "$name" ] || continue
      if ! sudo dscl . -delete "/$kind/$name"; then
        fail "could not delete /$kind/$name"
      fi
    done <<<"$names"
  done
}

remove_directories() {
  local index root names name
  for index in "${!directory_roots[@]}"; do
    root=${directory_roots[$index]}
    if ! names=$(list_directories "$root" "${directory_patterns[$index]}"); then
      fail "could not list $root to clean it"
      continue
    fi
    while IFS= read -r name; do
      [ -n "$name" ] || continue
      if ! sudo rm -rf -- "$root/$name"; then
        fail "could not remove $root/$name"
      fi
    done <<<"$names"
  done
}

case "${1:-}" in
check)
  report_leftovers "left by the tests"
  ;;
clean)
  remove_jobs
  remove_records
  remove_directories
  report_leftovers "still there after the cleanup"
  ;;
*)
  echo "usage: $0 check|clean" >&2
  exit 64
  ;;
esac

exit "$failures"
