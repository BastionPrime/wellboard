#!/bin/sh
set -eu
work=${1:?expected a fresh build directory}
[ -d "$work" ] && [ ! -e "$work/easytier" ] || exit 1
module=github.com/easytier/easytier/easytier-go
src=$(go list -mod=readonly -f '{{.Dir}}' "$module")
cp go.mod "$work/compact.mod"
cp go.sum "$work/compact.sum"
cp -R "$src" "$work/easytier"
artifact=$work/easytier/internal/artifact
chmod -R u+w "$work/easytier"
rm -f "$artifact/embed.go"
cp tools/packwasm/embed.go.in "$artifact/embed.go"
host_os=$(go env GOHOSTOS)
host_arch=$(go env GOHOSTARCH)
GOOS=$host_os GOARCH=$host_arch go run -mod=readonly ./tools/packwasm "$artifact"
go mod edit -modfile="$work/compact.mod" -replace="$module=$work/easytier"
GOOS=$host_os GOARCH=$host_arch go test -mod=readonly -modfile="$work/compact.mod" -count=1 "$module/internal/artifact"
