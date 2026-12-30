#!/bin/sh
# Run only in the isolated packaging container with disposable tmpfs and no network.
set -eu
[ "$(id -u)" = 65534 ]
[ "$(stat -f -c %T /tmp)" = tmpfs ]
[ "$(stat -c %a /tmp)" = 700 ]
case "$1" in
    installed|conflict|interrupted|stopping|stopped-both) ;;
    held-before|held-return|released) [ "${WB_TEST_APK_HOLDS:-}" = 1 ] || exit 2 ;;
    *) exit 2 ;;
esac
cd /tmp
umask 022
mkdir -m 700 root kit
cp /kit/*.apk /packages.adb kit/
# The swap runners extract the two unindented mkpkg commands verbatim.
/sbin/apk mkpkg -I name:test-only-platform -I version:1.0-r0 -I arch:aarch64_cortex-a53 -I 'provides:ca-bundle curl firewall4 ip-full kmod-inet-diag kmod-nft-socket kmod-nft-tproxy kmod-tun libc librt jq yq luci-base kmod-nft-nat nftables-json rpcd uhttpd-mod-ubus ucode ucode-mod-uci' -o platform.apk
/sbin/apk mkpkg -I name:kmod-dummy -I version:6.12.112-r1 -I arch:aarch64_cortex-a53 -o dummy.apk
op(){ owapk --root /tmp/root --root-tmpfs=no --arch aarch64_cortex-a53 --no-network --repositories-file /dev/null --allow-untrusted --no-scripts --no-commit-hooks --no-logfile "$@"; }
if [ "${WB_TEST_APK_HOLDS:-}" = 1 ]; then
    /sbin/apk mkpkg -I name:test-only-platform -I version:1.0-r0 -I arch:aarch64_cortex-a53 -I 'provides:ca-bundle firewall4 ip-full kmod-inet-diag kmod-nft-tproxy kmod-tun libc librt jq luci-base kmod-nft-nat nftables-json rpcd uhttpd-mod-ubus ucode ucode-mod-uci' -o platform-holds.apk
    /sbin/apk mkpkg -I name:curl -I version:1.0-r0 -I arch:aarch64_cortex-a53 -o curl.apk
    /sbin/apk mkpkg -I name:yq -I version:1.0-r0 -I arch:aarch64_cortex-a53 -o yq.apk
    /sbin/apk mkpkg -I name:kmod-nft-socket -I version:6.12.112-r1 -I arch:aarch64_cortex-a53 -I depends:kmod-nf-socket -o kmod-nft-socket.apk
    /sbin/apk mkpkg -I name:kmod-nf-socket -I version:6.12.112-r1 -I arch:aarch64_cortex-a53 -o kmod-nf-socket.apk
    op add --usermode --initdb ./platform-holds.apk ./dummy.apk ./curl.apk ./yq.apk ./kmod-nft-socket.apk ./kmod-nf-socket.apk
else
    op add --usermode --initdb ./platform.apk ./dummy.apk
fi
op -X /tmp/kit/packages.adb add nikki luci-app-nikki luci-i18n-nikki-ru mihomo-alpha
if [ "${WB_TEST_APK_HOLDS:-}" = 1 ]; then
    op del curl yq kmod-dummy kmod-nft-socket kmod-nf-socket
    for pkg in curl yq kmod-dummy kmod-nft-socket kmod-nf-socket; do
        if ! awk -v pkg="$pkg" '
            { name = $0; sub(/^!/, "", name); sub(/[@<>=~].*$/, "", name) }
            name == pkg { exit 1 }
        ' root/etc/apk/world; then
            printf >&2 'APK holds fixture: expected no world entry for %s\n' "$pkg"
            exit 1
        fi
        if [ "$(grep -Fxc "P:$pkg" root/lib/apk/db/installed)" != 1 ]; then
            printf >&2 'APK holds fixture: expected one installed entry for %s\n' "$pkg"
            exit 1
        fi
    done
fi
mkdir -p root/bin root/usr/bin root/etc/rc.d root/etc/init.d root/etc/nikki/run root/etc/nikki/subscriptions root/etc/wellboard/templates
cp /bin/busybox root/bin/busybox
ln -s ../../bin/busybox root/usr/bin/flock
chmod 700 root/etc/wellboard
printf 'mode: rule\nrules: ["MATCH,DIRECT"]\n' >root/etc/nikki/run/config.yaml
printf 'synthetic data\n' >root/etc/nikki/subscriptions/first.yaml
printf 'distinct second subscription\nsecond line\n' >root/etc/nikki/subscriptions/second.yaml
printf '{"version":3,"sources":[]}' >root/etc/wellboard/state.json
cp root/etc/config/nikki root/etc/config/nikki.apk-new
printf "config subscription 'first'\n option name 'test'\n option url 'https://one.invalid/source'\n\nconfig subscription 'second'\n option name 'second-test'\n option url 'https://two.invalid/another-source'\n" >root/etc/config/nikki
printf "config wellboard 'main'\n option enabled '0'\n" >root/etc/config/wellboard
chmod 600 root/etc/config/nikki root/etc/config/nikki.apk-new root/etc/nikki/run/config.yaml
chmod 644 root/etc/config/wellboard root/etc/wellboard/state.json
if [ "${WB_TEST_APK_HOLDS:-}" = 1 ]; then
    mkdir -m 700 apk-before
    cp root/etc/apk/world root/lib/apk/db/installed apk-before/
fi
WB_TEST_INDEXED_CYCLE="$1" /roundtrip -test.run '^TestManualProgramReturn$/^read-only_inventory$/^indexed_cycle$' -test.v
if [ "${WB_TEST_APK_HOLDS:-}" = 1 ]; then
    cmp apk-before/world root/etc/apk/world
    cmp apk-before/installed root/lib/apk/db/installed
fi
[ "$(readlink root/usr/bin/flock)" = ../../bin/busybox ]
[ -L root/etc/rc.d/S99wellboard ]
[ -L root/etc/rc.d/K10wellboard ]
[ -f root/usr/bin/wellboard ] && [ ! -L root/usr/bin/wellboard ]
[ ! -e root/usr/bin/util-linux-flock ]
