#!/usr/bin/env bash
# Checks the desktop app's packages that a release's jobs built and handed over, and signs their
# manifest (docs/releasing.md#the-desktop-apps-assets). DIR holds the packages and SHA256SUMS, whose
# own digest came to this job as an output of the one that wrote it, not through the artifact. The key
# is in NODE_RELEASE_SIGNING_KEY. It writes desktop-SHA256SUMS, the manifest and its signature into
# DIR, removes SHA256SUMS, whose name belongs to the node's assets, and publishes nothing.
#
#   desktop-release.sh vMAJOR.MINOR.PATCH DIR SHA256_OF_SHA256SUMS
set -euo pipefail

version=${1:?the version}
dir=${2:?the directory with the packages}
want=${3:?the SHA-256 of SHA256SUMS}
fail() {
	echo "desktop-release: $*" >&2
	exit 1
}

[ "$(sha256sum <"$dir/SHA256SUMS" | cut -d' ' -f1)" = "$want" ] || fail "SHA256SUMS is not the one the packages job wrote"
(cd "$dir" && sha256sum --strict -c SHA256SUMS) || fail "a package is not the one that was built and checked"
rm "$dir/SHA256SUMS"
go run ./.github/scripts/nodepack app -version "$version" -packages "$dir" -key-env NODE_RELEASE_SIGNING_KEY
