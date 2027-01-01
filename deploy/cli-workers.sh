#!/bin/sh
# The worker image's CLIs, pinned in deploy/cli-workers.json (docs/cli-workers.md).
#
#   cli-workers.sh install <amd64|arm64> <dir>   download each CLI, check its sha256, install it in <dir>
#   cli-workers.sh bump <cli> <version>          set <cli>'s version and checksums in the manifest
#
# Needs curl, jq and sha256sum. install refuses a download whose sha256 isn't the manifest's.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
manifest="${CLI_WORKERS_MANIFEST:-$here/cli-workers.json}"

die() { echo "cli-workers: $*" >&2; exit 1; }

# fetch <name> <pin> <dir>: downloads what the pin (url, sha256, member) names, checks its
# sha256 and installs it as <dir>/<name>, in install_clis' $tmp.
fetch() {
	name=$1 pin=$2 dir=$3
	url=$(echo "$pin" | jq -r '.url // ""')
	sum=$(echo "$pin" | jq -r '.sha256 // ""')
	member=$(echo "$pin" | jq -r '.member // ""')
	[ -n "$url" ] && [ -n "$sum" ] || die "$name has no $arch build in the manifest"
	curl -fsSL --retry 3 -o "$tmp/$name.download" "$url"
	echo "$sum  $tmp/$name.download" | sha256sum -c - >/dev/null || die "$name: the download's sha256 isn't the manifest's"
	if [ -n "$member" ]; then
		tar -xzf "$tmp/$name.download" -C "$tmp" "$member"
		mv "$tmp/$member" "$tmp/$name.bin"
	else
		mv "$tmp/$name.download" "$tmp/$name.bin"
	fi
	# Root-owned and read-only to everyone else: no CLI user can write over it.
	install -m 0755 "$tmp/$name.bin" "$dir/$name"
}

install_clis() {
	arch=$1 dir=$2
	case "$arch" in amd64|arm64) ;; *) die "unknown architecture $arch" ;; esac
	mkdir -p "$dir"
	tmp=$(mktemp -d)
	trap 'rm -rf "$tmp"' EXIT
	for cli in $(jq -r '.clis | keys[]' "$manifest"); do
		echo "cli-workers: $cli $(jq -r --arg c "$cli" '.clis[$c].version' "$manifest") ($arch)" >&2
		pins=$(jq -c --arg c "$cli" --arg a "$arch" '.clis[$c].platforms[$a] // {}' "$manifest")
		fetch "$cli" "$pins" "$dir"
		# A program the CLI starts from its own directory, such as Codex's code mode host.
		for helper in $(echo "$pins" | jq -r '.helpers // {} | keys[]'); do
			fetch "$helper" "$(echo "$pins" | jq -c --arg h "$helper" '.helpers[$h]')" "$dir"
		done
	done
}

sha_of() { curl -fsSL --retry 3 "$1" | sha256sum | cut -d' ' -f1; }

bump() {
	cli=$1 version=$2
	helpers=""
	case "$cli" in
	claude)
		base="https://downloads.claude.ai/claude-code-releases/$version"
		m=$(curl -fsSL "$base/manifest.json")
		set -- \
			amd64 "$base/linux-x64/claude" "$(echo "$m" | jq -r '.platforms["linux-x64"].checksum')" "" \
			arm64 "$base/linux-arm64/claude" "$(echo "$m" | jq -r '.platforms["linux-arm64"].checksum')" ""
		;;
	codex)
		rel=$(curl -fsSL "https://api.github.com/repos/openai/codex/releases/tags/rust-v$version")
		digest() { echo "$rel" | jq -r --arg n "$1" '.assets[] | select(.name == $n) | .digest' | sed 's/^sha256://'; }
		dl="https://github.com/openai/codex/releases/download/rust-v$version"
		set -- \
			amd64 "$dl/codex-x86_64-unknown-linux-musl.tar.gz" "$(digest codex-x86_64-unknown-linux-musl.tar.gz)" codex-x86_64-unknown-linux-musl \
			arm64 "$dl/codex-aarch64-unknown-linux-musl.tar.gz" "$(digest codex-aarch64-unknown-linux-musl.tar.gz)" codex-aarch64-unknown-linux-musl
		# Codex runs its default model's tools in this program, which its own archive doesn't have.
		for pair in amd64:x86_64 arm64:aarch64; do
			asset=codex-code-mode-host-${pair##*:}-unknown-linux-musl
			helpers="$helpers${pair%%:*} codex-code-mode-host $dl/$asset.tar.gz $(digest "$asset.tar.gz") $asset
"
		done
		;;
	opencode)
		rel=$(curl -fsSL "https://api.github.com/repos/anomalyco/opencode/releases/tags/v$version")
		digest() { printf '%s' "$rel" | jq -r --arg n "$1" '.assets[] | select(.name == $n) | .digest' | sed 's/^sha256://'; }
		dl="https://github.com/anomalyco/opencode/releases/download/v$version"
		sums=$(curl -fsSL "$dl/SHA256SUMS")
		listed() { printf '%s\n' "$sums" | awk -v n="$1" '$2 == n { print $1 }'; }
		for asset in opencode-linux-x64.tar.gz opencode-linux-arm64.tar.gz; do
			[ "$(digest "$asset")" = "$(listed "$asset")" ] || die "opencode $version $asset: the release's digest and its SHA256SUMS differ"
		done
		set -- \
			amd64 "$dl/opencode-linux-x64.tar.gz" "$(digest opencode-linux-x64.tar.gz)" opencode \
			arm64 "$dl/opencode-linux-arm64.tar.gz" "$(digest opencode-linux-arm64.tar.gz)" opencode
		;;
	grok)
		dl="https://storage.googleapis.com/grok-build-public-artifacts/cli/grok-$version"
		cdn="https://x.ai/cli/grok-$version"
		# xAI publishes no checksum: this one is ours (trust on first use). It is taken from both
		# places xAI's installer downloads from, its CDN and its bucket, which must agree.
		for arch in x86_64 aarch64; do
			a=$(sha_of "$dl-linux-$arch") b=$(sha_of "$cdn-linux-$arch")
			[ "$a" = "$b" ] || die "grok $version linux-$arch: the CDN and the bucket serve different files"
		done
		set -- \
			amd64 "$dl-linux-x86_64" "$(sha_of "$dl-linux-x86_64")" "" \
			arm64 "$dl-linux-aarch64" "$(sha_of "$dl-linux-aarch64")" ""
		;;
	antigravity)
		# Google's installer reads a per-platform manifest with a sha512 and the artifact's URL
		# for the latest release only: the URLs it names carry the release's number, so a bump
		# takes them from there and refuses a manifest that isn't for the version asked.
		base="https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests"
		set --
		for pair in amd64:linux_amd64 arm64:linux_arm64; do
			arch=${pair%%:*} platform=${pair##*:}
			m=$(curl -fsSL "$base/$platform.json")
			[ "$(echo "$m" | jq -r .version)" = "$version" ] || die "antigravity: Google's latest for $platform isn't $version"
			url=$(echo "$m" | jq -r .url)
			tmp=$(mktemp)
			curl -fsSL --retry 3 -o "$tmp" "$url"
			[ "$(sha512sum "$tmp" | cut -d' ' -f1)" = "$(echo "$m" | jq -r .sha512)" ] || die "antigravity $version $arch: the download's sha512 isn't the manifest's"
			sum=$(sha256sum "$tmp" | cut -d' ' -f1)
			rm -f "$tmp"
			set -- "$@" "$arch" "$url" "$sum" antigravity
		done
		;;
	*) die "unknown CLI $cli" ;;
	esac
	out=$(jq --arg c "$cli" --arg v "$version" '.clis[$c].version = $v' "$manifest")
	while [ $# -gt 0 ]; do
		arch=$1 url=$2 sum=$3 member=$4
		shift 4
		echo "$sum" | grep -Eq '^[0-9a-f]{64}$' || die "$cli $version $arch: no sha256"
		out=$(echo "$out" | jq --arg c "$cli" --arg a "$arch" --arg u "$url" --arg s "$sum" --arg m "$member" \
			'.clis[$c].platforms[$a] = ({url: $u, sha256: $s} + (if $m == "" then {} else {member: $m} end))')
	done
	while read -r arch name url sum member; do
		[ -n "$arch" ] || continue
		echo "$sum" | grep -Eq '^[0-9a-f]{64}$' || die "$name $version $arch: no sha256"
		out=$(echo "$out" | jq --arg c "$cli" --arg a "$arch" --arg n "$name" --arg u "$url" --arg s "$sum" --arg m "$member" \
			'.clis[$c].platforms[$a].helpers[$n] = {url: $u, sha256: $s, member: $m}')
	done <<-EOF
	$helpers
	EOF
	echo "$out" > "$manifest"
	echo "cli-workers: $cli is now $version; record the drivers' fixtures again (internal/cliworker/testdata)" >&2
}

case "${1:-}" in
install) [ $# -eq 3 ] || die "usage: install <amd64|arm64> <dir>"; install_clis "$2" "$3" ;;
bump) [ $# -eq 3 ] || die "usage: bump <cli> <version>"; bump "$2" "$3" ;;
*) die "usage: install <arch> <dir> | bump <cli> <version>" ;;
esac
