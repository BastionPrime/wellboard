#!/bin/sh
set -eu
cd "$(dirname "$0")"
. ../scripts/targets.sh
arch=${1:-aarch64_cortex-a53}
target "$arch"
version=$(cat ../VERSION)
mkdir -p ../.build
work=../.build/packwasm-$arch
mkdir -m 700 "$work"
trap 'rm -rf "$work"' EXIT
sh tools/packwasm/prepare.sh "$work"
go build -mod=readonly -modfile="$work/compact.mod" -trimpath -tags with_gvisor \
    -ldflags "-s -w -X main.version=$version -X github.com/metacubex/mihomo/constant.Version=$version" \
    -o "../.build/wellboard-core-$arch" .
