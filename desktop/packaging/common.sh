# Sourced by the build scripts, from the repository's root: what every package shares.
# shellcheck shell=bash

fail() {
	echo "desktop packaging: $*" >&2
	exit 1
}

version=${1:?the version}
out=${2:?the output directory}
# What the systems' own fields take: three numbers, a fourth that tells previews apart, and the
# word shown after the app's name.
if [[ $version =~ ^0\.0\.0-preview\.([1-9][0-9]{0,4})\.g([0-9a-f]{12})$ ]]; then
	numbers=0.0.0 run=${BASH_REMATCH[1]} preview=" (preview)" build=$run
	[ "$(git rev-parse --short=12 HEAD)" = "${BASH_REMATCH[2]}" ] || fail "$version names another commit than the one checked out"
elif [[ $version =~ ^v((0|[1-9][0-9]{0,4})\.(0|[1-9][0-9]{0,4})\.(0|[1-9][0-9]{0,4}))$ ]]; then
	numbers=${BASH_REMATCH[1]} run=0 preview="" build=$numbers
else
	fail "$version is neither a preview version nor vMAJOR.MINOR.PATCH (version.sh makes one)"
fi
export numbers run preview build

# UPDATE_TEST=good or UPDATE_TEST=crash builds for the updater's own check (check/update.sh): it takes
# its updates from an address and a key in a file, which no other build does. Only v0.0.x is built
# that way, and a build that carries, or lacks, the test's mark against what was asked for is refused.
update_test=${UPDATE_TEST:-}
update_mark="taskto-desktop update test build, never released"
case $update_test in
"") ;;
good | crash) [[ $version == v0.0.* ]] || fail "only v0.0.x is built for the updater's check" ;;
*) fail "UPDATE_TEST is good or crash" ;;
esac
mkdir -p "$out"
out=$(cd "$out" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

packaging=desktop/packaging
bash "$packaging/panel.sh"

build_app() {
	(cd desktop && go build -trimpath -tags "production${3:+,$3}${update_test:+,updatetest}" \
		-ldflags "-s -w -X main.version=$version ${2:-}${update_test:+ -X main.testFault=$update_test}" -o "$1" .)
	if grep -qaF "$update_mark" "$1"; then
		[ -n "$update_test" ] || fail "a package must never take updates from the updater's test source"
	else
		[ -z "$update_test" ] || fail "the test build doesn't hold the updater's test source"
	fi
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
