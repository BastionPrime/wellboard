#!/bin/sh
set -eu
umask 077
root=$(cd "$(dirname "$0")/../.." && pwd)
net=$root/openwrt/files/usr/share/wellboard/network
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export WB_RUN=$tmp/state MOCK=$tmp
mkdir "$WB_RUN" "$tmp/bin"
export PATH="$tmp/bin:$PATH"
cat >"$tmp/bin/nft" <<'EOF'
#!/bin/sh
case "$*" in
    'list tables') echo 'table inet wellboard';;
    'list table inet wellboard'|'-t -s -nn list table inet wellboard')
        if [ -f "$MOCK/snapshot-fail" ] && grep -q 'tproxy to' "$MOCK/table" &&
            { [ ! -f "$MOCK/ensure-only" ] || grep -q '^jump device_guard$' "$MOCK/table"; }; then exit 1; fi
        if [ -f "$MOCK/fail-guard-snapshot" ] && grep -q '^jump device_guard$' "$MOCK/table"; then exit 1; fi
        if [ -f "$MOCK/fail-rebind-snapshot" ] && ! grep -qx 'ip saddr 192.168.1.107 counter drop' "$MOCK/table"; then exit 1; fi
        cat "$MOCK/table";;
    '-t list ruleset') cat "$MOCK/table";;
    'insert rule inet wellboard check'*)
        echo "$*" >>"$MOCK/inserts"
        [ ! -f "$MOCK/insert-error" ] || exit 1
        echo "temporary $*" >>"$MOCK/table";;
    '-c -f '*) :;;
    '-f '*)
        if [ -f "$MOCK/fail-guard" ] && grep -q '^jump device_guard$' "$2"; then exit 1; fi
        if [ -f "$MOCK/fail-active" ] && grep -q 'tproxy to' "$2"; then exit 1; fi
        if grep -q 'tproxy to' "$2"; then echo active; else echo guard; fi >>"$MOCK/transactions"
        cp "$2" "$MOCK/table";;
    'delete table inet wellboard') rm -f "$MOCK/table";;
    *) exit 2;;
esac
EOF
cat >"$tmp/bin/ip" <<'EOF'
#!/bin/sh
case "$*" in
    '-4 -N rule show'|'-6 -N rule show')
        cat <<'RULES'
0: from all lookup 255
100: from all fwmark 0x10000/0xf0000 lookup 196 proto 196
101: from all fwmark 0x10000/0xf0000 8 proto 196
111: from all fwmark 0x64 8 proto 196
120: from all fwmark 0x60000/0xf0000 lookup 11 proto 196
122: from all fwmark 0x60000/0xf0000 8 proto 196
123: from all fwmark 0xa0000/0xf0000 8 proto 196
RULES
        if [ -f "$MOCK/dual" ]; then echo '121: from all fwmark 0xa0000/0xf0000 lookup 12 proto 196'; fi
        ;;
    '-4 -N route show table all'|'-6 -N route show table all') echo '2 default dev lo table 196 proto 196 scope 254';;
    '-4 route del '*|'-6 route del '*|'-4 rule del '*|'-6 rule del '*) :;;
    *) exit 2;;
esac
EOF
cat >"$tmp/bin/uci" <<'EOF'
#!/bin/sh
case "$*" in
    *' changes wellboard') :;;
    *' show wellboard.core')
        [ ! -f "$MOCK/uci-fail" ] || exit 1
        echo wellboard.core=core
        if [ -f "$MOCK/legacy" ]; then echo wellboard.core.profile=legacy; fi;;
    *' get wellboard.core.profile') if [ -f "$MOCK/legacy" ]; then echo legacy; fi;;
    *' get wellboard.main.enabled') if [ -f "$MOCK/disabled-main" ]; then echo 0; else echo 1; fi;;
    *' get wellboard.core.enabled') if [ -f "$MOCK/disabled-core" ]; then echo 0; else echo 1; fi;;
    *) exit 1;;
esac
EOF
cat >"$tmp/bin/ubus" <<'EOF'
#!/bin/sh
case "$*" in
    '-t 2 call service list '* ) echo '{}';;
    *) exit 1;;
esac
EOF
cat >"$tmp/bin/pidof" <<'EOF'
#!/bin/sh
[ -f "$MOCK/nikki" ]
EOF
cat >"$tmp/bin/curl" <<'EOF'
#!/bin/sh
case "$*" in
    *'--unix-socket /var/run/wellboard/core.sock http://localhost/v0/config')
        cat "$MOCK/core" || exit 1
        if [ -f "$MOCK/redirect" ]; then printf '\n302'; else printf '\n200'; fi;;
    *) exit 2;;
esac
EOF
chmod 700 "$tmp/bin/"*

sha=$(printf '%064d' 1)
jq -n --arg sha "$sha" '{profile_id:"lab",revision:1,sha256:$sha}' >"$tmp/id"
jq 'del(.profile_id)+{in_flight:[]}' "$tmp/id" >"$tmp/core"
jq -n '{version:1,meshFailClosedApproved:true,lan:["br-lan"],bypass:[],port:7893,dns:1053,ipv6:true,
    mode:"exact",mesh:[],wan1:{network:"wan",table:11},wan2:null,
    contract:{standalone:true,profile_id:"lab",revision:1,mesh_mode:"legacy_exact",owned_mask:983040,
        mwan_mask:16128,mesh_mask:255,fail_closed:true,wan_binding_ids:[],bypass_rule_ids:[]}}' >"$tmp/plan"
reset_active() {
    rm -f "$WB_RUN/dhcp-guard" "$WB_RUN/rebind-pending"
    cp "$tmp/plan" "$WB_RUN/current"
    echo active >"$WB_RUN/phase"
    printf 'comment "wellboard:network:v1"\ntproxy to 7893\n' >"$tmp/table"
}
run() { sh "$net" "$@"; }
refuse() {
    if run "$@" >"$tmp/error" 2>&1; then echo "unexpected success: $*" >&2; exit 1; fi
}
held() { run dhcp-held "$tmp/id"; }
hold() { run dhcp-hold "$tmp/id"; }
recover() { run dhcp-recover "$tmp/id"; }

reset_active
refuse dhcp-held "$tmp/id"
refuse dhcp-recover "$tmp/id"
jq '.revision=2' "$tmp/id" >"$tmp/wrong"
refuse dhcp-hold "$tmp/wrong"
chmod 644 "$tmp/id"
refuse dhcp-hold "$tmp/id"
chmod 600 "$tmp/id"
sed 's/"revision": 1/"revision": 1, "revision": 1/' "$tmp/id" >"$tmp/duplicate"
refuse dhcp-hold "$tmp/duplicate"
hold
held
refuse dhcp-hold "$tmp/id"
refuse dhcp-held "$tmp/wrong"
run reconcile
held

for flag in disabled-main disabled-core legacy uci-fail nikki redirect fail-active; do
    touch "$tmp/$flag"
    refuse dhcp-recover "$tmp/id"
    rm "$tmp/$flag"
    if [ "$flag" = fail-active ]; then
        refuse dhcp-held "$tmp/id"
        grep -qx guard "$WB_RUN/phase"
        reset_active
        hold
    else
        held
    fi
done
mv "$tmp/core" "$tmp/core.good"
for change in '.revision=2' '.sha256="wrong"' '.in_flight=[{}]' 'del(.in_flight)'; do
    jq "$change" "$tmp/core.good" >"$tmp/core"
    refuse dhcp-recover "$tmp/id"
    held
done
mv "$tmp/core.good" "$tmp/core"
printf '\n' >>"$WB_RUN/current"
refuse dhcp-held "$tmp/id"
cp "$tmp/plan" "$WB_RUN/current"
held
printf 'foreign drift\n' >>"$tmp/table"
refuse dhcp-recover "$tmp/id"
run reconcile
refuse dhcp-held "$tmp/id"

for transition in hold boot-guard guard prepare restore resume activate remove; do
    reset_active
    hold
    case "$transition" in
        boot-guard|guard|prepare|restore) run "$transition" "$WB_RUN/current";;
        *) run "$transition";;
    esac
    [ ! -e "$WB_RUN/dhcp-guard" ]
    refuse dhcp-recover "$tmp/id"
done
reset_active
run hold
refuse dhcp-hold "$tmp/id"
refuse dhcp-recover "$tmp/id"
reset_active
hold
touch "$tmp/snapshot-fail"
refuse dhcp-recover "$tmp/id"
rm "$tmp/snapshot-fail"
grep -qx guard "$WB_RUN/phase"
if grep -q 'tproxy to' "$tmp/table"; then exit 1; fi
reset_active
hold
recover
grep -qx active "$WB_RUN/phase"
grep -q 'tproxy to' "$tmp/table"
refuse dhcp-held "$tmp/id"
refuse dhcp-recover "$tmp/id"
# Seed an active plan through the same renderer/status path as production.
export WB_SITE=$tmp/site
jq 'del(.contract) | .bypass={}' "$tmp/plan" >"$WB_SITE"
jq --arg sha "$sha" '{network:(.contract + {device_guards:[{mac:"02:00:00:00:00:01",ipv4:"192.168.1.107"}]}),sha256:$sha}' "$tmp/plan" >"$tmp/ensure"
ensure() { run ensure-device-guards "$tmp/ensure"; }
seed_active() {
    reset_active
    run activate
}
seed_active
cp "$tmp/table" "$tmp/original-table"
for change in '.network.revision=2' '.network.wan_binding_ids=["wan"]' '.network.device_guards=[]' '.sha256="wrong"' '.extra=true'; do
    jq "$change" "$tmp/ensure" >"$tmp/bad-ensure"
    refuse ensure-device-guards "$tmp/bad-ensure"
    cmp "$tmp/table" "$tmp/original-table"
done
jq '.sha256="0000000000000000000000000000000000000000000000000000000000000002"' "$tmp/ensure" >"$tmp/bad-ensure"
refuse ensure-device-guards "$tmp/bad-ensure"
sed 's/"revision": 1/"revision": 1, "revision": 1/' "$tmp/ensure" >"$tmp/bad-ensure"
refuse ensure-device-guards "$tmp/bad-ensure"
for flag in disabled-main disabled-core legacy uci-fail nikki redirect; do
    touch "$tmp/$flag"
    refuse ensure-device-guards "$tmp/ensure"
    rm "$tmp/$flag"
    cmp "$tmp/table" "$tmp/original-table"
done
printf 'foreign drift\n' >>"$tmp/table"
cp "$tmp/table" "$tmp/drifted"
refuse ensure-device-guards "$tmp/ensure"
cmp "$tmp/table" "$tmp/drifted"
seed_active
run hold
refuse ensure-device-guards "$tmp/ensure"
grep -qx guard "$WB_RUN/phase"
seed_active
compact=$(jq -c . "$tmp/ensure")
printf '%s' "$compact" >"$tmp/compact"
printf '%s' "$(printf '%s' "$compact" | sed 's/"ipv4":/"ipv4":"192.168.1.107","ipv4":/')" >"$tmp/repeated"
refuse ensure-device-guards "$tmp/repeated"
grep -q 'duplicate device guard request keys' "$tmp/error"
cmp "$tmp/table" "$tmp/original-table"
run ensure-device-guards "$tmp/compact"
grep -qx active "$WB_RUN/phase"
grep -q '^jump device_guard$' "$tmp/table"
jq -e '.contract.device_guards[0].ipv4=="192.168.1.107"' "$WB_RUN/current" >/dev/null
cp "$tmp/table" "$tmp/guarded-active"
touch "$tmp/fail-active"
ensure
rm "$tmp/fail-active"
cmp "$tmp/table" "$tmp/guarded-active"
jq '.network.device_guards[0].ipv4="192.168.1.108"' "$tmp/ensure" >"$tmp/bad-ensure"
refuse ensure-device-guards "$tmp/bad-ensure"
cmp "$tmp/table" "$tmp/guarded-active"
seed_active
touch "$tmp/fail-active"
refuse ensure-device-guards "$tmp/ensure"
rm "$tmp/fail-active"
grep -qx guard "$WB_RUN/phase"
grep -q '^jump device_guard$' "$tmp/table"
if grep -q 'tproxy to' "$tmp/table"; then exit 1; fi
refuse ensure-device-guards "$tmp/ensure"

seed_active
touch "$tmp/snapshot-fail" "$tmp/ensure-only"
refuse ensure-device-guards "$tmp/ensure"
rm "$tmp/snapshot-fail"
grep -qx guard "$WB_RUN/phase"
grep -q '^jump device_guard$' "$tmp/table"
if grep -q 'tproxy to' "$tmp/table"; then exit 1; fi

ensure_held() { run ensure-held-device-guards "$tmp/ensure"; }
seed_active
refuse ensure-held-device-guards "$tmp/ensure"
run hold
refuse ensure-held-device-guards "$tmp/ensure"
seed_active
hold
refuse ensure-device-guards "$tmp/ensure"
cp "$tmp/table" "$tmp/original-held"
cp "$WB_RUN/dhcp-guard" "$tmp/original-marker"
for change in '.network.revision=2' '.network.wan_binding_ids=["wan"]' '.sha256="0000000000000000000000000000000000000000000000000000000000000002"'; do
    jq "$change" "$tmp/ensure" >"$tmp/bad-ensure"
    refuse ensure-held-device-guards "$tmp/bad-ensure"
    held
done
for flag in disabled-main disabled-core legacy nikki redirect; do
    touch "$tmp/$flag"
    refuse ensure-held-device-guards "$tmp/ensure"
    rm "$tmp/$flag"
    held
done
printf 'foreign drift\n' >>"$tmp/table"
refuse ensure-held-device-guards "$tmp/ensure"
cp "$tmp/original-held" "$tmp/table"
cmp "$WB_RUN/dhcp-guard" "$tmp/original-marker"
ensure_held
grep -qx guard "$WB_RUN/phase"
grep -q '^jump device_guard$' "$tmp/table"
if grep -q 'tproxy to' "$tmp/table"; then exit 1; fi
held
if cmp -s "$WB_RUN/dhcp-guard" "$tmp/original-marker"; then exit 1; fi
cp "$WB_RUN/dhcp-guard" "$tmp/updated-marker"
: >"$tmp/fail-guard"
ensure_held
rm "$tmp/fail-guard"
cmp "$WB_RUN/dhcp-guard" "$tmp/updated-marker"
jq '.network.device_guards[0].ipv4="192.168.1.108"' "$tmp/ensure" >"$tmp/bad-ensure"
refuse ensure-held-device-guards "$tmp/bad-ensure"
held
recover
grep -qx active "$WB_RUN/phase"
grep -q '^jump device_guard$' "$tmp/table"
grep -q 'tproxy to' "$tmp/table"

for flag in fail-guard fail-guard-snapshot; do
    seed_active
    hold
    touch "$tmp/$flag"
    refuse ensure-held-device-guards "$tmp/ensure"
    rm "$tmp/$flag"
    grep -qx guard "$WB_RUN/phase"
    if grep -q 'tproxy to' "$tmp/table"; then exit 1; fi
    refuse dhcp-held "$tmp/id"
    refuse dhcp-recover "$tmp/id"
done

rm -f "$tmp/ensure-only"
next_sha=$(printf '%064d' 2)
jq --arg sha "$next_sha" '. as $old | {network:(.network | .revision+=1 | .device_guards[0].ipv4="192.168.1.108"),sha256:$sha,previous:$old.sha256}' "$tmp/ensure" >"$tmp/rebind"
cp "$tmp/core" "$tmp/core-old"
jq '{revision:.network.revision,sha256,in_flight:[]}' "$tmp/rebind" >"$tmp/core-new"
seed_rebind() {
    cp "$tmp/core-old" "$tmp/core"
    seed_active
    ensure
}
seed_rebind
cp "$tmp/table" "$tmp/before-rebind"
jq '.network.device_guards[0].ipv4="192.168.1.107"' "$tmp/rebind" >"$tmp/no-delta"
if run rebind-prepare "$tmp/no-delta"; then exit 1; else [ "$?" = 47 ]; fi
cmp "$tmp/table" "$tmp/before-rebind"
grep -qx active "$WB_RUN/phase"
cp "$tmp/core-new" "$tmp/core"
if run rebind-prepare "$tmp/rebind"; then exit 1; else [ "$?" != 47 ]; fi
cp "$tmp/core-old" "$tmp/core"
run rebind-prepare "$tmp/rebind"
grep -qx rebind "$WB_RUN/phase"
grep -qx 'ether saddr 02:00:00:00:00:01 meta nfproto { ipv4, ipv6 } counter drop' "$tmp/table"
grep -qx 'ip saddr 192.168.1.107 counter drop' "$tmp/table"
grep -qx 'ip saddr 192.168.1.108 counter drop' "$tmp/table"
grep -q 'tproxy to' "$tmp/table"
cmp "$tmp/table" "$WB_RUN/snapshot"
cp "$tmp/table" "$tmp/protected"
run reconcile
cmp "$tmp/table" "$tmp/protected"
refuse activate
refuse resume
refuse rebind-activate "$tmp/rebind"
cp "$tmp/core-new" "$tmp/core"
jq '.network.device_guards[0].ipv4="192.168.1.110"' "$tmp/rebind" >"$tmp/other-rebind"
refuse rebind-activate "$tmp/other-rebind"
printf 'foreign drift\n' >>"$tmp/table"
refuse rebind-activate "$tmp/rebind"
refuse reconcile
grep -qx guard "$WB_RUN/phase"
refuse resume
refuse rebind-activate "$tmp/rebind"
run prepare "$WB_RUN/current"
seed_rebind
run rebind-prepare "$tmp/rebind"
cp "$tmp/core-new" "$tmp/core"
run rebind-activate "$tmp/rebind"
grep -qx active "$WB_RUN/phase"
jq -e '.contract.revision==2 and .contract.device_guards[0].ipv4=="192.168.1.108"' "$WB_RUN/current" >/dev/null
if grep -qx 'ip saddr 192.168.1.107 counter drop' "$tmp/table"; then exit 1; fi

seed_rebind
# Offline is an address change too; only one address needs to be blocked.
jq 'del(.network.device_guards[0].ipv4)' "$tmp/rebind" >"$tmp/offline-rebind"
run rebind-prepare "$tmp/offline-rebind"
grep -qx 'ip saddr 192.168.1.107 counter drop' "$tmp/table"
run hold
cp "$tmp/core-new" "$tmp/core"
refuse rebind-activate "$tmp/offline-rebind"
refuse resume
refuse activate
refuse restore "$WB_RUN/current"
run reconcile
refuse resume
run prepare "$WB_RUN/current"

if run rebind-prepare "$tmp/offline-rebind"; then exit 1; else [ "$?" != 47 ]; fi
grep -qx guard "$WB_RUN/phase"

seed_rebind
run rebind-prepare "$tmp/rebind"
cp "$tmp/core-new" "$tmp/core"
touch "$tmp/fail-active"
refuse rebind-activate "$tmp/rebind"
rm "$tmp/fail-active"
grep -qx rebind "$WB_RUN/phase"
grep -qx 'ip saddr 192.168.1.108 counter drop' "$tmp/table"
refuse rebind-activate "$tmp/rebind"
run prepare "$WB_RUN/current"
grep -qx guard "$WB_RUN/phase"
if grep -q 'tproxy to' "$tmp/table"; then exit 1; fi
refuse rebind-activate "$tmp/rebind"

seed_rebind
jq 'del(.network.device_guards)' "$tmp/rebind" >"$tmp/no-guards"
if run rebind-prepare "$tmp/no-guards"; then exit 1; else [ "$?" = 47 ]; fi
grep -qx active "$WB_RUN/phase"
run rebind-prepare "$tmp/rebind"
cp "$tmp/table" "$tmp/protected-before-failure"
cp "$tmp/core-new" "$tmp/core"
touch "$tmp/fail-rebind-snapshot"
refuse rebind-activate "$tmp/rebind"
rm "$tmp/fail-rebind-snapshot"
grep -qx rebind "$WB_RUN/phase"
cmp "$tmp/table" "$tmp/protected-before-failure"
jq -e '.contract.revision==1' "$WB_RUN/current" >/dev/null
refuse rebind-activate "$tmp/rebind"

reset_active
touch "$tmp/dual"
jq '.wan2={network:"wanb",table:12}' "$tmp/plan" >"$WB_RUN/current"
run activate
for iface in wan wanb wan_6 wanb_6; do
    : >"$tmp/transactions"
    : >"$tmp/inserts"
    run reconcile "$iface"
    case $iface in wan|wan_6) slot=1; mark=0x60000;; wanb|wanb_6) slot=2; mark=0xa0000;; esac
    test "$(cat "$tmp/inserts")" = "insert rule inet wellboard check$slot meta mark and 0xf0000 == $mark counter drop"
    test "$(cat "$tmp/transactions")" = active
    cmp "$tmp/table" "$WB_RUN/snapshot"
done
for index in 12 13; do
    echo 'chain check1 {' >>"$tmp/table"
    cp "$tmp/table" "$WB_RUN/snapshot"
    cp "$tmp/table" "$WB_RUN/applied"
    pin='oifname "pppoe-wan" ip saddr 192.0.2.1 return'
    echo "oif 12 $pin" >>"$WB_RUN/applied"
    echo "    oif $index $pin" >>"$tmp/table"
    echo "    oif \"pppoe-wan\" $pin" >>"$WB_RUN/snapshot"
    : >"$tmp/inserts"
    run reconcile wan
    if [ "$index" = 12 ]; then test -s "$tmp/inserts"; else test ! -s "$tmp/inserts"; fi
done
for problem in insert-error fail-active nikki; do
    touch "$tmp/$problem"
    refuse reconcile wan
    grep -qx pending "$WB_RUN/phase"
    if grep -q 'tproxy to' "$tmp/table"; then exit 1; fi
    rm "$tmp/$problem"
    run reconcile wan
    grep -qx active "$WB_RUN/phase"
done
for iface in lan wan; do
    if [ "$iface" = wan ]; then echo drift >>"$tmp/table"; fi
    : >"$tmp/transactions"
    : >"$tmp/inserts"
    run reconcile "$iface"
    test ! -s "$tmp/inserts"
    test "$(cat "$tmp/transactions")" = "$(printf 'guard\nactive')"
done
cat >"$tmp/bin/flock" <<'EOF'
#!/bin/sh
echo "$*" >>"$MOCK/waits"
case "$*" in
    '-w 15 -E 75 9') exit 75;;
    '-w 2 8') exit 0;;
esac
exit 1
EOF
chmod 700 "$tmp/bin/flock"
cp "$tmp/table" "$tmp/before-timeout"
run reconcile wan
refuse reconcile
refuse status
refuse retry-wan
test "$(cat "$tmp/waits")" = "$(printf '%s\n' '-w 15 -E 75 9' '-w 2 8' '-w 15 9' '-w 15 9' '-n 9')"
cmp "$tmp/table" "$tmp/before-timeout"
grep -q ' wan$' "$WB_RUN/wan-pending"
run reconcile wanb
grep -q ' wanb$' "$WB_RUN/wan-pending"
rm "$tmp/bin/flock"
touch "$tmp/disabled-main"
refuse retry-wan
rm "$tmp/disabled-main"
test -s "$WB_RUN/wan-pending"
: >"$tmp/inserts"
run retry-wan
grep -q 'check2 ' "$tmp/inserts"
test ! -e "$WB_RUN/wan-pending"
echo 'test wan' >"$WB_RUN/wan-pending"
printf 'incomplete' >"$WB_RUN/phase.new"
grep -qx active "$WB_RUN/phase"
touch "$tmp/fail-active"
refuse retry-wan
grep -qx pending "$WB_RUN/phase"
test -s "$WB_RUN/wan-recover"
rm "$tmp/fail-active"
run retry-wan
grep -qx active "$WB_RUN/phase"
test ! -e "$WB_RUN/wan-pending"
test ! -e "$WB_RUN/wan-recover"
echo 'test wan' >"$WB_RUN/wan-pending"
run hold
test ! -e "$WB_RUN/wan-pending"
echo 'late wan' >"$WB_RUN/wan-pending"
run retry-wan
grep -qx guard "$WB_RUN/phase"
run remove
run retry-wan
test ! -e "$WB_RUN/wan-pending"
test ! -e "$tmp/table"
echo 'dhcp-guard: checks passed'
