#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
. ./scripts/targets.sh
mkdir -p .build
if [ "${1:-}" != --inside ]; then
    exec docker run --rm -v "$PWD:/app" -w /app \
        -e GOCACHE=/app/.build/gocache -e GOPATH=/app/.build/gopath \
        "${GO_IMAGE:-golang:1.23-alpine}" ./scripts/cross-compile.sh --inside "$@"
fi
shift
if [ "$#" = 0 ]; then set -- $ARCHES; fi
flags="-s -w -X main.version=$(cat VERSION)"
for arch do
    target "$arch"
    echo "==> $arch GOARCH=$GOARCH GOARM=${GOARM:-} GOMIPS=${GOMIPS:-}"
    go build -mod=readonly -trimpath -ldflags "$flags" -o ".build/wellboard-$arch" ./cmd/wellboard-v0
    go build -mod=readonly -trimpath -ldflags "$flags" -o ".build/profile-$arch" ./cmd/profile-helper
    ./core/build-wellboard.sh "$arch"
done
