#!/bin/sh
# Prints the machine a benchmark ran on, so a pasted result names its hardware.
# It prints the CPU model and count, memory, OS, Go version and commit, and nothing else:
# no host name, address, user or path.
set -eu

os=$(uname -s)
arch=$(uname -m)
kernel=$(uname -r)

case "$os" in
Darwin)
	cpu=$(sysctl -n machdep.cpu.brand_string 2>/dev/null || echo unknown)
	cpus=$(sysctl -n hw.ncpu 2>/dev/null || echo unknown)
	bytes=$(sysctl -n hw.memsize 2>/dev/null || echo 0)
	;;
Linux)
	cpu=$(sed -n 's/^model name[[:space:]]*:[[:space:]]*//p' /proc/cpuinfo 2>/dev/null | head -n 1)
	[ -n "$cpu" ] || cpu=$(sed -n 's/^Model[[:space:]]*:[[:space:]]*//p' /proc/cpuinfo 2>/dev/null | head -n 1)
	[ -n "$cpu" ] || cpu=$(lscpu 2>/dev/null | sed -n 's/^Model name:[[:space:]]*//p' | head -n 1)
	[ -n "$cpu" ] || cpu=unknown
	cpus=$(getconf _NPROCESSORS_ONLN 2>/dev/null || echo unknown)
	kib=$(sed -n 's/^MemTotal:[[:space:]]*\([0-9]*\) kB.*/\1/p' /proc/meminfo 2>/dev/null | head -n 1)
	bytes=$(( ${kib:-0} * 1024 ))
	;;
*)
	cpu=unknown
	cpus=unknown
	bytes=0
	;;
esac

if [ "$bytes" -gt 0 ] 2>/dev/null; then
	memory="$(( bytes / 1048576 )) MiB"
else
	memory=unknown
fi

go_version=$(go version 2>/dev/null | sed 's/^go version //' || true)
commit=$(git rev-parse --short=12 HEAD 2>/dev/null || echo unknown)
if [ "$commit" != unknown ] && [ -n "$(git status --porcelain 2>/dev/null)" ]; then
	commit="$commit+dirty"
fi

echo "hardware:"
echo "  cpu:    $cpu"
echo "  cpus:   $cpus"
echo "  memory: $memory"
echo "  os:     $os $kernel $arch"
echo "  go:     ${go_version:-unknown}"
echo "  commit: $commit"
echo
