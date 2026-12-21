#!/bin/sh
set -eu
[ "$#" = 3 ] || exit 2
version=$1 arch=$2 dir=$3
case "$version$arch" in *[!A-Za-z0-9._-]*) exit 2;; esac
[ -n "$version" ] && [ -n "$arch" ] || exit 2
template=$(cd "$(dirname "$0")" && pwd)/install-apk.sh.in
rules=${template%/*}/../openwrt/files/usr/share/nftables.d/chain-pre/input/95-wellboard.nft
[ -s "$rules" ] && [ ! -L "$rules" ] || exit 1
cd "$dir"
set -- "./wellboard-core-$version-$arch.apk" "./wellboard-$version-$arch.apk" "./luci-app-wellboard-$version-$arch.apk"
for file do if [ ! -f "$file" ] || [ -L "$file" ]; then exit 1; fi; done
sums=$(sha256sum "$@")
output=install-wellboard-$version-$arch.sh
tmp=$(mktemp "./$output.XXXXXX")
trap 'rm -f "$tmp"' EXIT
awk -v v="$version" -v a="$arch" -v hashes="$sums" -v rules="$rules" '
    $0=="@INPUT_RULES@" {
        while ((getline line <rules)>0) {
            if (line~/^#/ || !length(line)) continue
            if (line !~ /^meta mark /) exit 1
            print "add rule inet fw4 input " line; count++
        }
        if (count!=2) exit 1
        next
    }
    $0=="@SUMS@" {print hashes; next}
    {gsub(/@VERSION@/,v); gsub(/@ARCH@/,a); print}' "$template" >"$tmp"
sh -n "$tmp"
chmod 755 "$tmp"
mv "$tmp" "$output"
