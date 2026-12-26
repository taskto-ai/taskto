#!/usr/bin/env bash
# Builds the Windows installers for x64 and arm64 (or those ARCHES names) from the repository's root, on Windows
# (in Git's bash) with nothing but Go: the installer's compiler is downloaded and checked.
#
#   windows.sh VERSION OUTDIR
set -euo pipefail
# shellcheck source=desktop/packaging/common.sh
. desktop/packaging/common.sh

nsis_version=3.13
nsis_sha256=ba63dffc4410ee89193e1cb5a41989991bd77c61068da17e3156d136b7b0b3d8

download "https://github.com/tauri-apps/binary-releases/releases/download/nsis-$nsis_version/nsis-$nsis_version.zip" "$nsis_sha256" "$work/nsis.zip"
"$(cygpath -S)/tar.exe" -xf "$(cygpath -w "$work/nsis.zip")" -C "$(cygpath -w "$work")"

trap 'rm -rf "$work" desktop/rsrc_windows_*.syso "$packaging/windows/winres.build.json"' EXIT
sed "s/ (preview)/$preview/" "$packaging/windows/winres.json" >"$packaging/windows/winres.build.json"
go tool -modfile=desktop/packaging/tools/go.mod go-winres make --in "$packaging/windows/winres.build.json" --arch amd64,arm64 \
	--product-version "$version" --file-version "$numbers.$run" --out desktop/rsrc

export GOOS=windows
for goarch in ${ARCHES:-amd64 arm64}; do
	export GOARCH=$goarch
	arch=$goarch
	[ "$goarch" = amd64 ] && arch=x64
	files=$work/$arch
	mkdir "$files"
	build_app "$files/taskto-desktop.exe" -H=windowsgui
	build_node "$files/taskto.exe"
	cp LICENSE "$files/LICENSE.txt"
	installer=$out/taskto-desktop_${version}_windows_${arch}_setup.exe
	MSYS2_ARG_CONV_EXCL='*' "$work/nsis-$nsis_version/makensis.exe" -V2 -WX -INPUTCHARSET UTF8 "-DVERSION=$version" "-DNUMBERS=$numbers.$run" "-DPREVIEW=$preview" "-DARCH=$arch" \
		"-DFILES=$(cygpath -w "$files")" "-DOUTPUT=$(cygpath -w "$installer")" "$(cygpath -w "$packaging/windows/installer.nsi")"
done
