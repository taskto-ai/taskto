#!/usr/bin/env bash
# Updates a real package of the app from one version to the next on a throwaway runner, from a release
# source on this machine with keys made for this run, then to a broken version, which must lead back,
# then to one installed when the app is quit and one installed at the next start after it was killed.
# DIR holds the five versions' packages, built with UPDATE_TEST (packaging/common.sh). Windows
# does the same in windows.ps1.
#
#   update.sh linux DIR UPDATECHECK    (in a session with a display)
#   update.sh macos DIR UPDATECHECK
set -euo pipefail

system=${1:?linux or macos}
dir=$(cd "${2:?the directory with the packages}" && pwd)
check=${3:?the updatecheck program}
[ "${GITHUB_ACTIONS:-}" = true ] || { echo "check/update.sh: only for a CI runner" >&2; exit 1; }
[ "$(id -u)" != 0 ] || { echo "check/update.sh: never as root" >&2; exit 1; }

work=$(mktemp -d)
end_app() {
	for pid in $(pgrep -x taskto-desktop || true); do kill "$pid" || true; done
	sleep 3
}
trap end_app EXIT

if [ "$system" = linux ]; then
	mkdir "$work/apps"
	program=$work/apps/taskto.AppImage
	cp "$dir"/taskto-desktop_v0.0.1_*.AppImage "$program"
	chmod 755 "$program"
	"$check" -kind appimage -packages "$dir" -app "$program" -target "$program" -data "$HOME/.config/taskto-desktop" -node "$HOME/.local/state/taskto/node"
else
	support="$HOME/Library/Application Support"
	mkdir "$work/mount"
	hdiutil attach -quiet -nobrowse -readonly -mountpoint "$work/mount" "$dir"/taskto-desktop_v0.0.1_*.dmg
	rm -rf /Applications/taskto.app
	ditto "$work/mount/taskto.app" /Applications/taskto.app
	hdiutil detach -quiet "$work/mount" || hdiutil detach -force "$work/mount"
	"$check" -kind dmg -packages "$dir" -app /Applications/taskto.app/Contents/MacOS/taskto-desktop -target /Applications/taskto.app \
		-node-program /Applications/taskto.app/Contents/MacOS/taskto -data "$support/taskto-desktop" -node "$support/taskto/node"
	codesign --verify --strict --deep /Applications/taskto.app
	[ -z "$(find /Applications -maxdepth 1 -name '.taskto*')" ] || { echo "::error::the update left files in Applications"; exit 1; }
	end_app
	rm -rf /Applications/taskto.app
fi
