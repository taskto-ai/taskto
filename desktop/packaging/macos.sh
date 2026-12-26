#!/usr/bin/env bash
# Builds the macOS package, a .dmg with taskto.app, from the repository's root, on macOS on
# Apple silicon. Both programs are signed ad hoc with the hardened runtime: the node by the script a
# release uses, with its own identifier, and the app around it without signing the node again. The
# node is signed outside the bundle: in one with no Info.plist yet, codesign takes it for the app itself.
#
#   macos.sh VERSION OUTDIR
set -euo pipefail
# shellcheck source=desktop/packaging/common.sh
. desktop/packaging/common.sh

[ "$(uname -s)" = Darwin ] && [ "$(uname -m)" = arm64 ] || fail "this runs on macOS on Apple silicon"
export MACOSX_DEPLOYMENT_TARGET=13.0
bundle=$work/dmg/taskto.app
contents=$bundle/Contents
mkdir -p "$contents/MacOS" "$contents/Resources"

build_app "$contents/MacOS/taskto-desktop"
bash .github/scripts/node-darwin-build.sh "$version" "$work/taskto"
cp "$work/taskto" "$contents/MacOS/taskto"

sed -e "s/@VERSION@/$version/g" -e "s/@NUMBERS@/$numbers/" -e "s/@BUILD@/$build/" -e "s/@PREVIEW@/$preview/" "$packaging/macos/Info.plist" >"$contents/Info.plist"
plutil -lint "$contents/Info.plist"
cp -R "$packaging"/macos/*.lproj "$contents/Resources/"
cp LICENSE "$contents/Resources/LICENSE.txt"

mkdir "$work/taskto.iconset"
for size in 16 32 128 256; do
	sips -z $size $size web/public/icons/icon-512.png --out "$work/taskto.iconset/icon_${size}x$size.png" >/dev/null
	sips -z $((size * 2)) $((size * 2)) web/public/icons/icon-512.png --out "$work/taskto.iconset/icon_${size}x$size@2x.png" >/dev/null
done
cp web/public/icons/icon-512.png "$work/taskto.iconset/icon_512x512.png"
iconutil -c icns -o "$contents/Resources/taskto.icns" "$work/taskto.iconset"

codesign --force --options runtime --entitlements "$packaging/macos/entitlements.plist" -s - "$bundle"
bash "$packaging/check/macos-signature.sh" "$bundle"

ln -s /Applications "$work/dmg/Applications"
for attempt in 1 2 3; do
	if hdiutil create -quiet -ov -volname "taskto$preview" -srcfolder "$work/dmg" -fs HFS+ -format UDZO "$out/taskto-desktop_${version}_macos_arm64.dmg"; then
		exit 0
	fi
	echo "hdiutil failed, attempt $attempt" >&2
	sleep 5
done
fail "the disk image was not made"
