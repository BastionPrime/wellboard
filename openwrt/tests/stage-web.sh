#!/bin/sh
set -eu
root=$(cd "$(dirname "$0")/../.." && pwd)
umask 077
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
cd "$tmp"
mkdir -p scripts bin openwrt/files/www/wellboard openwrt/files/etc/init.d openwrt/files/usr/libexec/rpcd \
    templates/providers web/dist/assets packaging/openwrt/luci-app-wellboard/root \
    packaging/openwrt/luci-app-wellboard/htdocs/luci-static/resources/view/wellboard
cp "$root/scripts/stage-openwrt.sh" scripts/
stage=./scripts/stage-openwrt.sh
luci=packaging/openwrt/luci-app-wellboard
: >openwrt/files/etc/init.d/wellboard-core
: >openwrt/files/usr/libexec/rpcd/wellboard
chmod 0700 openwrt/files/usr/libexec/rpcd/wellboard
: >templates/basic.yaml
: >templates/README.md
: >templates/providers/basic.yaml
: >profile
printf '{}\n' >web/dist/wellboard.json
printf '/* fixture */\n' >web/dist/assets/app.js
printf '/* fixture */\n' >"$luci/htdocs/luci-static/resources/view/wellboard/redirect.js"

REAL_FIND=$(command -v find)
export REAL_FIND
cat >bin/find <<'FIND'
#!/bin/sh
if [ ! -e "$FIND_FAILED" ]; then
    : >"$FIND_FAILED"
    exit 1
fi
exec "$REAL_FIND" "$@"
FIND
chmod 0700 bin/find

failed=0
fail() { printf 'FAIL: %s\n' "$*" >&2; failed=1; }
mode() {
    actual=$(stat -c '%a' "$2") || actual=missing
    [ "$actual" = "$1" ] || fail "$2: expected mode $1, got $actual"
}
case_modes() {
    package=$1 dest=$2
    if ! "$stage" "$package" "$dest" ./profile ./profile; then
        fail "$package: regular staging failed"
        return
    fi
    mode 755 "$dest/www"
    case $package in
        wellboard)
            mode 700 "$dest/etc/wellboard"
            mode 755 "$dest/www/wellboard"
            mode 755 "$dest/www/wellboard/assets"
            mode 644 "$dest/www/wellboard/wellboard.json"
            mode 644 "$dest/www/wellboard/assets/app.js"
            ;;
        luci-app-wellboard)
            for dir in luci-static luci-static/resources luci-static/resources/view luci-static/resources/view/wellboard; do
                mode 755 "$dest/www/$dir"
            done
            mode 644 "$dest/www/luci-static/resources/view/wellboard/redirect.js"
            ;;
    esac
}

for package in wellboard luci-app-wellboard; do
    case_modes "$package" "$tmp/ok-$package"
    case $package in
        wellboard) static=web/dist/assets; target=app.js ;;
        luci-app-wellboard) static=$luci/htdocs/luci-static/resources/view/wellboard; target=redirect.js ;;
    esac
    ln -s "$target" "$static/linked.js"
    if "$stage" "$package" "$tmp/link-$package" ./profile ./profile >link.out 2>&1; then
        fail "$package: accepted symlink in static files"
    fi
    rm "$static/linked.js"

    if PATH="$tmp/bin:$PATH" FIND_FAILED="$tmp/find-$package" \
        "$stage" "$package" "$tmp/error-$package" ./profile ./profile >find.out 2>&1; then
        if [ -e "$tmp/find-$package" ]; then
            fail "$package: ignored find failure without output"
        else
            fail "$package: did not invoke find to check static files"
        fi
    elif [ ! -e "$tmp/find-$package" ]; then
        fail "$package: staging failed before the injected find failure"
    fi
done
[ "$failed" = 0 ] || exit 1
echo 'PASS: public web modes, private config, symlink rejection and fail-closed find'
