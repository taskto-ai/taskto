#!/usr/bin/env bash
# Checks the signatures of a taskto.app, from the repository's root: the app's identifier, which must
# never change, its hardened runtime and microphone, and the node inside with the release's own reader.
#
#   macos-signature.sh PATH/taskto.app
set -euo pipefail

bundle=${1:?the app}
fail() { echo "macos-signature: $*" >&2; exit 1; }

codesign --verify --strict --deep "$bundle" || fail "the app's signature is not valid"
details=$(codesign -d --verbose=4 "$bundle" 2>&1)
grep -qx 'Identifier=ai.taskto.desktop' <<<"$details" || fail "the app's identifier changed"
grep -Eq '^CodeDirectory .*flags=0x[0-9a-f]+\([^)]*\bruntime\b' <<<"$details" || fail "the app lacks the hardened runtime"
entitlements=$(codesign -d --entitlements - --xml "$bundle" 2>/dev/null | plutil -convert json -o - -)
[ "$entitlements" = '{"com.apple.security.device.audio-input":true}' ] || fail "the app's entitlements are $entitlements"

node=$bundle/Contents/MacOS/taskto
codesign --verify --strict "$node" || fail "the node's signature is not valid"
go run ./.github/scripts/nodepack verify-darwin -file "$node" -sha256 "$(shasum -a 256 "$node" | cut -d' ' -f1)"
