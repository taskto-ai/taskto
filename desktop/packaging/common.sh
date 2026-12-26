# Sourced by the build scripts, from the repository's root: what every package shares.
# shellcheck shell=bash

fail() {
	echo "desktop packaging: $*" >&2
	exit 1
}

version=${1:?the version}
out=${2:?the output directory}
[[ $version =~ ^0\.0\.0-preview\.([1-9][0-9]{0,4})\.g([0-9a-f]{12})$ ]] || fail "$version is not a preview version (version.sh makes one)"
export run=${BASH_REMATCH[1]}
[ "$(git rev-parse --short=12 HEAD)" = "${BASH_REMATCH[2]}" ] || fail "$version names another commit than the one checked out"
mkdir -p "$out"
out=$(cd "$out" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

packaging=desktop/packaging
bash "$packaging/panel.sh"

build_app() {
	(cd desktop && go build -trimpath -tags "production${3:+,$3}" -ldflags "-s -w -X main.version=$version ${2:-}" -o "$1" .)
	bash "$packaging/panel.sh" "$1"
}

build_node() {
	CGO_ENABLED=0 go build -trimpath -tags nospeechlib -ldflags "-s -w -X main.version=$version" -o "$1" ./cmd/taskto
}

download() {
	curl -fsSL --retry 3 -o "$3" "$1"
	echo "$2  $3" | if command -v sha256sum >/dev/null; then sha256sum -c - >/dev/null; else shasum -a 256 -c - >/dev/null; fi ||
		fail "$1 is not the file that was pinned"
}
