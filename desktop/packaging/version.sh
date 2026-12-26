#!/usr/bin/env bash
# Prints the version to build: RELEASE_VERSION, vMAJOR.MINOR.PATCH, when the release workflow gives one,
# or else a preview's: 0.0.0-preview.<run>.g<commit>. It is below every release
# and is not vMAJOR.MINOR.PATCH, the only form the server's and the nodes' updaters take. The commit is
# the one checked out: in a pull request's run its own head, never GitHub's temporary merge commit.
#
#   version.sh RUN_NUMBER
set -euo pipefail

if [ -n "${RELEASE_VERSION:-}" ]; then
	[[ $RELEASE_VERSION =~ ^v(0|[1-9][0-9]{0,4})\.(0|[1-9][0-9]{0,4})\.(0|[1-9][0-9]{0,4})$ ]] || { echo "version: a release is vMAJOR.MINOR.PATCH" >&2; exit 1; }
	echo "$RELEASE_VERSION"
	exit 0
fi
run=${1:?the run number}
[[ $run =~ ^[1-9][0-9]{0,4}$ ]] && [ "$run" -le 65535 ] || { echo "version: the run number must be 1 to 65535" >&2; exit 1; }
echo "0.0.0-preview.$run.g$(git rev-parse --short=12 HEAD)"
