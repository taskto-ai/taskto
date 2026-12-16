#!/usr/bin/env bash
# release-digest.sh: the SHA-256, in lower-case hex, of standard input. The Release workflow
# records the digest of the approved highlights (release-highlights.sh's output) in the
# release's tag, and the Images workflow checks the highlights it takes from the published
# release against it (docs/releasing.md#the-changelog).
set -euo pipefail

if command -v sha256sum >/dev/null; then
	sha256sum
else
	shasum -a 256
fi | cut -d' ' -f1
