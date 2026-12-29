#!/usr/bin/env bash
# Installs the Linux packages on a clean, throwaway Ubuntu 24.04 runner and checks them. It
# changes the system (packages, a sysctl, the account's own files): never run it on a real computer.
#
#   linux.sh VERSION DIR WINDOWCHECK
set -euo pipefail

version=${1:?the version}
dir=$(cd "${2:?the directory with the packages}" && pwd)
check=$(readlink -f "${3:?the windowcheck program}")
here=$(cd "$(dirname "$0")" && pwd)
[ "${GITHUB_ACTIONS:-}" = true ] || { echo "check/linux.sh: only for a CI runner" >&2; exit 1; }

deb=$(echo "$dir"/*.deb)
image=$(echo "$dir"/*.AppImage)
packaged=${version#v}
[[ $version = v* ]] || packaged=0.0.0~${version#0.0.0-}
lib=/usr/lib/taskto-desktop
id=ai.taskto.desktop
menu=$HOME/.local/share/applications
userns=kernel.apparmor_restrict_unprivileged_userns
work=$(mktemp -d)
state=("$HOME/.local/state/taskto/node" "$HOME/.config/taskto-desktop")

step() { echo "== $*"; }
fail() { echo "::error::$*"; exit 1; }
session() { timeout 150 xvfb-run -a dbus-run-session -- "$@"; }
handler() { xdg-mime query default x-scheme-handler/taskto; }
sums() { (cd "$HOME" && find "${state[@]}" -name 'kept*' -type f -exec sha256sum {} + | sort); }
loaded() { grep -q '"taskto-desktop"' <<<"$(sudo aa-status --json)"; }
install_deb() { sudo apt-get install -y -qq "$1" | tail -n 5; }
kept() { [ "$(sums)" = "$before" ] || fail "$1 changed the pairing, the settings or the web session"; }

step "a pairing, settings and a web session to keep"
mkdir -p "${state[0]}" "${state[1]}/window/data"
echo pairing >"${state[0]}/kept-credential"
echo settings >"${state[1]}/kept-settings"
echo cookies >"${state[1]}/window/data/kept-cookies"
before=$(sums)
[ "$(wc -l <<<"$before")" = 3 ]

step "the AppImage says what is missing on a system without WebKitGTK"
if grep -q libwebkit2gtk-4.1 <<<"$(ldconfig -p)"; then
	echo "skipped: this runner has WebKitGTK already"
else
	if "$image" >"$work/missing" 2>&1; then fail "the AppImage started without WebKitGTK"; fi
	grep -q 'Install WebKitGTK 4.1' "$work/missing" || { cat "$work/missing"; fail "the AppImage doesn't say what is missing"; }
fi

step "install the .deb"
install_deb "$deb" || fail "the .deb doesn't install"
[ "$(dpkg-query -W -f '${Version}' taskto-desktop)" = "$packaged" ] || fail "the package has another version"
for file in "$lib/taskto-desktop" "$lib/taskto" "/usr/share/applications/$id.desktop" "/usr/share/icons/hicolor/512x512/apps/$id.png" /etc/apparmor.d/taskto-desktop; do
	[ -f "$file" ] || fail "$file is not installed"
done
for program in bwrap xdg-dbus-proxy; do command -v "$program" >/dev/null || fail "$program did not come with the package"; done
desktop-file-validate "/usr/share/applications/$id.desktop"
comments=$(grep '^Comment' "/usr/share/applications/$id.desktop")
case $version in
v*) ! grep -q '[(@]' <<<"$comments" || fail "a release's menu entry says: $comments" ;;
*) [ "$(grep -c '(pr.*)$' <<<"$comments")" = 2 ] || fail "a preview's menu entry says: $comments" ;;
esac
"$check" -app taskto-desktop -version "$version"
[ "$("$lib/taskto" --version)" = "$version" ] || fail "the node has another version"
[ "$(handler)" = "$id.desktop" ] || fail "taskto:// opens $(handler)"

step "the window's page runs in the sandbox where the system restricts user namespaces"
sudo sysctl -w "$userns=1"
loaded || fail "the AppArmor profile is not loaded"
cat >"$work/in-sandbox" <<'IN'
#!/usr/bin/env bash
set -eu
# The pointer stays over the page's link, with no press: windowcheck wants its page's scripts to fail to follow it there.
window=$(xdotool search --onlyvisible --name '^taskto · ' | tail -n 1)
eval "$(xdotool getwindowgeometry --shell "$window")"
(for i in {1..30}; do xdotool mousemove $((X + WIDTH / 2 + i % 2)) $((Y + HEIGHT / 2)) || break; sleep 0.3; done) &
pid=$(pgrep -n -x WebKitWebProces)
[ "$(sudo readlink "/proc/$pid/ns/user")" != "$(readlink /proc/self/ns/user)" ] || { echo "the page's process is not in a sandbox" >&2; exit 1; }
! sudo test -e "/proc/$pid/root$HOME/.config/taskto-desktop/kept-settings" || { echo "the page's process sees the person's files" >&2; exit 1; }
echo "the page's process has its own user namespace and doesn't see the person's files"
IN
chmod 755 "$work/in-sandbox"
session "$check" -app taskto-desktop -during "$work/in-sandbox"

step "a press on the page's own link for the app reaches the app, and one in a frame, on a redirect or taken by a script doesn't"
cat >"$work/press" <<'IN'
#!/usr/bin/env bash
set -euo pipefail
sleep 2
window=$(xdotool search --onlyvisible --name '^taskto · ' | tail -n 1)
eval "$(xdotool getwindowgeometry --shell "$window")"
xdotool mousemove $((X + WIDTH / 2)) $((Y + HEIGHT / 2)) sleep 0.5 click 1
IN
chmod 755 "$work/press"
for press in link folders frame frame_top redirect script redirect_focused script_focused; do session "$check" -app taskto-desktop -stays 3s -press "$press" -during "$work/press"; done

step "the page gets a file that is dropped or pasted from another program, once, and none it made up"
for given in drop drop_refused paste paste_fast page_drag page_copy link_paste; do session "$check" -app taskto-desktop -files "$given" -during "$here/files.sh"; done

step "what the node starts gets no user namespace, whoever starts the node"
sudo cp -p "$lib/taskto" "$work/node"
sudo cp /usr/bin/bash "$lib/taskto"
sudo cp -p "$lib/taskto-desktop" "$work/app"
sudo cp /usr/bin/bash "$lib/taskto-desktop"
profile() { "$@" -c 'cat /proc/self/attr/current'; }
[ "$(profile "$lib/taskto")" = "taskto-desktop-node (unconfined)" ] || fail "the node runs as $(profile "$lib/taskto")"
"$lib/taskto-desktop" -c 'unshare -Ur true' || fail "the app can't use a user namespace, so this check proves nothing"
for from in "" "$lib/taskto-desktop"; do
	inner="$lib/taskto -c 'cat /proc/self/attr/current; unshare -U true'"
	if ${from:-bash} -c "$inner; exit \$?" >"$work/userns" 2>&1; then fail "a program the node starts got a user namespace (from ${from:-a shell})"; fi
	cat "$work/userns"
	grep -q '^taskto-desktop-node' "$work/userns" || fail "the node doesn't leave the app's profile"
	grep -q 'unshare failed: Permission denied' "$work/userns" || fail "the user namespace failed for another reason"
done
sudo cp -p "$work/node" "$lib/taskto"
sudo cp -p "$work/app" "$lib/taskto-desktop"

step "without the profile the window refuses to open"
sudo apparmor_parser -R /etc/apparmor.d/taskto-desktop
session "$check" -app taskto-desktop -refused >"$work/refused" 2>&1 || { cat "$work/refused"; fail "the window opened without its sandbox"; }
grep -q "sandbox for web pages doesn't start" "$work/refused" || { cat "$work/refused"; fail "the refusal is not explained"; }
sudo apparmor_parser -r /etc/apparmor.d/taskto-desktop

step "the app's panel is drawn, and the app stays up; a taskto:// link starts it"
cat >"$work/drawn" <<IN
#!/usr/bin/env bash
set -euo pipefail
sleep 2
import -window root "$work/screen.png"
colours=\$(identify -format %k "$work/screen.png")
echo "the screen with the panel has \$colours colours"
[ "\$colours" -ge 50 ] || { echo "the panel is blank" >&2; exit 1; }
IN
chmod 755 "$work/drawn"
if session "$work/drawn"; then fail "this check calls an empty screen drawn"; fi
session "$check" -app taskto-desktop -panel -during "$work/drawn"
cat >"$work/link" <<IN
#!/usr/bin/env bash
set -euo pipefail
pid=
trap '[ -z "\$pid" ] || kill "\$pid"' EXIT
gio open 'taskto://pair?server=https%3A%2F%2Ftaskto.invalid&code=AAAA-AAAA-AAAA-AAAA-AAAA-AAAA-AAAA-AAAA'
for _ in {1..15}; do sleep 1; pid=\$(pgrep -o -x taskto-desktop) && break; done
sleep 5
tr '\\0' ' ' <"/proc/\$pid/cmdline" | grep -F 'taskto://pair'
readlink "/proc/\$pid/exe" | grep -F "\$1"
IN
chmod 755 "$work/link"
session "$work/link" "$lib/" || fail "a taskto:// link doesn't start the app"
sudo sed -i 's/ %u$//' "/usr/share/applications/$id.desktop"
if session "$work/link" "$lib/" >/dev/null 2>&1; then fail "this check passes when the link is lost"; fi
sudo sed -i 's/^Exec=.*/& %u/' "/usr/share/applications/$id.desktop"
kept "starting the app"

step "upgrade the .deb"
dpkg-deb -R "$deb" "$work/next"
sed -i 's/^Version: .*/&.next/' "$work/next/DEBIAN/control"
dpkg-deb --root-owner-group --build "$work/next" "$work/next.deb" >/dev/null
install_deb "$work/next.deb" || fail "the .deb doesn't upgrade"
[[ $(dpkg-query -W -f '${Version}' taskto-desktop) = *.next ]] || fail "the upgrade did nothing"
loaded || fail "the upgrade lost the AppArmor profile"
kept "the upgrade"

step "remove and purge the .deb"
sudo apt-get remove -y -qq taskto-desktop >/dev/null
[ ! -e "$lib" ] && [ ! -e "/usr/share/applications/$id.desktop" ] || fail "the removal left files"
! loaded || fail "the removal left the AppArmor profile loaded"
[ -z "$(handler)" ] || fail "taskto:// still opens $(handler)"
sudo apt-get purge -y -qq taskto-desktop >/dev/null
[ ! -e /etc/apparmor.d/taskto-desktop ] || fail "the purge left the AppArmor profile"
kept "the removal"

step "the AppImage, on the same system without the .deb"
"$image" --appimage-version
"$check" -app "$image" -version "$version"
(cd "$work" && "$image" --appimage-extract usr/lib/taskto-desktop/taskto >/dev/null)
[ "$("$work/squashfs-root/usr/lib/taskto-desktop/taskto" --version)" = "$version" ] || fail "the AppImage's node has another version"
session "$check" -app "$image" -refused >"$work/refused" 2>&1 || { cat "$work/refused"; fail "the AppImage's window opened without its sandbox"; }
grep -q "sandbox for web pages doesn't start" "$work/refused" || { cat "$work/refused"; fail "the AppImage's refusal is not explained"; }
sudo sysctl -w "$userns=0"
session "$check" -app "$image" -during "$work/in-sandbox"
session "$check" -app "$image" -panel -during "$work/drawn"

step "the AppImage's menu entry and link, added and taken away"
"$image" --install-launcher
[ "$(handler)" = "$id.appimage.desktop" ] || fail "taskto:// opens $(handler)"
grep -qxF "Exec=\"$image\" -- %u" "$menu/$id.appimage.desktop" || fail "the menu entry starts something else"
desktop-file-validate "$menu/$id.appimage.desktop"
session "$work/link" /tmp/.mount_ || fail "a taskto:// link doesn't start the AppImage"

step "the .deb beside the AppImage: its entry is not hidden, and it opens the links"
install_deb "$deb" || fail "the .deb doesn't install beside the AppImage"
[ "$(handler)" = "$id.desktop" ] || fail "taskto:// opens $(handler)"
session "$work/link" "$lib/" || fail "a taskto:// link doesn't start the .deb's app"
printf '[Desktop Entry]\nType=Application\nName=taskto\nExec="%s" -- %%u\n' "$image" >"$menu/$id.desktop"
"$image" --install-launcher
[ ! -e "$menu/$id.desktop" ] || fail "an earlier preview's entry still hides the .deb's"
[ "$(handler)" = "$id.desktop" ] || fail "taskto:// opens $(handler)"
sed 's/^Name=.*/Name=mine/' "/usr/share/applications/$id.desktop" >"$menu/$id.desktop"
"$image" --remove-launcher
[ ! -e "$menu/$id.appimage.desktop" ] || fail "the menu entry is still there"
[ -e "$menu/$id.desktop" ] || fail "the AppImage removed an entry it didn't write"
rm "$menu/$id.desktop"
sudo apt-get purge -y -qq taskto-desktop >/dev/null
usage=$("$image" --node unpair no-such-argument 2>&1) || true
grep -F 'usage: taskto node unpair' <<<"$usage" || fail "the AppImage doesn't run the node's commands"
kept "the AppImage"
step "all checks passed"
