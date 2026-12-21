#!/bin/sh
# stage-openwrt.sh PACKAGE DEST BINARY [PROFILE]
set -eu
root=$(cd "$(dirname "$0")/.." && pwd)
files=$root/openwrt/files
dest=$2
mkdir -p "$dest"

stage_web() {
    test -d "$1" && test ! -L "$1" || exit 1
    invalid=$(find "$1" ! -type d ! -type f -print -quit)
    test -z "$invalid"
    if [ -e "$dest/www" ] || [ -L "$dest/www" ]; then
        invalid=$(find "$dest/www" ! -type d -print -quit)
        test -z "$invalid"
    fi
    install -d -m 0755 "$2"
    cp -R "$1/." "$2/"
    # uhttpd rejects private build modes even for public, hashed assets.
    find "$dest/www" -type d -exec chmod 0755 {} +
    find "$dest/www" -type f -exec chmod 0644 {} +
}

case $1 in
wellboard)
    cp -R "$files/." "$dest/"
    rm "$dest/etc/init.d/wellboard-core"
    install -d -m 0700 "$dest/etc/wellboard"
    profile=${4:-$(dirname "$3")/profile}
    install -Dm755 "$profile" "$dest/usr/libexec/wellboard/profile"
    if cmp -s "$3" "$profile"; then
        # BusyBox pidof also matches the resolved executable, not just argv[0].
        install -d -m 0755 "$dest/usr/bin"
        ln -s ../libexec/wellboard/profile "$dest/usr/bin/wellboard"
    else
        install -Dm755 "$3" "$dest/usr/bin/wellboard"
    fi
    test -x "$dest/usr/libexec/rpcd/wellboard"
    install -d -m 0755 "$dest/usr/share/wellboard/templates/providers"
    cp "$root"/templates/*.yaml "$root/templates/README.md" "$dest/usr/share/wellboard/templates/"
    cp "$root"/templates/providers/*.yaml "$dest/usr/share/wellboard/templates/providers/"
    stage_web "$root/web/dist" "$dest/www/wellboard"
    test -s "$dest/www/wellboard/wellboard.json"
    ;;
wellboard-core)
    install -Dm755 "$3" "$dest/usr/bin/wellboard-core"
    install -Dm755 "$files/etc/init.d/wellboard-core" "$dest/etc/init.d/wellboard-core"
    ;;
luci-app-wellboard)
    luci=$root/packaging/openwrt/luci-app-wellboard
    cp -R "$luci/root/." "$dest/"
    stage_web "$luci/htdocs" "$dest/www"
    test -s "$dest/www/luci-static/resources/view/wellboard/redirect.js"
    ;;
*) exit 1 ;;
esac
