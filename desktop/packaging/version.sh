#!/usr/bin/env bash
# Prints the version of a preview build: 0.0.0-preview.<run>.g<commit>. It is below every release
# and is not vMAJOR.MINOR.PATCH, the only form the server's and the nodes' updaters take. The commit is
# the one checked out: in a pull request's run its own head, never GitHub's temporary merge commit.
#
#   version.sh RUN_NUMBER
set -euo pipefail

run=${1:?the run number}
[[ $run =~ ^[1-9][0-9]{0,4}$ ]] && [ "$run" -le 65535 ] || { echo "version: the run number must be 1 to 65535" >&2; exit 1; }
echo "0.0.0-preview.$run.g$(git rev-parse --short=12 HEAD)"
