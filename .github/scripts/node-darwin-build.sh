#!/usr/bin/env bash
#
# Builds the node's program for macOS (darwin/arm64) and signs it ad hoc with the hardened
# runtime, which is what the node's install and its supervisor insist on
# (docs/paired-computers-macos.md#decided-by-the-owner). The release workflow's node-darwin job
# and CI macOS's dry run of it both run this script, so what the dry run proves is what a release
# ships. Developer ID and notarization are a later change to this script alone.
#
#   node-darwin-build.sh vMAJOR.MINOR.PATCH OUTFILE
#
# It needs macOS on Apple silicon, because only `codesign` can set the runtime flag, and it
# fails unless the signature it made is valid, has the flag and has no get-task-allow.

set -euo pipefail

version=${1:?the version}
out=${2:?the output file}
identifier=ai.taskto.node

fail() {
	echo "node-darwin-build: $*" >&2
	exit 1
}

[ "$(uname -s)" = Darwin ] && [ "$(uname -m)" = arm64 ] || fail "this runs on macOS on Apple silicon"

CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -tags nospeechlib \
	-ldflags "-s -w -X main.version=$version" -o "$out" ./cmd/taskto

codesign --force --options runtime --identifier "$identifier" -s - "$out"
codesign --verify --strict "$out" || fail "the signature is not valid"

details=$(codesign -d --verbose=4 "$out" 2>&1)
grep -Eq '^CodeDirectory .*flags=0x[0-9a-f]+\([^)]*\bruntime\b[^)]*\)' <<<"$details" || fail "the signature does not carry the hardened runtime"
grep -q "^Identifier=$identifier\$" <<<"$details" || fail "the signature's identifier is not $identifier"

entitlements=$(codesign -d --entitlements :- "$out" 2>&1 || true)
if grep -q 'com.apple.security.get-task-allow' <<<"$entitlements"; then
	fail "the program is signed with get-task-allow"
fi
