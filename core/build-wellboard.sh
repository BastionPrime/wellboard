#!/bin/sh
set -eu
cd "$(dirname "$0")"
version=${VERSION:-$(cat ../VERSION)}
mkdir -p output
CGO_ENABLED=0 GOOS=linux GOARCH=${GOARCH:-arm64} go build -mod=readonly -trimpath -tags with_gvisor -ldflags "-s -w -X github.com/metacubex/mihomo/constant.Version=$version" -o output/wellboard-core .
