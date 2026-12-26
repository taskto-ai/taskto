#!/usr/bin/env bash
# Builds the Linux packages, a .deb and an AppImage, for the machine it runs on, from the
# repository's root. It needs the headers of GTK 3 and WebKitGTK 4.1, dpkg-dev and squashfs-tools.
#
#   linux.sh VERSION OUTDIR
set -euo pipefail
# shellcheck source=desktop/packaging/common.sh
. desktop/packaging/common.sh

runtime_version=20251108
case $(uname -m) in
x86_64) arch=x64 deb=amd64 runtime=x86_64 runtime_sha256=2fca8b443c92510f1483a883f60061ad09b46b978b2631c807cd873a47ec260d ;;
aarch64) arch=arm64 deb=arm64 runtime=aarch64 runtime_sha256=00cbdfcf917cc6c0ff6d3347d59e0ca1f7f45a6df1a428a0d6d8a78664d87444 ;;
*) fail "there is no package for $(uname -m)" ;;
esac
name=taskto-desktop_${version}_linux_$arch
id=ai.taskto.desktop

build_app "$work/taskto-desktop" "" gtk3
build_node "$work/taskto"

sed -e "s/@PREVIEW@/$preview/" -e "s/@PREVIEW_PT@/${preview:+ (prévia)}/" "$packaging/linux/$id.desktop" >"$work/$id.desktop"

install_files() {
	install -D -m 755 "$work/taskto-desktop" "$1/usr/lib/taskto-desktop/taskto-desktop"
	install -D -m 755 "$work/taskto" "$1/usr/lib/taskto-desktop/taskto"
	install -D -m 644 "$work/$id.desktop" "$1/usr/share/applications/$id.desktop"
	for size in 192 512; do
		install -D -m 644 "web/public/icons/icon-$size.png" "$1/usr/share/icons/hicolor/${size}x$size/apps/$id.png"
	done
	install -D -m 644 LICENSE "$1/usr/share/doc/taskto-desktop/copyright"
}

deb_version=$numbers
[ -z "$preview" ] || deb_version=0.0.0~${version#0.0.0-}
root=$work/deb
install_files "$root"
mkdir -p "$root/usr/bin" "$root/DEBIAN" "$work/shlibs/debian"
ln -s ../lib/taskto-desktop/taskto-desktop "$root/usr/bin/taskto-desktop"
install -D -m 644 "$packaging/linux/apparmor" "$root/etc/apparmor.d/taskto-desktop"
echo /etc/apparmor.d/taskto-desktop >"$root/DEBIAN/conffiles"
install -m 755 "$packaging/linux/postinst" "$packaging/linux/prerm" "$root/DEBIAN/"
printf 'Source: taskto-desktop\n\nPackage: taskto-desktop\nArchitecture: any\n' >"$work/shlibs/debian/control"
libraries=$(cd "$work/shlibs" && dpkg-shlibdeps -O "$work/taskto-desktop" | sed -n 's/^shlibs:Depends=//p')
grep -q libwebkit2gtk-4.1-0 <<<"$libraries" || fail "the app doesn't link WebKitGTK 4.1: $libraries"
sed -e "s/@VERSION@/$deb_version/" -e "s/@PREVIEW@/$preview/" -e "s/@ARCH@/$deb/" -e "s/@SIZE@/$(du -sk "$root/usr" | cut -f1)/" -e "s/@LIBRARIES@/$libraries/" \
	"$packaging/linux/control" >"$root/DEBIAN/control"
dpkg-deb --root-owner-group --build "$root" "$out/$name.deb"

app=$work/appimage
install_files "$app"
install -m 755 "$packaging/linux/AppRun" "$app/AppRun"
cp "$work/$id.desktop" "$app/$id.desktop"
cp web/public/icons/icon-512.png "$app/$id.png"
ln -s "$id.png" "$app/.DirIcon"
download "https://github.com/AppImage/type2-runtime/releases/download/$runtime_version/runtime-$runtime" "$runtime_sha256" "$work/runtime"
mksquashfs "$app" "$work/app.squashfs" -root-owned -noappend -no-progress -quiet -comp zstd
cat "$work/runtime" "$work/app.squashfs" >"$out/$name.AppImage"
chmod 755 "$out/$name.AppImage"
