#!/bin/sh
set -eu
[ "$#" = 6 ] || { echo 'usage: rollback-apk.sh MANAGER LEGACY_DIR NIKKI_DIR CANDIDATE_DIR MIGRATION_TEST_BINARY RECOVERY_PROFILE' >&2; exit 2; }
manager=$(realpath "$1")
legacy=$(realpath "$2")
nikki=$(realpath "$3")
candidate=$(realpath "$4")
probe=$(realpath "$5")
recovery_program=$(realpath "$6")
image=node@sha256:c20202e30389495313c0525dea9595a486ff2b09dda6bdf40bf95706e2498a54
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/old" "$tmp/new"
stage_apk() {
    if [ ! -f "$1" ] || [ -L "$1" ] || [ -e "$2" ]; then exit 1; fi
    install -m 0644 "$1" "$2"
    cmp "$1" "$2"
}
for f in "$legacy"/*.apk "$nikki"/*.apk; do
    stage_apk "$f" "$tmp/old/${f##*/}"
done
for f in "$candidate"/*.apk; do
    stage_apk "$f" "$tmp/new/${f##*/}"
done
set -- --rm --network none --read-only --cap-drop=ALL --user 65534:65534 \
    --tmpfs /tmp:rw,noexec,nosuid,size=250m --tmpfs /etc/apk:rw,noexec,nosuid,mode=1777,size=2m \
    --tmpfs /etc/config:rw,noexec,nosuid,mode=1777,size=2m \
    --tmpfs /lib/apk/db:rw,noexec,nosuid,mode=1777,size=2m -v "$manager:/usr/bin/wellboard:ro" -v "$probe:/usr/bin/uci-test:ro"
for f in "$tmp"/old/*.apk; do
    set -- "$@" -v "$f:/old/${f##*/}:ro"
done
for f in "$tmp"/new/*.apk; do
    set -- "$@" -v "$f:/new/${f##*/}:ro"
done
for engine in meta alpha; do
    for variant in modified factory empty from-candidate after-off; do
    out=/dev/stdout
    if [ "$engine:$variant" = meta:modified ]; then out=$tmp/fixture.tar; fi
    docker run -i "$@" "$image" sh -se -- "$engine" "$variant" 3>&1 >"$out" 2>&3 <<'SH'
cd /tmp
variant=$2
umask 077
if [ "$1:$variant" = meta:modified ]; then
    exec 3>&1 1>&2
    mkdir fixture
fi
uci_phase() { WB_TEST_APK_ROOT=/tmp/root/etc WB_TEST_APK_PHASE="$1" uci-test -test.run '^TestUCI104PackagePhase$'; }
mkdir root kit
cp /old/wellboard-*.apk /old/luci-*.apk /old/nikki-*.apk /old/mihomo-"$1"-*.apk kit/
apk mkpkg -I name:test-only-platform -I version:1.0-r0 -I arch:aarch64_cortex-a53 -I 'provides:ca-bundle curl firewall4 ip-full kmod-inet-diag kmod-nft-socket kmod-nft-tproxy kmod-tun libc yq luci-base flock jq kmod-nft-nat nftables-json rpcd uhttpd-mod-ubus ucode ucode-mod-uci' -o platform.apk
apk mkpkg -I name:kmod-dummy -I version:1-r1 -I arch:aarch64_cortex-a53 -o dummy.apk
apk add --root /tmp/root --root-tmpfs=no --arch aarch64_cortex-a53 --arch all --no-network --repositories-file /dev/null --allow-untrusted --initdb --usermode --no-scripts ./platform.apk ./dummy.apk /tmp/kit/*.apk >/dev/null
cp root/lib/apk/db/installed /lib/apk/db/
cp root/etc/apk/arch root/etc/apk/world /etc/apk/
db=/lib/apk/db/installed
check() { wellboard migrate104-check-apks /tmp/kit; }
reject() {
    if check >out; then echo "unexpected success: $1" >&2; exit 1;fi
    grep -q "\"code\":\"$1\"" out || { cat out; exit 1; }
}
sha256sum "$db" /etc/apk/arch /etc/apk/world >before
check >out || { cat out; exit 1; }
grep -q '"packages":6' out
grep -q "\"engine\":\"mihomo-$1\"" out
cat out
for name in nikki wellboard; do
    pending=/etc/config/$name.apk-new
    printf 'local change' >"$pending"
    reject rollback_config_pending
    [ "$(cat "$pending")" = 'local change' ]
    mv "$pending" "/tmp/saved-$name"
    ln -s /tmp/nonexistent-target "$pending"
    reject rollback_config_pending
    [ -L "$pending" ]
    rm "$pending"
done
echo 'PASS: existing UCI sidecars and dangling links are preserved and block migration'
file=kit/nikki-2026.10.10-r1.apk
mv "$file" good
reject rollback_kit_invalid
ln -s ../good "$file"
reject rollback_kit_invalid
rm "$file"
cp good "$file"; printf x >>"$file"
reject rollback_kit_invalid
mv good "$file"
cp /old/mihomo-*.apk ./
cp mihomo-*.apk kit/
reject rollback_kit_invalid
rm kit/mihomo-*.apk
cp /old/mihomo-"$1"-*.apk kit/
sha256sum -c before >/dev/null
sed 's/^V:1.0.4-r1$/V:1.0.4-r2/' root/lib/apk/db/installed >"$db"
reject rollback_inventory_mismatch
cp root/lib/apk/db/installed "$db"
sed '/^kmod-dummy/d' root/etc/apk/world >/etc/apk/world
reject rollback_removal_unsafe
cp root/etc/apk/world /etc/apk/world
sed '/^p:/s/ kmod-tun / missing-kmod /' root/lib/apk/db/installed >"$db"
grep -q '^p:.* missing-kmod ' "$db"
grep -q '^D:.* kmod-tun ' "$db"
reject rollback_removal_unsafe
sed '/^p:/s/ yq$/ missing-yq/' root/lib/apk/db/installed >"$db"
grep -q '^p:.* missing-yq$' "$db"
grep -q '^D:.* yq$' "$db"
reject rollback_simulation_failed
cp root/lib/apk/db/installed "$db"
sha256sum -c before >/dev/null
(set -- /tmp/wb-apk104-*; [ ! -e "$1" ])
echo 'PASS: offline preflight, missing, symlink, modification, extra engine, version drift, orphan removal, dependency failure; database unchanged'
ap() {
    op=$1; shift
    apk "$op" --root /tmp/root --root-tmpfs=no --arch aarch64_cortex-a53 --arch all \
        --no-network --no-cache --repositories-file /dev/null --allow-untrusted --no-scripts "$@"
}
manifest() {
    awk -F: '/^C:/{c=$2} /^P:/{p=$2} /^V:/{v=$2} /^A:/{print p,v,$2,c}' root/lib/apk/db/installed | sort
}
mkdir -m 700 /tmp/candidate-kit
cp /new/*.apk /tmp/candidate-kit/
chmod 600 /tmp/candidate-kit/*
sha256sum root/lib/apk/db/installed root/etc/apk/world root/etc/apk/arch >before-upgrade.sha
uci_phase upgrade-plan
sha256sum -c before-upgrade.sha >/dev/null
if [ "$variant" = modified ];then
    cp root/lib/apk/db/installed db-before-upgrade
    sed '/^p:/s/ kmod-nft-socket / missing-socket /' db-before-upgrade >root/lib/apk/db/installed
    grep -q '^p:.* missing-socket ' root/lib/apk/db/installed
    uci_phase refuse-upgrade
    mv db-before-upgrade root/lib/apk/db/installed
    sha256sum -c before-upgrade.sha >/dev/null
fi
echo 'PASS: offline candidate add simulated before moving UCI'
manifest >original
[ "$(wc -l <original)" -eq 8 ]
cp root/etc/apk/world world.old
for n in nikki wellboard; do
    test ! -e "root/etc/config/$n.apk-new"
done
(
    cd root
    touch etc/config/network
    chmod 600 etc/config/wellboard etc/config/nikki
    if [ "$variant" = modified ] || [ "$variant" = from-candidate ] || [ "$variant" = after-off ]; then
        printf '\n# local settings\n' >>etc/config/nikki
        printf '\n# local settings\n' >>etc/config/wellboard
    fi
    mkdir -p etc/nikki/subscriptions etc/wellboard
    printf 'synthetic A' >etc/nikki/subscriptions/one
    printf 'synthetic B' >etc/nikki/subscriptions/two
    if [ "$variant" = empty ]; then
        state_check=etc/config/network
        test -z "$(ls -A etc/wellboard)"
    else
        state_check=etc/wellboard/state.json
        if [ "$variant" = after-off ]; then
            uci_phase data-fixture
        else
            printf '{"version":3}\n' >"$state_check"
        fi
    fi
    sha256sum usr/bin/wellboard etc/init.d/wellboard etc/init.d/nikki etc/config/nikki \
        etc/config/wellboard etc/nikki/subscriptions/one etc/nikki/subscriptions/two \
        "$state_check" www/luci-static/resources/view/wellboard/redirect.js >../original.sha
)
if ap add --simulate /new/*.apk >conflict 2>&1; then exit 1;fi
grep -q 'nikki' conflict
if [ -d fixture ]; then
    cp root/etc/config/nikki root/etc/config/wellboard root/etc/apk/arch root/etc/apk/world root/lib/apk/db/installed fixture/
fi
mkdir -p root/etc/rc.d
ln -s ../init.d/firewall root/etc/rc.d/S19firewall
case "$1:$variant" in
    meta:modified) services='nikki wellboard' ;;
    meta:factory) services=nikki ;;
    alpha:modified) services=wellboard ;;
    alpha:factory) services='' ;;
    *:empty) services=nikki ;;
    *:from-candidate|*:after-off) services='nikki wellboard' ;;
esac
for service in $services; do
    for priority in S99 K10; do ln -s "../init.d/$service" "root/etc/rc.d/$priority$service"; done
done
links() { for f in root/etc/rc.d/*; do printf '%s %s\n' "$f" "$(readlink "$f")"; done; }
links >original.links
if [ -d fixture ]; then
    cp root/etc/init.d/nikki fixture/init-nikki
    cp root/etc/init.d/wellboard fixture/init-wellboard
    (
        cd root
        tar -cf ../fixture/assets.tar usr/bin/wellboard lib/upgrade/keep.d/wellboard \
            usr/share/luci/menu.d/luci-app-wellboard.json usr/share/rpcd/acl.d/luci-app-wellboard.json \
            www/luci-static/resources/view/wellboard/redirect.js usr/share/wellboard/templates/README.md \
            usr/share/wellboard/templates/*.yaml usr/share/wellboard/templates/providers/*.yaml
    )
fi
defaults=root/etc/uci-defaults
mkdir defaults.before
for f in 99_wellboard 99_firewall_nikki 99_init_nikki 99_migrate_nikki luci-i18n-nikki-ru; do
    mv "$defaults/$f" defaults.before/
done
printf 'keep' >"$defaults/other"
uci_phase save
links >parked.links
test "$(wc -l <parked.links)" -eq 1
grep -q S19firewall parked.links
for n in nikki wellboard; do
    test ! -e "root/etc/config/$n"
    test -s "root/etc/.wellboard-uci104/$n"
done
uci_phase swap-refuse
sha256sum -c before-upgrade.sha >/dev/null
if [ "$variant" = modified ]; then
    cp -a root interrupted
    uci_phase swap-interrupt
    uci_phase rollback
    cmp root/etc/apk/world world.old
    (cd root && sha256sum -c ../original.sha >/dev/null)
    links >recovered.links
    cmp original.links recovered.links
    test "$PWD" = /tmp
    test -f root/lib/apk/db/installed
    test -d interrupted/etc/.wellboard-uci104
    rm -rf root
    mv interrupted root
    echo 'PASS: interrupted after removal, restored original packages before retry'
fi
uci_phase swap
echo 'PASS: protected package swap and pre-removal refusal'
sha256sum root/lib/apk/db/installed root/etc/apk/world root/etc/apk/arch root/etc/config/wellboard >candidate.sha
uci_phase candidate
uci_phase candidate-plan
page=root/www/wellboard/index.html
cp -p "$page" original-index
printf 'X' | dd of="$page" bs=1 count=1 conv=notrunc 2>/dev/null
if cmp -s original-index "$page"; then exit 1;fi
uci_phase refuse-plan
mv original-index "$page"
chmod 600 "$page"
uci_phase refuse-plan
chmod 644 "$page"
ln "$page" extra-link
uci_phase refuse-plan
rm extra-link
mv root/usr/bin/wellboard original-link
ln -s ../libexec/wellboard/foreign root/usr/bin/wellboard
uci_phase refuse-plan
rm root/usr/bin/wellboard
mv original-link root/usr/bin/wellboard
uci_phase candidate-plan
echo 'PASS: rejected changed installed bytes, mode, hard link and symlink; accepted restored disk'
sha256sum -c candidate.sha >/dev/null
cp root/lib/apk/db/installed before.candidate
awk -v RS='' -v ORS='\n\n' '
    /\nP:wellboard\n/ && /^C:Q1/ {sub(/^C:Q1./, substr($0,5,1)=="x" ? "C:Q1y" : "C:Q1x"); changed++}
    {print}
    END {if (changed!=1) exit 1}' before.candidate >root/lib/apk/db/installed
if cmp -s before.candidate root/lib/apk/db/installed; then exit 1; fi
uci_phase refuse-plan
for entry in wellboard-core index.html redirect.js; do
    awk -v entry="$entry" '$0=="R:" entry {$0="R:foreign-file"} {print}' before.candidate >root/lib/apk/db/installed
    if cmp -s before.candidate root/lib/apk/db/installed; then exit 1; fi
    uci_phase refuse-plan
done
mv before.candidate root/lib/apk/db/installed
cp root/etc/apk/world before.candidate-world
printf 'foreign-package\n' >>root/etc/apk/world
uci_phase refuse-plan
mv before.candidate-world root/etc/apk/world
mv /tmp/candidate-kit/wellboard-core-*.apk candidate-core
uci_phase refuse-plan
core=$(basename /new/wellboard-core-*.apk)
cp candidate-core "/tmp/candidate-kit/$core"
printf x >>"/tmp/candidate-kit/$core"
uci_phase refuse-plan
mv candidate-core "/tmp/candidate-kit/$core"
sha256sum -c candidate.sha >/dev/null
echo 'PASS: candidate dry run, rejected wrong identity, altered paths in all 3 records, foreign world entry and invalid APKs; database and UCI unchanged'
uci_phase refuse-rollback
uci_phase refuse-service
if [ -d fixture ]; then
    cp root/etc/config/wellboard fixture/candidate
    cp root/lib/apk/db/installed fixture/candidate-db
    cp root/etc/apk/world fixture/candidate-world
fi
test ! -e root/etc/config/wellboard.apk-new
grep -q "option enabled '0'" root/etc/config/wellboard
[ -L root/usr/bin/wellboard ] && [ -f root/usr/bin/wellboard-core ] || exit 1
manifest >during
grep -q '^wellboard-core ' during
if grep -q '^nikki ' during; then exit 1;fi
if [ "$variant" = from-candidate ] || [ "$variant" = after-off ]; then
    for shared in etc/init.d usr/bin usr/share/luci/menu.d usr/share/rpcd/acl.d lib/upgrade/keep.d www/luci-static/resources/view; do
        touch "root/$shared/.test-platform"
    done
    if [ "$variant" = after-off ]; then
        rc=root/etc/rc.d
        parked=root/etc/.wellboard-uci104/candidate-boot
        for key in S18wellboard S99wellboard-core K88wellboard-core K89wellboard; do
            ln -s "../init.d/${key#???}" "$rc/$key"
        done
        links >candidate.links
        uci_phase candidate-plan
        links >checked.links
        cmp candidate.links checked.links
        test ! -e "$parked"
        mv "$rc/K89wellboard" saved-link
        uci_phase refuse-candidate
        ln -s ../init.d/firewall "$rc/K89wellboard"
        uci_phase refuse-candidate
        test "$(readlink "$rc/K89wellboard")" = ../init.d/firewall
        rm "$rc/K89wellboard"
        mv saved-link "$rc/K89wellboard"
        links >checked.links
        cmp candidate.links checked.links
        test ! -e "$parked"
        sha256sum -c candidate.sha >/dev/null
    fi
    cp -p "$page" clean-page
    printf 'local edit' >>"$page"
    uci_phase refuse-candidate
    grep -q 'local edit' "$page"
    mv clean-page "$page"
    sha256sum -c candidate.sha >/dev/null
    mv kit/nikki-*.apk .
    uci_phase refuse-candidate
    mv nikki-*.apk kit/
    sha256sum -c candidate.sha >/dev/null
    cp -p root/etc/wellboard/state.json clean-state
    printf 'foreign' >root/etc/wellboard/state.json
    uci_phase refuse-candidate
    test "$(cat root/etc/wellboard/state.json)" = foreign
    mv clean-state root/etc/wellboard/state.json
    sha256sum -c candidate.sha >/dev/null
    if [ "$variant" = after-off ]; then
        cfg=root/etc/config/wellboard
        { printf '\n'; sed -e '/^#/d' -e '/option profile /d' -e 's/^    /\t/' "$cfg"; printf '\n'; } >committed-off
        echo 'e56d9f8856170f625582b107e1809f6608ce238fafcf162cf291dfbd8863bb8d  committed-off' | sha256sum -c - >/dev/null
        sed 's/warning/info/' committed-off >"$cfg"
        echo '77477ae0d833ff36fcdf27ad2aab8164757d700f321d344f218b59c63cdc2dd4  root/etc/config/wellboard' | sha256sum -c - >/dev/null
        sha256sum "$cfg" root/lib/apk/db/installed root/etc/apk/world >user-edit.sha
        uci_phase refuse-candidate
        sha256sum -c user-edit.sha >/dev/null
        cat committed-off >"$cfg"
        uci_phase candidate-plan
        saved=root/etc/.wellboard-uci104/candidate-disabled.uci
        printf 'existing' >"$saved"
        uci_phase refuse-candidate
        test "$(cat "$saved")" = existing
        cmp committed-off "$cfg"
        rm "$saved"
        links >checked.links
        cmp candidate.links checked.links
        test ! -e "$parked"
        awk '$2!="root/etc/config/wellboard"' candidate.sha >after-off.sha
        test "$(wc -l <after-off.sha)" = 3
        printf '%s  %s\n' 'e56d9f8856170f625582b107e1809f6608ce238fafcf162cf291dfbd8863bb8d' "$cfg" >>after-off.sha
        sha256sum -c after-off.sha >/dev/null
        uci_phase data-switch
        trial=root/etc/wellboard
        prior=root/etc/.wellboard-104/data
        test -f "$trial/.rollback104"
        test -f "$prior/extra.txt"
        cp -p "$prior/extra.txt" clean-extra
        printf 'changed' >"$prior/extra.txt"
        uci_phase refuse-candidate
        test -f "$trial/.rollback104"
        test ! -e "$parked"
        sha256sum -c after-off.sha >/dev/null
        mv clean-extra "$prior/extra.txt"
        if [ "$1" = alpha ]; then
            rc_data=0; uci_phase data-interrupt || rc_data=$?
            test "$rc_data" = 73
            test -f "$prior/.rollback104"
            test "$(cat "$trial/extra.txt")" = 'original extra'
            sha256sum -c after-off.sha >/dev/null
            mkdir -m 700 "$parked"
            mv "$rc/S18wellboard" "$rc/S99wellboard-core" "$parked/"
        fi
        uci_phase candidate-plan
        if [ "$1" = alpha ]; then test -L "$rc/K88wellboard-core"; fi
    fi
    if [ "$variant:$1" = after-off:meta ]; then
        sed "s/enabled '0'/enabled '1'/" committed-off >active-on
        echo '736fd946288e799be1d17832e9906a5996677eee356dd5cc513c707f477dfd69  active-on' | sha256sum -c - >/dev/null
        uci_phase refuse-active
        cat active-on >"$cfg"
        sha256sum "$cfg" "$trial/.rollback104" "$trial/baseline.json" "$prior/extra.txt" "$page" root/lib/apk/db/installed root/etc/apk/world >confirm.sha
        uci_phase active-check
        mv "$rc/S18wellboard" held-start
        uci_phase refuse-active
        mv held-start "$rc/S18wellboard"
        touch "$trial/.startup-pending"
        uci_phase refuse-active
        rm "$trial/.startup-pending"
        for item in "$trial/network.json" "$trial/.rollback104" "$prior/extra.txt" "$page" root/etc/apk/world root/lib/apk/db/installed; do
            cp -p "$item" clean-item
            printf 'unexpected' >>"$item"
            uci_phase refuse-active
            mv clean-item "$item"
        done
        uci_phase active-check
        links >checked.links
        cmp candidate.links checked.links
        sha256sum -c confirm.sha >/dev/null
        echo 'PASS: active candidate verified without stop or removal; rejected incomplete or changed trial'
        uci_phase refuse-plan
        uci_phase refuse-candidate
        cp -p "$page" clean-page
        printf 'unexpected' >>"$page"
        uci_phase stop-refused
        mv clean-page "$page"
        sed 's/warning/info/' active-on >"$cfg"
        uci_phase stop-refused
        for problem in fails stale running edited; do
            cat active-on >"$cfg"
            cp -p "$page" clean-page
            uci_phase "stop-$problem"
            test -f "$trial/.rollback104"
            test -f "$prior/extra.txt"
            test ! -e "$parked"
            links >checked.links
            cmp candidate.links checked.links
            case "$problem" in
                fails|stale) cmp active-on "$cfg";;
                running|edited) cmp committed-off "$cfg";;
            esac
            mv clean-page "$page"
            cat committed-off >"$cfg"
            sha256sum -c after-off.sha >/dev/null
        done
        cat active-on >"$cfg"
        uci_phase stop-success
        echo 'PASS: active candidate stop callback, rejects before stop and after failed, stale, running or edited stop'
    fi
    for pass in 1 2; do
        uci_phase from-candidate
        if [ "$variant" = after-off ]; then
            cmp committed-off "$saved"
            for key in S18wellboard S99wellboard-core K88wellboard-core K89wellboard; do
                test ! -L "$rc/$key"
                test "$(readlink "$parked/$key")" = "../init.d/${key#???}"
            done
            test "$(readlink "$rc/S19firewall")" = ../init.d/firewall
        fi
        manifest >returned
        cmp original returned
        cmp world.old root/etc/apk/world
        links >returned.links
        cmp original.links returned.links
        test ! -e root/usr/bin/wellboard-core
        test ! -L root/usr/bin/wellboard
        test -f root/usr/bin/.test-platform
        test "$(find root/etc -name '*.apk-new' | wc -l)" -eq 0
        uci_phase service-ready
    done
    (cd root && sha256sum -c ../original.sha)
    if [ "$variant" = after-off ]; then
        test -f "$prior/.rollback104"
        test -f "$prior/baseline.json"
        test "$(cat "$trial/extra.txt")" = 'original extra'
        echo "PASS: $1 switched profile preserved, legacy data restored once before package removal"
        echo 'PASS: committed off UCI retained, custom setting and collision rejected'
        echo "PASS: $1 candidate links parked, original startup restored twice, foreign links preserved"
    fi
    echo 'PASS: product removed candidate, restored five packages and settings; retry unchanged'
    exit 0
fi
ap del luci-app-wellboard wellboard wellboard-core
manifest >retained
grep '^mihomo-' original >engine.old
grep '^mihomo-' retained >engine.retained
cmp engine.old engine.retained
# The temporary APK root otherwise has no base packages owning the shared directories.
for shared in etc/init.d usr/bin usr/share/luci/menu.d usr/share/rpcd/acl.d lib/upgrade/keep.d www/luci-static/resources/view; do
    mkdir -p "root/$shared"
    chmod 755 "root/$shared"
done
ap add --simulate /tmp/kit/*.apk >plan
test "$(grep -c ' Installing ' plan)" -eq 5
sha256sum root/lib/apk/db/installed root/etc/apk/world >retained.sha
printf 'keep' >root/etc/config/nikki
uci_phase refuse-install
test "$(cat root/etc/config/nikki)" = keep
rm root/etc/config/nikki
sha256sum -c retained.sha >/dev/null
cp root/etc/apk/world before.world
printf 'other-package\n' >>root/etc/apk/world
uci_phase refuse-install
mv before.world root/etc/apk/world
sha256sum -c retained.sha >/dev/null
cp root/lib/apk/db/installed before.db
printf 'P:unrelated\nV:1-r1\nA:all\n\n' >>root/lib/apk/db/installed
uci_phase refuse-install
mv before.db root/lib/apk/db/installed
sha256sum -c retained.sha >/dev/null
printf 'local change' >"$defaults/99_wellboard"
uci_phase refuse-rollback
uci_phase refuse-install
test "$(cat "$defaults/99_wellboard")" = 'local change'
rm "$defaults/99_wellboard"
sha256sum -c retained.sha >/dev/null
chmod 777 root/usr/bin
uci_phase refuse-install
test "$(stat -c %a root/usr/bin)" = 777
sha256sum -c retained.sha >/dev/null
chmod 755 root/usr/bin
if [ "$variant" = empty ]; then
    test "$(cat root/etc/.wellboard-uci104/data.sha256)" = empty
    if [ -d root/etc/wellboard ]; then rmdir root/etc/wellboard; fi
    test ! -e root/etc/wellboard
else
    mv root/etc/wellboard data-before
    uci_phase refuse-install
    test ! -e root/etc/wellboard
    mkdir -m 700 root/etc/wellboard
    uci_phase refuse-install
    rmdir root/etc/wellboard
    ln -s /tmp/data-before root/etc/wellboard
    uci_phase refuse-install
    test -L root/etc/wellboard
    rm root/etc/wellboard
    mv data-before root/etc/wellboard
    cp root/etc/wellboard/state.json state-original
    printf 'changed' >root/etc/wellboard/state.json
    uci_phase refuse-install
    test "$(cat root/etc/wellboard/state.json)" = changed
    mv state-original root/etc/wellboard/state.json
    sha256sum -c retained.sha >/dev/null
    echo 'PASS: missing, empty replacement, linked and changed data rejected before apk add'
fi
if [ "$variant" = empty ]; then
    uci_phase rollback
    uci_phase rollback
    links >combined.links
    cmp original.links combined.links
    (cd root && sha256sum -c ../original.sha >/dev/null)
    echo 'PASS: combined rollback from retained engine restored packages, UCI and autostart twice'
else
    uci_phase install
fi
test "$(stat -c %a root/etc/wellboard)" = 700
if [ "$variant" = empty ]; then
    test -z "$(ls -A root/etc/wellboard)"
    test "$(stat -c %u root/etc/wellboard)" = "$(id -u)"
fi
acl=root/usr/share/rpcd/acl.d/luci-app-wellboard.json
test "$(stat -c %a "$acl")" = 644
mv "$acl" original-acl
ln -s /tmp/original-acl "$acl"
uci_phase refuse-install
test -L "$acl"
rm "$acl"
ln original-acl "$acl"
uci_phase refuse-install
rm "$acl"
printf 'foreign' >"$acl"
uci_phase refuse-install
test "$(cat "$acl")" = foreign
mv original-acl "$acl"
echo 'PASS: owner checks reject unsafe shared directory, symlink, hard link and modified ACL'
held=root/etc/.wellboard-uci104/defaults
for f in defaults.before/*; do
    test ! -e "$defaults/${f##*/}"
    cmp "$f" "$held/${f##*/}"
done
if [ "$variant" != empty ]; then
    mv "$held/99_firewall_nikki" "$defaults/99_firewall_nikki"
    uci_phase install
    cmp defaults.before/99_firewall_nikki "$held/99_firewall_nikki"
fi
test ! -e "$defaults/99_firewall_nikki"
test "$(cat "$defaults/other")" = keep
mv "$held/99_wellboard" known-default
printf 'tampered' >"$held/99_wellboard"
uci_phase refuse-install
test "$(cat "$held/99_wellboard")" = tampered
mv known-default "$held/99_wellboard"
uci_phase install
echo 'PASS: five first-boot scripts parked, resumed after interruption, unrelated script unchanged'
echo 'PASS: product restored 5 packages, retained engine, rejected changes, repeated without reinstall'
manifest >restored
cmp original restored
cmp world.old root/etc/apk/world
if [ -d fixture ]; then
    cp root/etc/config/nikki fixture/old-nikki
    cp root/etc/config/wellboard fixture/old-wellboard
    cp root/lib/apk/db/installed fixture/restored-db
fi
for pass in 1 2; do
    uci_phase restore
    uci_phase service-ready
    links >restored.links
    cmp original.links restored.links
    for n in wellboard nikki; do
        [ "$(stat -c %a "root/etc/config/$n")" = 600 ] || exit 1
    done
done
if [ "$variant" = empty ]; then
    test -z "$(ls -A root/etc/wellboard)"
    test "$(stat -c %a root/etc/wellboard)" = 700
    echo 'PASS: originally empty data recreated privately and still empty after repeated restore'
fi
cp root/etc/config/nikki saved-uci
printf '\n# changed after restore\n' >>root/etc/config/nikki
uci_phase refuse-service
mv saved-uci root/etc/config/nikki
ln -s ../init.d/wellboard-core root/etc/rc.d/S99wellboard-core
uci_phase refuse-service
rm root/etc/rc.d/S99wellboard-core
uci_phase service-ready
echo 'PASS: service guard rejected candidate, altered UCI and unexpected core autostart'
echo "PASS: autostart restored twice for [$services]; unrelated link preserved"
(cd root && sha256sum -c ../original.sha)
[ ! -e root/usr/bin/wellboard-core ] && [ ! -L root/usr/bin/wellboard ] || exit 1
cp root/lib/apk/db/installed "$db"
cp root/etc/apk/world root/etc/apk/arch /etc/apk/
check >restored.report
[ "$(find root/etc -name '*.apk-new' | wc -l)" -eq 0 ]
echo "PASS: $variant UCI, disabled candidate, repeated restore, package identities, world, nine files, no apk-new"
if [ -d fixture ]; then
    tar -C fixture -cf - arch world installed nikki wellboard candidate candidate-db candidate-world old-nikki old-wellboard restored-db init-nikki init-wellboard assets.tar >&3
fi
SH
    done
done

# The production CLI requires uid 0. Keep it separate from apk's unprivileged --usermode installation.
cat >"$tmp/ubus" <<'SH'
#!/bin/sh
[ ! -e /tmp/no-ubus ] || exit 1
if [ "$4" = uci ] && [ "$5" = get ] && [ "$6" = '{"config":"nikki","type":"subscription"}' ]; then
    echo '{"values":{}}'
    exit 0
fi
if [ "$6" = '{"name":"wb-migrate104"}' ]; then
    pid=$(cat /tmp/guard-pid) || exit 1
    kill -0 "$pid" || exit 1
    printf '{"wb-migrate104":{"instances":{"guard":{"running":true,"pid":%s,"command":["/etc/.wellboard-recovery104/profile","migrate104-recovery-watch"]}}}}\n' "$pid"
    exit 0
fi
if [ "$5" = delete ] && [ "$6" = '{"name":"wb-migrate104","instance":"guard"}' ]; then
    touch /tmp/guard-exited
    exit 0
fi
if [ -e /tmp/test-pid ] && [ "$6" = '{"name":"wellboard"}' ]; then
    pid=$(cat /tmp/test-pid)
    if [ -e /tmp/drift ]; then
        if [ -e /tmp/sampled ]; then pid=$((pid+1)); else touch /tmp/sampled; fi
    fi
    printf '{"wellboard":{"instances":{"wellboard":{"running":true,"pid":%s,"env":{"WELLBOARD_PORT":"8090"},"command":["/usr/bin/wellboard","--state","synthetic-test"]}}}}\n' "$pid"
    exit 0
fi
if [ -e /tmp/busy ] && [ "$6" = '{"name":"nikki"}' ]; then
    echo '{"nikki":{"instances":{"core":{"running":true}}}}'
else
    echo '{}'
fi
SH
cat >"$tmp/rc.common" <<'SH'
#!/bin/sh
[ "$1" = /etc/init.d/wb-migrate104 ] && [ "$2" = start ] || exit 1
procd_open_instance() { test "$1" = guard; }
procd_set_param() {
    if [ "$1" = command ]; then
        shift
        "$@" </dev/null >/tmp/watch.log 2>&1 &
        echo $! >/tmp/guard-pid
    fi
}
procd_close_instance() { test -s /tmp/guard-pid; }
. "$1"
start_service
SH
chmod 755 "$tmp/rc.common"
cat >"$tmp/uci" <<'SH'
#!/bin/sh
[ "$*" = '-q changes' ] || exit 1
if [ -f /tmp/fail-between ] && [ -f /etc/.wellboard-uci104/wellboard ] &&
    [ ! -e /etc/config/wellboard ] && [ -f /etc/config/nikki ] &&
    [ ! -e /etc/.wellboard-uci104/nikki ]; then
    touch /tmp/observed-between
    if [ ! -e /tmp/persistent ]; then rm /tmp/fail-between; fi
    exit 1
fi
if [ -e /tmp/pending ]; then echo 'nikki.config.enabled=1'; fi
SH
cat >"$tmp/nft" <<'SH'
#!/bin/sh
if [ "$*" = '-c -f -' ]; then
    sha256sum | grep -q '^ba1da7cb249c41900fbcefc23dfc3cbe1fdef91231566e571d609ef7281b6be8 ' || exit 1
    test ! -f /tmp/no-nft-modules
    exit $?
fi
if [ "$*" = '-j list table inet fw4' ]; then
    printf '%s' '{"nftables":[{}'
    for hook in input forward output; do
        printf ',{"chain":{"family":"inet","table":"fw4","name":"%s","type":"filter","hook":"%s","prio":0,"policy":"drop"}}' "$hook" "$hook"
    done
    echo ']}'
    exit 0
fi
[ "$*" = 'list tables' ] || exit 1
if [ ! -e /tmp/fw-absent ]; then echo 'table inet fw4'; fi
if [ -e /tmp/intercept ]; then echo 'table inet nikki'; fi
SH
cat >"$tmp/firewall" <<'SH'
#!/bin/sh
case "$1" in
    enabled|check) exit 0;;
    reload) test -f /tmp/fw-absent || exit 1; touch /tmp/fw-reload; rm /tmp/fw-absent;;
    *) exit 1;;
esac
SH
chmod 755 "$tmp/ubus" "$tmp/uci" "$tmp/nft" "$tmp/firewall"
# The preflight requires a single writable filesystem, including /etc and /usr.
modes=unsupported
if [ -n "${WB_APK305_DIR:-}" ]; then
    apkdir=$(realpath "$WB_APK305_DIR")
    (cd "$apkdir" && sha256sum -c - <<'APK305'
80f43005c3f321669bcdc0997223c9e03a31df663eb838d9937bab51bdeaa5ac  apk
87f9ae10d87fcfd05c3fe58b02879e214b6df83b06eb93c88d37e226c6af213f  libmbedcrypto.so.16
APK305
    ) >/dev/null
    modes='unsupported prepare install'
else
    echo 'SKIP: set WB_APK305_DIR to the verified OpenWrt 25.12.6 x86_64 apk and libmbedcrypto.so.16 for live upgrade tests'
fi
for mode in $modes; do
set -- --rm --network none --cap-drop=ALL --security-opt=no-new-privileges
if [ "$mode" != unsupported ]; then
    set -- "$@" --cap-add=CHOWN --cap-add=FOWNER --cap-add=DAC_OVERRIDE \
        -v "$apkdir/apk:/usr/bin/apk:ro" -v "$apkdir/libmbedcrypto.so.16:/usr/lib/libmbedcrypto.so.16:ro"
fi
docker run -i "$@" \
    --tmpfs /tmp:rw,noexec,nosuid,size=180m -v "$tmp/fixture.tar:/fixture.tar:ro" \
    -v "$tmp/old:/old:ro" -v "$tmp/new:/new:ro" -v "$recovery_program:/usr/bin/profile:ro" \
    -v "$tmp/firewall:/etc/init.d/firewall:ro" -v "$tmp/ubus:/bin/ubus:ro" \
    -v "$tmp/uci:/sbin/uci:ro" -v "$tmp/nft:/usr/sbin/nft:ro" -v "$tmp/rc.common:/etc/rc.common:ro" "$image" sh -se -- "$mode" <<'STAGE'
cd /tmp
umask 077
mkdir -p /run/lock /etc/config /etc/rc.d /etc/wellboard /usr/libexec /www kit candidate-kit
cp /new/*.apk candidate-kit/
cp /old/wellboard-*.apk /old/luci-*.apk /old/nikki-*.apk /old/mihomo-meta-*.apk kit/
for n in nikki wellboard; do
    tar -xOf /fixture.tar "$n" >"/etc/config/$n"
    tar -xOf /fixture.tar "init-$n" >"/etc/init.d/$n"
    chmod 755 "/etc/init.d/$n"
done
for f in arch world; do tar -xOf /fixture.tar "$f" >"/etc/apk/$f"; done
tar -xOf /fixture.tar installed >/lib/apk/db/installed
ln -s ../init.d/nikki /etc/rc.d/S99nikki
ln -s ../init.d/nikki /etc/rc.d/K10nikki
printf '%s\n' '{"version":3,"sources":[{"id":"a","kind":"subscription","url":"https://one.example.invalid/a"},{"id":"b","kind":"subscription","url":"https://two.example.invalid/b"}]}' >/etc/wellboard/state.json
printf '%s\n' 'synthetic-hwid-stage' "$(printf 'ab%.0s' $(seq 1 32))" >/etc/wellboard/hwid
recovery=/etc/.wellboard-recovery104
archive=$recovery/profile.wbbackup
sha256sum /etc/config/nikki /etc/config/wellboard /etc/apk/world /etc/apk/arch /lib/apk/db/installed /etc/wellboard/* >live.sha
if [ "$1" = unsupported ]; then
    if profile migrate104-recovery-preflight /tmp/kit /tmp/candidate-kit >result; then exit 1; fi
    grep -q migration_apk_unsupported result
    if profile migrate104-recovery-upgrade /tmp/kit /tmp/candidate-kit </dev/null >result; then exit 1; fi
    grep -q migration_apk_unsupported result
    sha256sum -c live.sha >/dev/null
    test ! -e "$recovery"; test ! -e /etc/.wellboard-uci104
    echo 'PASS: unsupported apk refused before preparation'
    exit 0
fi
if [ "$1" = install ]; then
    printf '%s\n' '#!/bin/sh' 'test "$1" = reload || exit 1' 'if [ -x /usr/bin/wellboard-core ]; then touch /tmp/failed-refresh; exit 1; fi' 'touch /tmp/restored-refresh' >/etc/init.d/rpcd
    chmod 755 /etc/init.d/rpcd
    mkdir -p /etc/uci-defaults
    touch /etc/uci-defaults/platform
    if printf '%s\n' 'synthetic local draft passphrase' | profile migrate104-recovery-upgrade /tmp/kit /tmp/candidate-kit >result; then exit 1; fi
    grep -q migration_failed_rolled_back result || { cat result; exit 1; }
    test -f failed-refresh; test -f restored-refresh
    test -f /etc/.wellboard-uci104/trial.restored
    test ! -e /etc/.wellboard-uci104/trial.confirmed
    test -L /etc/rc.d/S99nikki; test ! -e /usr/bin/wellboard-core
    test -s "$archive"
    sha256sum -c live.sha >/dev/null
    echo 'PASS: unified upgrade rolled back automatically after rpcd failure'
    exit 0
fi
profile migrate104-recovery-preflight /tmp/kit /tmp/candidate-kit
stage() { printf '%s\n' "$1" | profile migrate104-recovery-stage /tmp/kit /tmp/candidate-kit >result; }
if stage short; then exit 1; fi
test ! -e "$recovery"
pass='synthetic local draft passphrase'
stage "$pass" || { cat result; exit 1; }
grep -q '"subscriptions":2' result
test "$(stat -c %a "$archive")" = 600
test -s "$archive"; test -x "$recovery/profile"
sha256sum "$archive" "$recovery/receipt.json" >prepared.sha
if stage "$pass"; then exit 1; fi
grep -q 'migration_copy_retained' result
sha256sum -c prepared.sha >/dev/null
"$recovery/profile" migrate104-recovery-enable
cp "$archive" kept
printf 'X' >>"$archive"
if "$recovery/profile" migrate104-uci-save >result; then exit 1; fi
grep -q migration_archive_mismatch result
cp kept "$archive"
sha256sum -c prepared.sha >/dev/null
sha256sum -c live.sha >/dev/null
test -L /etc/rc.d/S99nikki; test ! -e /etc/.wellboard-uci104; test ! -e /tmp/guard-pid
echo 'PASS: combined preparation retained archive and blocked corruption before handoff'
STAGE
done
set -- --rm --network none --read-only --cap-drop=ALL --security-opt=no-new-privileges --user 0:0 \
    --tmpfs /tmp:rw,noexec,nosuid,size=180m -v /etc \
    --tmpfs /lib/apk/db:rw,noexec,nosuid,mode=755,size=2m --tmpfs /run:rw,noexec,nosuid,mode=755,size=1m \
    -v "$recovery_program:/usr/bin/profile:ro" -v "$manager:/usr/bin/unbound:ro" -v "$tmp/fixture.tar:/fixture.tar:ro" \
    -v "$tmp/firewall:/etc/init.d/firewall:ro" -v "$tmp/firewall:/sbin/fw4:ro" -v "$tmp/rc.common:/etc/rc.common:ro" -v "$tmp/ubus:/bin/ubus:ro" -v "$tmp/uci:/sbin/uci:ro" -v "$tmp/nft:/usr/sbin/nft:ro"
for f in "$legacy"/*.apk "$nikki"/*.apk; do
    [ -f "$f" ] && [ ! -L "$f" ] || exit 1
    set -- "$@" -v "$f:/old/${f##*/}:ro"
done
for f in "$candidate"/*.apk; do
    [ -f "$f" ] && [ ! -L "$f" ] || exit 1
    set -- "$@" -v "$f:/new/${f##*/}:ro"
done
for scenario in normal transient persistent; do
    docker run -i "$@" -v /usr/bin --tmpfs /usr/libexec:rw,noexec,nosuid,mode=755,size=20m --tmpfs /lib/upgrade:rw,noexec,nosuid,mode=755,size=1m \
        --tmpfs /usr/share:rw,noexec,nosuid,mode=755,size=2m --tmpfs /www:rw,noexec,nosuid,mode=755,size=1m \
        "$image" sh -se -- "$scenario" <<'SH'
cd /tmp
scenario=$1
umask 077
mkdir -m 755 /run/lock /run/nikki /etc/config /etc/original
cp /usr/bin/profile /etc/original/profile
chmod 700 /etc/original/profile
cli=/etc/original/profile
recovery=/etc/.wellboard-recovery104
mkdir -m 700 candidate-kit
cp /new/*.apk candidate-kit/
chmod 600 candidate-kit/*
mkdir kit
cp /old/wellboard-*.apk /old/luci-*.apk /old/nikki-*.apk /old/mihomo-meta-*.apk kit/
chmod 600 kit/*
for file in arch world installed nikki wellboard candidate candidate-db candidate-world old-nikki old-wellboard restored-db init-nikki init-wellboard; do
    tar -xOf /fixture.tar "$file" >"$file"
    test -s "$file"
done
cp world arch /etc/apk/
db=/lib/apk/db/installed
cp installed "$db"
cp nikki wellboard /etc/config/
mkdir -p /etc/init.d /etc/rc.d
mkdir -m 700 /etc/wellboard
for n in nikki wellboard; do
    cp "init-$n" "/etc/init.d/$n"
    chmod 755 "/etc/init.d/$n"
done
ln -s ../init.d/nikki /etc/rc.d/S99nikki
ln -s ../init.d/nikki /etc/rc.d/K10nikki
slot=/etc/.wellboard-uci104
same() {
    for name in nikki wellboard; do
        cmp "$name" "$1/$name"
        test "$(stat -c %a "$1/$name")" = 600
    done
}
reject() {
    expected=$1; shift
    if "$cli" "$@" >result; then echo "unexpected success: $*" >&2; exit 1; fi
    grep -Fxq "{\"error\":\"$expected\"}" result || { cat result; exit 1; }
}
ok() {
    "$cli" "$@" >result || { cat result; exit 1; }
    grep -Fxq '{"ok":true}' result
}
tick() {
    "$cli" migrate104-recovery-tick >result || { cat result; exit 1; }
    grep -Fxq "{\"trial\":\"$1\"}" result
}
reject_save() {
    reject "$1" migrate104-uci-save
    same /etc/config
    test ! -e "$slot"
}
if [ "$scenario" != normal ]; then
    tar -xOf /fixture.tar assets.tar >assets.tar
    test "$(tar -tf assets.tar | wc -l)" -eq 21
    for path in $(tar -tf assets.tar); do
        case "$path" in
            *..*|/*) exit 1 ;;
            usr/bin/wellboard|lib/upgrade/keep.d/wellboard|usr/share/wellboard/templates/*|usr/share/luci/menu.d/luci-app-wellboard.json|usr/share/rpcd/acl.d/luci-app-wellboard.json|www/luci-static/resources/view/wellboard/redirect.js) ;;
            *) exit 1 ;;
        esac
        mkdir -p "/${path%/*}"
        test ! -e "/$path"
        tar -xOf assets.tar "$path" >"/$path"
        chmod 644 "/$path"
    done
    chmod 755 /usr/bin/wellboard
    ok migrate104-recovery-prepare /tmp/kit /tmp/candidate-kit
    cli=$recovery/profile
    grep -Fq '"services":{"wellboard":false,"nikki":false}' "$recovery/receipt.json"
    rm candidate-kit/*.apk kit/*.apk
    rmdir candidate-kit kit
    ok migrate104-recovery-check
    mv "$recovery/candidate" "$recovery/candidate-away"
    reject_save rollback_candidate_invalid
    mv "$recovery/candidate-away" "$recovery/candidate"
    ok migrate104-recovery-enable
    touch no-nft-modules
    reject_save candidate_firewall_unsupported
    rm no-nft-modules
    touch fw-absent
    reject_save rollback_firewall_unavailable
    test ! -f fw-reload
    rm fw-absent
    touch fail-between
    case "$scenario" in
        transient) reject migration_failed_rolled_back migrate104-uci-save ;;
        persistent)
            touch persistent
            reject rollback_incomplete migrate104-uci-save
            cmp wellboard "$slot/wellboard"
            cmp nikki /etc/config/nikki
            test ! -e /etc/config/wellboard
            test ! -L /etc/rc.d/S99nikki
            exec 8>/run/wellboard-install.lock
            flock -n 8
            touch fw-absent no-nft-modules
            rm persistent fail-between
            mv "$recovery/candidate" "$recovery/candidate-away"
            test -f "$slot/trial.recovering"
            if "$cli" migrate104-start-allowed; then exit 1; fi
            sleep 3
            test -f "$slot/trial.recovering"
            kill -0 "$(cat guard-pid)"
            flock -u 8
            exec 8>&-
            for i in 1 2 3 4 5 6 7 8 9 10 11 12; do [ ! -f guard-exited ] || break; sleep 1; done
            test -f guard-exited || { cat watch.log; exit 1; }
            test -f "$slot/trial.restored"
            test -f fw-reload; test ! -e fw-absent
            echo 'PASS: missing fw4 blocked preflight and was repaired before restored'
            echo 'PASS: watcher waited for installation lock and completed rollback without manual tick'
            echo 'PASS: interrupted legacy rollback independent of no-longer-needed candidate files'
            ;;
    esac
    test -f observed-between
    test -f "$slot/trial.restored"
    tick restored
    same /etc/config
    for priority in S99 K10; do
        test "$(readlink "/etc/rc.d/${priority}nikki")" = ../init.d/nikki
        test ! -L "/etc/rc.d/${priority}wellboard"
    done
    cmp installed "$db"
    cmp world /etc/apk/world
    ok migrate104-recovery-rollback
    same /etc/config
    echo "PASS: CLI $scenario failure between UCI files, exact result, safe recovery and retry"
    exit 0
fi
reject_save rollback_copy_invalid
# The manager selects the profile entrypoint by its basename.
mkdir /etc/unbound
cp /usr/bin/unbound /etc/unbound/profile
cli=/etc/unbound/profile
reject candidate_firewall_unsupported migrate104-recovery-prepare /tmp/kit /tmp/candidate-kit
test ! -e "$recovery"
cli=/etc/original/profile
echo 'PASS: unbound client refused recovery preparation'
mv kit/nikki-*.apk .
reject rollback_prepare_failed migrate104-recovery-prepare /tmp/kit /tmp/candidate-kit
same /etc/config
test ! -e "$recovery"
mv nikki-*.apk kit/
reject invalid migrate104-recovery-prepare /tmp/kit
reject invalid migrate104-recovery-prepare /tmp/kit candidate-kit
for bad in missing extra symlink changed; do
    core_file=$(basename candidate-kit/wellboard-core-*.apk)
    mv "candidate-kit/$core_file" saved-core
    case "$bad" in
        extra) cp saved-core "candidate-kit/$core_file"; touch candidate-kit/extra ;;
        symlink) ln -s /tmp/saved-core "candidate-kit/$core_file" ;;
        changed) cp saved-core "candidate-kit/$core_file"; printf x >>"candidate-kit/$core_file" ;;
    esac
    reject rollback_prepare_failed migrate104-recovery-prepare /tmp/kit /tmp/candidate-kit
    same /etc/config
    test ! -e "$recovery"
    rm -f "candidate-kit/$core_file" candidate-kit/extra
    mv saved-core "candidate-kit/$core_file"
done
echo 'PASS: before publication rejected missing extra linked and changed candidate sources'
touch no-ubus
reject rollback_prepare_failed migrate104-recovery-prepare /tmp/kit /tmp/candidate-kit
rm no-ubus
test ! -e "$recovery"
node -e 'process.title="wellboard";require("fs").writeFileSync("/tmp/test-pid",String(process.pid));setInterval(()=>{},1000)' &
worker=$!
for i in 1 2 3 4 5 6 7 8 9 10; do [ ! -s test-pid ] || break; sleep .1; done
test "$(cat test-pid)" = "$worker"
test "$(pidof wellboard)" = "$worker"
touch drift
reject rollback_prepare_failed migrate104-recovery-prepare /tmp/kit /tmp/candidate-kit
test -e sampled
test ! -e "$recovery"
same /etc/config
rm drift sampled
ok migrate104-recovery-prepare /tmp/kit /tmp/candidate-kit
grep -Fq '"services":{"wellboard":true,"nikki":false}' "$recovery/receipt.json"
if grep -Eq 'synthetic-test|"pid"|"command"|WELLBOARD_PORT' "$recovery/receipt.json"; then exit 1;fi
test -L /etc/rc.d/S99nikki
test ! -L /etc/rc.d/S99wellboard
kill "$worker";wait "$worker" || true
rm test-pid
echo 'PASS: CLI recorded runtime independently from boot links, rejected missing ubus and PID mismatch, no process arguments stored'
reject migration_copy_retained migrate104-recovery-prepare /tmp/kit /tmp/candidate-kit
reject_save rollback_copy_invalid
cmp "$cli" "$recovery/profile"
cmp arch "$recovery/arch"
cmp world "$recovery/world"
for f in kit/*; do cmp "$f" "$recovery/$f"; done
test "$(stat -c %a "$recovery/candidate")" = 700
for file in candidate-kit/*.apk; do
    target="$recovery/candidate/${file##*/}"
    cmp "$file" "$target"
    test "$(stat -c %a "$target")" = 600
done
rm "$cli" kit/*.apk candidate-kit/*.apk
rmdir kit candidate-kit /etc/original
cli=$recovery/profile
ok migrate104-recovery-check
ln -s ../init.d/firewall /etc/rc.d/S17wb-migrate104
reject rollback_config_pending migrate104-recovery-enable
test ! -e /etc/init.d/wb-migrate104
rm /etc/rc.d/S17wb-migrate104
ok migrate104-recovery-enable
ok migrate104-recovery-enable
test "$(readlink /etc/rc.d/S17wb-migrate104)" = ../init.d/wb-migrate104
for file in "$recovery"/candidate/*.apk; do
    mv "$file" intact
    reject_save rollback_candidate_invalid
    ln -s /tmp/intact "$file"
    reject rollback_candidate_invalid migrate104-recovery-check
    rm "$file"
    cp intact "$file"
    printf x >>"$file"
    reject_save rollback_candidate_invalid
    mv intact "$file"
done
ok migrate104-recovery-check
echo 'PASS: copied 3 candidate and 6 legacy APKs; after deleting sources each damaged candidate blocks migration'
mv "$recovery/receipt.json" original-receipt
sed 's/,"nikki":false//' original-receipt >"$recovery/receipt.json"
reject_save rollback_copy_invalid
mv original-receipt "$recovery/receipt.json"
for f in "$recovery/world" "$recovery/arch" "$recovery/receipt.json" "$recovery"/kit/nikki-*.apk; do
    mv "$f" intact
    ln -s /tmp/intact "$f"
    reject_save rollback_copy_invalid
    rm "$f"
    cp intact "$f"
    printf x >>"$f"
    reject_save rollback_copy_invalid
    rm "$f"
    mv intact "$f"
done
echo 'PASS: standalone recovery copied program, world, arch and 6 APKs, refused incomplete, stale, linked and changed copies'
for live in /etc/apk/world /etc/apk/arch "$db"; do
    printf '\n' >>"$live"
    reject_save uci_transition_refused
    cp "${live##*/}" "$live"
done
echo 'PASS: CLI refused changed live world, arch and package database before moving UCI'
mkdir -p /var/run/rpcd/uci-first /var/run/rpcd/uci-second
printf '%s\n' 'network.lan.proto=static' >/var/run/rpcd/uci-second/network
reject_save uci_transition_refused
grep -Fxq 'network.lan.proto=static' /var/run/rpcd/uci-second/network
rm /var/run/rpcd/uci-second/network
echo 'PASS: CLI refused a separate LuCI session draft without touching it'
for flag in busy pending intercept no-ubus /run/nikki/started.flag; do
    touch "$flag"
    reject_save uci_transition_refused
    rm "$flag"
done
(
    flock -n 9
    reject_save busy
) 9>/run/lock/procd_nikki.lock
(
    flock -n 9
    reject_save busy
) 9>/run/wellboard-install.lock
mv "$recovery"/kit/nikki-*.apk .
reject_save rollback_copy_invalid
mv nikki-*.apk "$recovery/kit/"
echo 'PASS: CLI refused active service, pending UCI, active table, unavailable ubus, startup marker, lock and incomplete kit without changes'
ln -s ../init.d/wellboard /etc/rc.d/S18wellboard
reject_save rollback_config_pending
rm /etc/rc.d/S18wellboard
ok migrate104-uci-save
kill -0 "$(cat guard-pid)"
/etc/unbound/profile migrate104-start-allowed
mv guard-pid guard-pid.good
printf '%s\n' "$$" >guard-pid
if /etc/unbound/profile migrate104-start-allowed; then exit 1; fi
mv guard-pid.good guard-pid
echo 'PASS: accepted supervised trial, rejected PID of different executable'
if "$cli" migrate104-recovery-watch; then exit 1; fi
test -f "$slot/trial.pending"
reject candidate_confirmation_refused migrate104-recovery-confirm
test ! -e "$slot/trial.confirmed"
test -f "$slot/trial.pending"
tick pending
(
    flock -n 9
    reject busy migrate104-recovery-confirm
    reject busy migrate104-recovery-tick
) 9>/run/wellboard-install.lock
sha256sum "$slot"/trial.pending "$slot"/manifest.json "$slot"/boot.json "$slot"/data.sha256 "$slot"/nikki "$slot"/wellboard >before-retry.sha
reject migration_copy_retained migrate104-uci-save
sha256sum -c before-retry.sha >/dev/null
for priority in S99 K10; do
    test ! -L "/etc/rc.d/${priority}nikki"
    test "$(readlink "$slot/boot/${priority}nikki")" = ../init.d/nikki
done
echo 'PASS: repeated CLI save preserved parked configuration and boot links'
same "$slot"
test ! -e /etc/config/nikki
test ! -e /etc/config/wellboard
cp candidate-db "$db"
cp candidate /etc/config/wellboard
ok migrate104-uci-check
test ! -e /tmp/candidate-kit
reject invalid migrate104-recovery-plan /tmp/candidate-kit
reject invalid migrate104-recovery-from-candidate /tmp/candidate-kit
reject rollback_plan_rejected migrate104-recovery-plan
cp candidate-world /etc/apk/world
reject rollback_plan_rejected migrate104-recovery-plan
mkdir -m 755 /tmp/installed-candidate
(
    cd /tmp/installed-candidate
    umask 022
    for archive in "$recovery"/candidate/*.apk; do apk extract --allow-untrusted "$archive" >/dev/null; done
    cp -R etc/hotplug.d /etc/
    cp etc/init.d/* /etc/init.d/
    cp -R lib/upgrade/. /lib/upgrade/
    cp -R usr/bin/. /usr/bin/
    cp -R usr/libexec/. /usr/libexec/
    cp -R usr/share/. /usr/share/
    cp -R www/. /www/
)
chmod 644 /etc/config/wellboard
for path in usr/bin/wellboard-core usr/libexec/wellboard/profile etc/init.d/wellboard-core www/wellboard/index.html; do
    test "$(stat -c %a "/$path")" = "$(stat -c %a "/tmp/installed-candidate/$path")"
done
ok migrate104-recovery-plan
mv "$recovery"/candidate/wellboard-core-*.apk ./
reject rollback_incomplete migrate104-recovery-from-candidate
reject rollback_plan_rejected migrate104-recovery-plan
cmp candidate-db "$db"
cmp candidate-world /etc/apk/world
mv wellboard-core-*.apk "$recovery/candidate/"
echo 'PASS: plan from persistent APKs and no removal with incomplete copy'
printf 'local edit' >>/www/wellboard/index.html
reject rollback_incomplete migrate104-recovery-from-candidate
cmp candidate-db "$db"
cmp candidate-world /etc/apk/world
grep -q 'local edit' /www/wellboard/index.html
reject rollback_plan_rejected migrate104-recovery-plan
cp -p /tmp/installed-candidate/www/wellboard/index.html /www/wellboard/index.html
test "$(stat -c %a /www/wellboard/index.html)" = 644
cmp /tmp/installed-candidate/www/wellboard/index.html /www/wellboard/index.html
ok migrate104-recovery-plan
touch busy
reject rollback_plan_rejected migrate104-recovery-plan
rm busy
cmp candidate-world /etc/apk/world
cmp candidate-db "$db"
cmp candidate /etc/config/wellboard
cp world /etc/apk/world
echo 'PASS: CLI simulated candidate removal only when stopped and world matched'
reject rollback_install_failed migrate104-recovery-install
reject rollback_services_failed migrate104-recovery-services
reject rollback_incomplete migrate104-recovery-rollback
(
    flock -n 9
    reject busy migrate104-recovery-from-candidate
    reject busy migrate104-recovery-rollback
    reject busy migrate104-recovery-services
    reject busy migrate104-uci-restore
) 9>/run/lock/wellboard-migration104.lock
cmp candidate-db "$db"
reject rollback_inventory_mismatch migrate104-uci-restore
cmp candidate /etc/config/wellboard
test ! -e /etc/config/nikki
same "$slot"
rm /etc/init.d/wellboard-core
cp init-wellboard /etc/init.d/wellboard
chmod 755 /etc/init.d/wellboard
cp installed "$db"
ok migrate104-recovery-install
cmp installed "$db"
echo 'PASS: standalone CLI rejected candidate, recognised unchanged original package set'
cp restored-db "$db"
for n in nikki wellboard; do cp "old-$n" "/etc/config/$n"; done
touch pending
reject uci_transition_refused migrate104-uci-restore
same "$slot"
for n in nikki wellboard; do cmp "old-$n" "/etc/config/$n"; done
rm pending
for pass in 1 2; do
    ok migrate104-uci-restore
    for priority in S99 K10; do
        test "$(readlink "/etc/rc.d/${priority}nikki")" = ../init.d/nikki
        test ! -L "/etc/rc.d/${priority}wellboard"
    done
    same /etc/config
done
cmp restored-db "$db"
echo 'PASS: CLI saved both files, verified candidate, refused premature and pending restore, restored original contents and modes twice'
SH
done
