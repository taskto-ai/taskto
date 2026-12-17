#!/usr/bin/env bash
#
# What the privileged macOS tests may leave behind, and how the job finds and removes it.
#
#   macos-ci-leftovers.sh check           fails if a test-made user, group or directory is left
#   macos-ci-leftovers.sh clean           removes every one it can, then runs the check
#   macos-ci-leftovers.sh check-install   the check, and also fails if the node's real install is left
#   macos-ci-leftovers.sh claim-install   refuses if any production name is already in use, and
#                                         otherwise records that this job owns them
#   macos-ci-leftovers.sh clean-install   the clean, and also removes the node's real install, but
#                                         only when this job recorded its claim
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
#
# The full-install job installs the node under its production names (the label ai.taskto.node and its
# session job, the role account _taskto-node, the plist, log and newsyslog entry, the directories under
# /Library/Application Support/taskto and the two run directories), which none of the patterns above
# match, and which a test failing halfway can leave. Only that job asks for the -install modes, on a
# runner that is thrown away after it: a mode without the suffix never touches them, and the two
# privileged jobs, which run the production names against nothing, never ask for them.
#
# Removing production names by name is only right for names the job itself made, so the job first runs
# claim-install, which refuses (and records nothing) when a job, account or path of the node is already
# there, and otherwise writes the claim, a file at TASKTO_CI_INSTALL_CLAIM (/private/var/db/taskto-ci-install.claim,
# outside every directory this script lists, so it is never a leftover itself) holding this run's id, attempt
# and job. A claim with any other owner, such as one an earlier run left, counts as none. Without the claim,
# clean-install does what clean does and leaves the production names alone, and check-install still reports them.
# The sudoers backup that macos-without-sudo.sh keeps (/Library/taskto-ci-sudoers) is never removed here,
# since it is the only copy of the runner's rules: the job puts the rules back from it first, and a backup
# that is still there is reported as a leftover.
# PRIVILEGED_SUDO, DSCL and FS_ROOT (put before every absolute path) replace "sudo", "dscl" and "", and
# TASKTO_CI_INSTALL_CLAIM the claim's path, for the script's own tests.

set -euo pipefail

record_pattern='^_taskto-ci-[A-Za-z0-9-]+$'
as_root=${PRIVILEGED_SUDO-sudo}
dscl_tool=${DSCL-dscl}
fs_root=${FS_ROOT-}
claim=${TASKTO_CI_INSTALL_CLAIM-/private/var/db/taskto-ci-install.claim}
claim_owner="run ${GITHUB_RUN_ID:-local} attempt ${GITHUB_RUN_ATTEMPT:-0} job ${GITHUB_JOB:-none}"
sudoers_backup_name=taskto-ci-sudoers
directory_roots=("$fs_root/Library" "$fs_root/Library/Application Support" "$fs_root/Library/LaunchDaemons" "$fs_root/Library/LaunchAgents" "$fs_root/Library/Logs" "$fs_root/etc/newsyslog.d")
directory_patterns=('^taskto-ci-[A-Za-z0-9-]+$' '^_taskto-ci-[A-Za-z0-9-]+$' '^taskto-ci-[A-Za-z0-9.-]+$' '^taskto-ci-[A-Za-z0-9.-]+$' '^taskto-ci-[A-Za-z0-9.-]+$' '^taskto-ci-[A-Za-z0-9.-]+$')
job_pattern='^taskto-ci-[A-Za-z0-9.-]+$'
session_domain="gui/$(id -u)"

production_label=ai.taskto.node
production_account=_taskto-node
production_files=("$fs_root/Library/LaunchDaemons/$production_label.plist" "$fs_root/Library/Logs/taskto-node.log" "$fs_root/etc/newsyslog.d/$production_label.conf" "$fs_root/Library/Application Support/taskto/node" "$fs_root/Library/Application Support/taskto/node-gate.noindex" "$fs_root/private/var/run/taskto-node" "$fs_root/private/var/run/taskto-gate")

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
  if ! listing=$("$dscl_tool" . -list "/$kind"); then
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
  if ! listing=$("$as_root" launchctl print "$domain"); then
    echo "could not list the jobs of $domain" >&2
    return 2
  fi
  fields=$(awk '{ print $NF }' <<<"$listing")
  matching_lines "$job_pattern" "$fields" | sort -u
}

list_session_jobs() {
  local status=0
  "$as_root" launchctl print "$session_domain" >/dev/null 2>&1 || status=$?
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
      if ! "$as_root" launchctl bootout "$domain/$name"; then
        fail "could not boot out $domain/$name"
      fi
    done <<<"$names"
  done
}

loaded_job() {
  local target=$1 status=0
  "$as_root" launchctl print "$target" >/dev/null 2>&1 || status=$?
  case "$status" in
    0) return 0 ;;
    112 | 113) return 1 ;;
    *)
      echo "could not tell whether $target is loaded: launchctl exited with status $status" >&2
      return 2
      ;;
  esac
}

production_jobs() {
  local target status
  for target in "system/$production_label" "$session_domain/$production_label.session"; do
    status=0
    loaded_job "$target" || status=$?
    case "$status" in
      0) echo "$target" ;;
      1) ;;
      *) return 2 ;;
    esac
  done
}

production_account_present() {
  local listing status=0
  if ! listing=$("$dscl_tool" . -list /Users); then
    echo "could not list /Users" >&2
    return 2
  fi
  grep -q -x -- "$production_account" <<<"$listing" || status=$?
  [ "$status" -le 1 ] || return 2
  return "$status"
}

remove_production() {
  local target path status kind
  for target in "system/$production_label" "$session_domain/$production_label.session"; do
    status=0
    loaded_job "$target" || status=$?
    case "$status" in
      0) "$as_root" launchctl bootout "$target" || fail "could not boot out $target" ;;
      1) ;;
      *) fail "could not check $target to clean it" ;;
    esac
  done
  for path in "${production_files[@]}"; do
    if [ -e "$path" ] || [ -L "$path" ]; then
      "$as_root" rm -rf -- "$path" || fail "could not remove $path"
    fi
  done
  "$as_root" rmdir "$fs_root/Library/Application Support/taskto" 2>/dev/null || true
  status=0
  production_account_present || status=$?
  case "$status" in
    0)
      for kind in Users Groups; do
        "$as_root" "$dscl_tool" . -delete "/$kind/$production_account" || fail "could not delete /$kind/$production_account"
      done
      ;;
    1) ;;
    *) fail "could not check /Users to clean the node's account" ;;
  esac
}

report_production() {
  local label=$1 found=0 path jobs status=0
  jobs=$(production_jobs) || status=$?
  if [ "$status" -ne 0 ]; then
    fail "could not check the node's jobs"
  elif [ -n "$jobs" ]; then
    echo "$label as jobs:" >&2
    sed 's/^/  /' <<<"$jobs" >&2
    found=1
  fi
  for path in "${production_files[@]}"; do
    if [ -e "$path" ] || [ -L "$path" ]; then
      echo "$label: $path" >&2
      found=1
    fi
  done
  status=0
  production_account_present || status=$?
  case "$status" in
    0)
      echo "$label: the account $production_account" >&2
      found=1
      ;;
    1) ;;
    *) fail "could not check /Users for the node's account" ;;
  esac
  if [ "$found" -ne 0 ]; then
    failures=1
  fi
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
      if ! "$as_root" "$dscl_tool" . -delete "/$kind/$name"; then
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
      if [ "$root" = "$fs_root/Library" ] && [ "$name" = "$sudoers_backup_name" ]; then
        echo "keeping $root/$name: it holds the runner's sudoers rules until macos-without-sudo.sh --restore puts them back" >&2
        continue
      fi
      if ! "$as_root" rm -rf -- "$root/$name"; then
        fail "could not remove $root/$name"
      fi
    done <<<"$names"
  done
}

claim_install() {
  report_production "already on this runner, so the job will not install over it"
  if [ "$failures" -ne 0 ]; then
    echo "refusing to claim the node's production names: something of the node is already here or could not be checked" >&2
    return 0
  fi
  if "$as_root" test -e "$claim"; then
    fail "$claim is already there: another run of this job claimed these names"
    return 0
  fi
  if ! printf '%s\n' "$claim_owner" | "$as_root" tee "$claim" >/dev/null; then
    fail "could not write the claim at $claim"
  fi
}

release_claim() {
  if [ "$failures" -eq 0 ]; then
    "$as_root" rm -f -- "$claim" || fail "could not remove the claim at $claim"
  fi
}

claimed() {
  "$as_root" test -f "$claim" && [ "$("$as_root" cat "$claim")" = "$claim_owner" ]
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
check-install)
  report_leftovers "left by the tests"
  report_production "left by the install"
  ;;
claim-install)
  claim_install
  ;;
clean-install)
  if claimed; then
    remove_production
  else
    echo "no claim at $claim: the node's production names are not this job's, so they are left alone" >&2
  fi
  remove_jobs
  remove_records
  remove_directories
  report_leftovers "still there after the cleanup"
  if claimed; then
    report_production "still there after the cleanup"
    release_claim
  fi
  ;;
*)
  echo "usage: $0 check|clean|check-install|claim-install|clean-install" >&2
  exit 64
  ;;
esac

exit "$failures"
