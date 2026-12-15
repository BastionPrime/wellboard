#!/bin/sh
# stage-openwrt.sh PACKAGE DEST BINARY [PROFILE]
set -eu
root=$(cd "$(dirname "$0")/.." && pwd)
files=$root/openwrt/files
dest=$2
mkdir -p "$dest"
case $1 in
wellboard)
    cp -R "$files/." "$dest/"
    rm "$dest/etc/init.d/wellboard-core"
    install -d -m 0700 "$dest/etc/wellboard"
    install -Dm755 "$3" "$dest/usr/bin/wellboard"
    install -Dm755 "${4:-$(dirname "$3")/profile}" "$dest/usr/libexec/wellboard/profile"
    mkdir -p "$dest/usr/libexec/rpcd"
    ln -s /usr/bin/wellboard "$dest/usr/libexec/rpcd/wellboard"
    cp -R "$root/templates" "$dest/usr/share/wellboard/"
    cp -R "$root/web/dist/." "$dest/www/wellboard/"
    sed -i '/<script type="module"/i\    <script src="./luci.js"></script>' "$dest/www/wellboard/index.html"
    ;;
wellboard-core)
    install -Dm755 "$3" "$dest/usr/bin/wellboard-core"
    install -Dm755 "$files/etc/init.d/wellboard-core" "$dest/etc/init.d/wellboard-core"
    ;;
luci-app-wellboard)
    luci=$root/packaging/openwrt/luci-app-wellboard
    cp -R "$luci/root/." "$dest/"
    mkdir -p "$dest/www"
    cp -R "$luci/htdocs/." "$dest/www/"
    ;;
*) exit 1 ;;
esac
