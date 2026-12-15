#!/bin/sh
set -eu
cd "$(dirname "$0")"
. ../scripts/targets.sh
arch=${1:-aarch64_cortex-a53}
target "$arch"
version=$(cat ../VERSION)
mkdir -p ../.build
go build -mod=readonly -trimpath -tags with_gvisor \
    -ldflags "-s -w -X main.version=$version -X github.com/metacubex/mihomo/constant.Version=$version" \
    -o "../.build/wellboard-core-$arch" .
