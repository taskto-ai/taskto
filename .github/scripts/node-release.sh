#!/usr/bin/env bash
# Builds the node's release assets (docs/releasing.md#the-nodes-assets): one `taskto` per target
# built without cgo, packed into archives with SHA256SUMS, the installers and, when the signing
# key is in NODE_RELEASE_SIGNING_KEY, the signed manifest. Writes them to the directory given and
# lists their names on standard output. It publishes nothing.
#
#   node-release.sh vMAJOR.MINOR.PATCH OUTDIR
#
# NODE_RELEASE_UNSIGNED=1 writes SHA256SUMS only and needs no key, which the tests use for a dry run.
# NODE_RELEASE_DARWIN_BINARY is the macOS program that .github/scripts/node-darwin-build.sh built and signed
# on a macOS runner, and NODE_RELEASE_DARWIN_SHA256 the SHA-256 that job verified it at. A release (no
# NODE_RELEASE_UNSIGNED) of darwin/arm64 refuses to go on without both, since codesign is the only thing that can
# give the program its hardened runtime, and then checks the bytes themselves (nodepack verify-darwin): the
# digest, a Mach-O program for Apple silicon, a code signature whose page hashes match, the hardened runtime,
# the node's identifier, no get-task-allow and none of the CI build's marks.
# NODE_RELEASE_TARGETS (space separated os/arch, all five by default) narrows the build, which
# the tests use to make a dry run on one target.
#
# NODE_RELEASE_PACKAGE (a Go package, ./cmd/taskto by default) is what each target is built from,
# which the tests set to a stub so a dry run does not compile the whole server from cold.
set -euo pipefail

version=${1:?the version}
out=${2:?the output directory}
package=${NODE_RELEASE_PACKAGE:-./cmd/taskto}
targets=${NODE_RELEASE_TARGETS:-"linux/amd64 linux/arm64 darwin/arm64 windows/amd64 windows/arm64"}
bins=$(mktemp -d)
trap 'rm -rf "$bins"' EXIT

for target in $targets; do
	goos=${target%/*}
	goarch=${target#*/}
	name=taskto
	[ "$goos" = windows ] && name=taskto.exe
	mkdir -p "$bins/${goos}_${goarch}"
	if [ "$target" = darwin/arm64 ] && [ "${NODE_RELEASE_UNSIGNED:-}" != 1 ]; then
		darwin=${NODE_RELEASE_DARWIN_BINARY:-}
		if [ -z "$darwin" ] || [ ! -f "$darwin" ] || [ -L "$darwin" ]; then
			echo "node-release: darwin/arm64 needs the program node-darwin-build.sh signed (NODE_RELEASE_DARWIN_BINARY)" >&2
			exit 1
		fi
		go run ./.github/scripts/nodepack verify-darwin -file "$darwin" -sha256 "${NODE_RELEASE_DARWIN_SHA256:-}"
		install -m 755 "$darwin" "$bins/${goos}_${goarch}/$name"
		continue
	fi
	CGO_ENABLED=0 GOOS=$goos GOARCH=$goarch go build -trimpath -tags nospeechlib \
		-ldflags "-s -w -X main.version=$version" -o "$bins/${goos}_${goarch}/$name" "$package"
done

unsigned=
[ "${NODE_RELEASE_UNSIGNED:-}" = 1 ] && unsigned=-unsigned
# shellcheck disable=SC2086 # the flag is one word, or none
go run ./.github/scripts/nodepack build -version "$version" -bin "$bins" -scripts deploy -out "$out" \
	-key-env NODE_RELEASE_SIGNING_KEY -targets "$(echo "$targets" | tr ' ' ',')" $unsigned
