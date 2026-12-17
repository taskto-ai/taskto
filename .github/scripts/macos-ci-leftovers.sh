#!/usr/bin/env bash

ci_account_names() {
  local listing rc=0
  if ! listing=$(dscl . -list "/$1"); then
    echo "could not list /$1" >&2
    return 2
  fi
  printf '%s\n' "$listing" | grep -E '^_taskto-ci-[a-z0-9-]+$' || rc=$?
  if [ "$rc" -gt 1 ]; then
    echo "grep failed on the listing of /$1 with status $rc" >&2
    return 2
  fi
  return 0
}

ci_record_directories() {
  local listing rc=0
  if ! listing=$(ls -A /Library); then
    echo "could not list /Library" >&2
    return 2
  fi
  printf '%s\n' "$listing" | grep -E '^taskto-ci-' || rc=$?
  if [ "$rc" -gt 1 ]; then
    echo "grep failed on the listing of /Library with status $rc" >&2
    return 2
  fi
  return 0
}
