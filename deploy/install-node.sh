#!/bin/sh
# Installs the taskto node for your own account on Linux or macOS (Apple silicon), and pairs it.
# It downloads the release archive and SHA256SUMS, checks the archive's SHA-256, and only then
# runs the program's own `taskto node install` and `taskto node pair`. It never runs as root,
# never runs anything it downloaded before the check, and never fetches another script.
#
#   sh install-node.sh --server https://taskto.example.com [--code CODE] [--version vX.Y.Z]
#
# Download this script and SHA256SUMS from the release and check them before you run it:
#   grep ' install-node.sh$' SHA256SUMS | shasum -a 256 -c -
set -eu

base="${TASKTO_RELEASE_BASE:-https://github.com/taskto-ai/taskto/releases}"
server=""
code=""
version=""

fail() {
	printf 'install-node: %s\n' "$*" >&2
	exit 1
}

while [ $# -gt 0 ]; do
	case "$1" in
	--server)
		[ $# -ge 2 ] || fail "--server needs an address"
		server="$2"
		shift 2
		;;
	--code)
		[ $# -ge 2 ] || fail "--code needs a pairing code"
		code="$2"
		shift 2
		;;
	--version)
		[ $# -ge 2 ] || fail "--version needs a version"
		version="$2"
		shift 2
		;;
	*)
		fail "usage: sh install-node.sh --server <url> [--code <code>] [--version vX.Y.Z]"
		;;
	esac
done

[ -n "$server" ] || fail "--server <url> is needed"
[ "$(id -u)" -ne 0 ] || fail "run this as yourself, not as root or with sudo"
case "$base" in
https://* | file://*) ;;
*) fail "the release address must be https" ;;
esac
case "$server" in
https://*) ;;
http://localhost* | http://127.0.0.1*) ;;
*) fail "the server address must be https" ;;
esac
if [ -n "$version" ]; then
	printf '%s' "$version" | grep -Eq '^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$' || fail "the version is vMAJOR.MINOR.PATCH"
fi

case "$(uname -s)" in
Linux) os=linux ;;
Darwin) os=darwin ;;
*) fail "this installer is for Linux and macOS; on Windows use install-node.ps1" ;;
esac
case "$(uname -m)" in
x86_64 | amd64) arch=amd64 ;;
aarch64 | arm64) arch=arm64 ;;
*) fail "no release is built for this processor" ;;
esac
[ "$os" != darwin ] || [ "$arch" = arm64 ] || fail "macOS is supported on Apple silicon only"

command -v curl >/dev/null 2>&1 || fail "curl is needed"
fetch() {
	curl --fail --silent --show-error --location --proto '=https,file' --proto-redir '=https' --max-redirs 4 --output "$2" "$1"
}

if command -v sha256sum >/dev/null 2>&1; then
	hash_of() { sha256sum "$1" | cut -d ' ' -f 1; }
elif command -v shasum >/dev/null 2>&1; then
	hash_of() { shasum -a 256 "$1" | cut -d ' ' -f 1; }
else
	fail "sha256sum or shasum is needed"
fi

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT HUP INT TERM

if [ -n "$version" ]; then
	from="$base/download/$version"
else
	from="$base/latest/download"
fi
fetch "$from/SHA256SUMS" "$work/SHA256SUMS" || fail "SHA256SUMS could not be downloaded"

pattern="^[0-9a-f]{64}  taskto-node_v(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)_${os}_${arch}\\.tar\\.gz\$"
line="$(grep -E "$pattern" "$work/SHA256SUMS" || true)"
[ -n "$line" ] || fail "the release has no archive for $os/$arch"
[ "$(printf '%s\n' "$line" | wc -l | tr -d ' ')" = 1 ] || fail "the release lists more than one archive for $os/$arch"
want="${line%%  *}"
name="${line#*  }"
found="${name#taskto-node_}"
found="${found%%_*}"
[ -z "$version" ] || [ "$found" = "$version" ] || fail "the release's archive is for $found, not $version"

fetch "$base/download/$found/$name" "$work/$name" || fail "the archive could not be downloaded"
got="$(hash_of "$work/$name")"
[ "$got" = "$want" ] || fail "the archive's SHA-256 is not the one SHA256SUMS lists: nothing was installed"

[ "$(tar -tzf "$work/$name")" = "taskto" ] || fail "the archive does not hold only the program"
case "$(tar -tvzf "$work/$name")" in
-*) ;;
*) fail "the archive's program is not a regular file" ;;
esac
mkdir "$work/program"
tar -xzf "$work/$name" -C "$work/program"
program="$work/program/taskto"
{ [ -f "$program" ] && [ ! -L "$program" ]; } || fail "the extracted program is not a regular file"
chmod 700 "$program"

"$program" node install
if [ -n "$code" ]; then
	"$program" node pair --server "$server" --code "$code"
else
	"$program" node pair --server "$server"
fi
