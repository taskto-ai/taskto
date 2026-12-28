#!/usr/bin/env bash
# Installs the macOS preview package on a throwaway runner, as a person does, and checks it.
#
#   macos.sh VERSION DMG WINDOWCHECK
set -euo pipefail

version=${1:?the version}
dmg=${2:?the disk image}
check=${3:?the windowcheck program}
[ "${GITHUB_ACTIONS:-}" = true ] || { echo "check/macos.sh: only for a CI runner" >&2; exit 1; }

app=/Applications/taskto.app
programs=$app/Contents/MacOS
support="$HOME/Library/Application Support"
mount=$(mktemp -d)
step() { echo "== $*"; }
fail() { echo "::error::$*"; exit 1; }
sums() { find "$support/taskto" "$support/taskto-desktop" "$HOME/Library/WebKit/ai.taskto.desktop" -name 'kept*' -type f -exec shasum -a 256 {} + | sort; }
kept() { [ "$(sums)" = "$before" ] || fail "$1 changed the pairing, the settings or the web session"; }
install_app() {
	hdiutil attach -quiet -nobrowse -readonly -mountpoint "$mount" "$dmg"
	[ "$(readlink "$mount/Applications")" = /Applications ] || fail "the disk image has no link to Applications"
	rm -rf "$app"
	ditto "$mount/taskto.app" "$app"
	hdiutil detach -quiet "$mount" || hdiutil detach -force "$mount"
}
handler() {
	osascript -l JavaScript -e 'ObjC.import("AppKit"); const app = $.NSWorkspace.sharedWorkspace.URLForApplicationToOpenURL($.NSURL.URLWithString("taskto://pair")); app.isNil() ? "" : ObjC.unwrap(app.path)'
}

step "a pairing, settings and a web session to keep"
mkdir -p "$support/taskto/node" "$support/taskto-desktop" "$HOME/Library/WebKit/ai.taskto.desktop"
echo pairing >"$support/taskto/node/kept-credential"
echo settings >"$support/taskto-desktop/kept-settings"
echo cookies >"$HOME/Library/WebKit/ai.taskto.desktop/kept-cookies"
before=$(sums)
[ "$(wc -l <<<"$before")" -eq 3 ]

step "install from the disk image"
install_app
bash desktop/packaging/check/macos-signature.sh "$app"
[ "$(plutil -extract TasktoVersion raw "$app/Contents/Info.plist")" = "$version" ] || fail "the app has another version"
plutil -extract NSMicrophoneUsageDescription raw "$app/Contents/Info.plist"
[ -s "$app/Contents/Resources/taskto.icns" ] || fail "the app has no icon"
"$check" -app "$programs/taskto-desktop" -version "$version"
[ "$("$programs/taskto" --version)" = "$version" ] || fail "the node has another version"

step "Gatekeeper refuses a downloaded copy, as the docs say"
verdict=$(spctl --assess --type execute "$app" 2>&1 || true)
echo "$verdict"
grep -q 'rejected' <<<"$verdict" || fail "Gatekeeper doesn't refuse the app: the docs are out of date"

step "the taskto window opens, and ends with the app"
cat >"$mount.point" <<'IN'
#!/usr/bin/env bash
# The pointer stays over the page's link, with no press: windowcheck wants its page's scripts to fail to follow it there.
osascript -l JavaScript -e '
ObjC.import("AppKit")
const screen = $.NSScreen.mainScreen.frame.size
for (let i = 0; i < 30; i++) {
  $.CGEventPost($.kCGHIDEventTap, $.CGEventCreateMouseEvent($(), $.kCGEventMouseMoved, { x: screen.width / 2 + i % 2, y: screen.height / 2 }, $.kCGMouseButtonLeft))
  delay(0.3)
}' &
IN
chmod 755 "$mount.point"
"$check" -app "$programs/taskto-desktop" -during "$mount.point"

step "a press on the page's own link for the app reaches the app, and one in a frame, on a redirect or taken by a script doesn't"
cat >"$mount.press" <<'IN'
#!/usr/bin/env bash
set -euo pipefail
sleep 2
osascript -l JavaScript -e '
ObjC.import("AppKit")
const screen = $.NSScreen.mainScreen.frame.size
const at = { x: screen.width / 2, y: screen.height / 2 }
for (const kind of [$.kCGEventMouseMoved, $.kCGEventLeftMouseDown, $.kCGEventLeftMouseUp]) {
  $.CGEventPost($.kCGHIDEventTap, $.CGEventCreateMouseEvent($(), kind, at, $.kCGMouseButtonLeft))
  delay(0.5)
}'
IN
chmod 755 "$mount.press"
for press in link folders frame frame_top redirect script; do "$check" -app "$programs/taskto-desktop" -stays 3s -press "$press" -during "$mount.press"; done

step "a taskto:// link starts the app, reaches it, and it stays up"
/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister -f "$app"
[ "$(handler)" = "$app" ] || fail "taskto:// opens $(handler)"
open --stderr "$mount.log" 'taskto://pair?server=https%3A%2F%2Ftaskto.invalid&code=AAAA-AAAA-AAAA-AAAA-AAAA-AAAA-AAAA-AAAA'
for _ in {1..20}; do sleep 1; pid=$(pgrep -f "^$programs/taskto-desktop") && break; done
sleep 8
grep -q 'a pairing link arrived' "$mount.log" || { cat "$mount.log"; fail "the link did not reach the app"; }
kill "$pid" || fail "the app did not stay up"
for _ in {1..15}; do kill -0 "$pid" 2>/dev/null || break; sleep 1; done
! kill -0 "$pid" 2>/dev/null || fail "the app did not end when it was told to"
kept "starting the app"

step "replace the app, whose panel shows this computer, then remove it"
install_app
"$check" -app "$programs/taskto-desktop" -panel
kept "the upgrade"
rm -rf "$app"
kept "the removal"
step "all checks passed"
