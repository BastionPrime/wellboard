#!/bin/sh
# Addressed unit checks for the single-WAN (wan2=null) and empty-mesh paths.
# Isolated in its own netns; never mutates the host.
set -eu
cd "$(dirname "$0")"
exec unshare -n sh -es <<'EOF'
export WB_RUN=$(mktemp -d "$PWD/run.XXXXXX")
trap 'rm -rf "$WB_RUN"' EXIT
export PATH="$WB_RUN:$PATH"
root=$(dirname "$PWD")
n=$root/files/usr/share/wellboard/network
lib=$root/files/usr/share/wellboard

cat >"$WB_RUN/ubus" <<'UBUS'
#!/bin/sh
if [ "$1 $2 $3 $4 $5" = '-t 2 call service list' ] && [ "$6" = '{"name":"nikki"}' ]; then
    case "${NIKKI_SERVICE:-absent}" in
        absent) echo '{}';;
        empty) echo '{"nikki":{"instances":{}}}';;
        active) echo '{"nikki":{"instances":{"nikki":{"running":true}}}}';;
        waiting) echo '{"nikki":{"instances":{"nikki":{"running":false}}}}';;
        malformed) echo '{"nikki":{"instances":null}}';;
        failed) exit 1;;
        *) exit 2;;
    esac
    exit 0
fi
case "$2" in
network.interface.wanb) [ ! -f "$WB_RUN/down2" ] || exit 1; echo '{"up":true,"l3_device":"wan2"}';;
network.interface.wan) [ ! -f "$WB_RUN/down" ] || exit 1; echo '{"up":true,"l3_device":"wan1"}';;
*) exit 1;;
esac
UBUS
chmod +x "$WB_RUN/ubus"
cat >"$WB_RUN/uci" <<'UCI'
#!/bin/sh
case "$*" in
    '-q -c /etc/config changes nikki')
        if [ "${NIKKI_CONFIG:-}" = pending ]; then echo change; fi; exit 0;;
    '-q -c /etc/config get nikki.routing.dummy_device') echo "${NIKKI_DUMMY:-nikki-dummy}"; exit 0;;
    '-q -c /etc/config get nikki.routing.tproxy_route_table') echo "${NIKKI_TPROXY:-80}"; exit 0;;
    '-q -c /etc/config get nikki.routing.tun_route_table') echo "${NIKKI_TUN:-81}"; exit 0;;
    '-q -c /etc/config get nikki.config.enabled')
        case "$NIKKI_CONFIG" in disabled) echo 0;; enabled) echo 1;; *) exit 1;; esac; exit 0;;
esac
case "$3" in
    mwan3.globals.mmx_mask) echo "${MASK:-0x3f00}";;
    *flow_offloading_hw) echo "${HW:-0}";;
esac
UCI
chmod +x "$WB_RUN/uci"

reject() { if "$@"; then echo "unexpected success: $*" >&2; exit 1; fi; }

ip link set lo up
ip link add br-lan type veth peer name client
ip link set br-lan up
ip link set client up
ip addr add 192.0.2.1/24 dev br-lan
ip addr add 2001:db8:1::1/64 dev br-lan nodad
ip link add wan1 type dummy
ip link set wan1 up
ip addr add 198.51.100.1/32 dev wan1
ip -6 addr add 2001:db8:3::1/64 dev wan1 nodad
ip route add default dev wan1 table 11
ip route add default dev wan1
ip -6 addr add 2001:db8:9::1/64 dev wan1 nodad
ip -6 route add default dev wan1 table 11
sysctl -qw net.ipv4.ip_forward=1
sysctl -qw net.ipv6.conf.all.forwarding=1
nft add table inet foreign
ip -4 -N rule >"$WB_RUN/before4"
ip -6 -N rule >"$WB_RUN/before6"
export WB_SITE="$WB_RUN/site"
jq 'del(.mode) | .wan2=null | .mesh=[] | .bypass={}' plan.json >"$WB_SITE"
jq '.standalone=true | .wan_binding_ids=[] | .bypass_rule_ids=[]' plan-v0.json >"$WB_RUN/auto"
resolve() { jq -L "$lib" -e --slurpfile site "$1" -f "$lib/plan.jq" "$2"; }
resolve "$WB_SITE" "$WB_RUN/auto" >"$WB_RUN/resolved"
jq -e '.wan2==null and .mesh==[] and .contract.standalone' "$WB_RUN/resolved" >/dev/null
for change in 'del(.standalone)' '.wan_binding_ids=["wan"]' '.bypass_rule_ids=["pc2"]' '.fail_closed=false' '.mesh_mode="masked"'; do
    jq "$change" "$WB_RUN/auto" >"$WB_RUN/bad"
    reject resolve "$WB_SITE" "$WB_RUN/bad"
done
for change in 'del(.wan2)' '.mesh=["br-lan"]' '.lan=[]' '.wan1.table=196' '.wan2=.wan1'; do
    jq "$change" "$WB_SITE" >"$WB_RUN/bad-site"
    reject resolve "$WB_RUN/bad-site" "$WB_RUN/auto"
done
jq 'del(.mode) | .bypass={}' plan.json >"$WB_RUN/dual"
jq '.mesh=[]' "$WB_RUN/dual" >"$WB_RUN/dual-auto"
resolve "$WB_RUN/dual-auto" "$WB_RUN/auto" | jq -e '.wan2.network=="wanb" and .mesh==[]' >/dev/null
reject resolve "$WB_RUN/dual-auto" plan-v0.json
for slot in wan wanb; do
    jq --arg slot "$slot" '.wan_binding_ids=[$slot] | .bypass_rule_ids=[]' plan-v0.json >"$WB_RUN/pin"
    resolve "$WB_RUN/dual" "$WB_RUN/pin" >"$WB_RUN/result"
    jq -e '.wan1.network=="wan" and .wan2.network=="wanb"' "$WB_RUN/result" >/dev/null
done
jq '.standalone=true | .bypass_rule_ids=[]' plan-v0.json >"$WB_RUN/dual-pin"
for change in '.wan_binding_ids=["unknown"]' '.wan_binding_ids=["wan","wan"]' '.bypass_rule_ids=["pc2"]' '.mesh_mode="masked"' '.fail_closed=false' 'del(.standalone)'; do
    jq "$change" "$WB_RUN/dual-pin" >"$WB_RUN/bad-pin"
    reject resolve "$WB_RUN/dual-auto" "$WB_RUN/bad-pin"
done
ip link add wan2 type dummy
ip link set wan2 up
ip addr add 198.51.100.2/32 dev wan2
ip route add default dev wan2 table 12
export WB_SITE="$WB_RUN/dual-auto"
ip rule add pref 110 fwmark 0x64 lookup 42
reject "$n" check "$WB_RUN/dual-pin"
ip rule del pref 110 fwmark 0x64 lookup 42
"$n" restore "$WB_RUN/dual-pin"
"$n" status | jq -e '.guards_ready and (.mesh_ready|not) and .wan_up==["wan","wanb"]' >/dev/null
python3 packets.py 0x60000 203.0.113.1 pass
python3 packets.py 0xa0000 203.0.113.1 pass
ip route del default dev wan2 table 12
python3 packets.py 0xa0000 203.0.113.1 drop
python3 packets.py 0x60000 203.0.113.1 pass
python3 packets.py 0x20000 203.0.113.1 pass
ip route add default dev wan1 table 12
python3 packets.py 0xa0000 203.0.113.1 drop
ip route replace default dev wan2 table 12
python3 packets.py 0xa0000 203.0.113.1 pass
touch "$WB_RUN/down2"
"$n" reconcile
python3 packets.py 0xa0000 203.0.113.1 drop
rm "$WB_RUN/down2"
"$n" reconcile
python3 packets.py 0xa0000 203.0.113.1 pass
"$n" remove
"$n" verify-off
ip link del wan2
export WB_SITE="$WB_RUN/site"
jq '.wan2=null' plan.json >"$WB_RUN/legacy"
reject "$n" check "$WB_RUN/legacy"
ip rule add pref 121 lookup 42
reject "$n" check "$WB_RUN/auto"
ip rule del pref 121 lookup 42
# An occupied priority must not leave the first activation in guard mode.
for af in -4 -6; do
    ip "$af" rule add pref 100 lookup 42
    for op in guard prepare restore; do
        reject "$n" "$op" "$WB_RUN/auto"
        test ! -f "$WB_RUN/current"
        reject nft list table inet wellboard
        ip "$af" -N rule show pref 100 | grep -q 'lookup 42'
    done
    python3 packets.py lan-direct
    ip "$af" rule del pref 100 lookup 42
done
# A failed or partial startup may have installed only the guard.
ip rule add pref 100 lookup 42
"$n" boot-guard "$WB_RUN/auto"
python3 packets.py lan-blocked
ip route add 198.18.0.0/15 dev wan1 table 196 proto static
reject "$n" prepare "$WB_RUN/auto"
python3 packets.py lan-blocked
"$n" remove
ip -N rule show pref 100 | grep -q 'lookup 42'
ip -N route show table 196 | grep -q '198.18.0.0/15'
python3 packets.py lan-direct
ip rule del pref 100 lookup 42
ip route del 198.18.0.0/15 dev wan1 table 196 proto static
nft -s -nn list ruleset >"$WB_RUN/before-service"
for service in active waiting malformed failed; do
    for op in check guard boot-guard prepare restore; do
        if [ "$service:$op" = failed:boot-guard ]; then continue; fi
        reject env NIKKI_SERVICE="$service" "$n" "$op" "$WB_RUN/auto"
        test ! -f "$WB_RUN/current"
        nft -s -nn list ruleset | diff "$WB_RUN/before-service" -
        ip -4 -N rule | diff "$WB_RUN/before4" -
        ip -6 -N rule | diff "$WB_RUN/before6" -
    done
done
# Simulate a locally installed init script without depending on the host's /etc.
mkdir "$WB_RUN/test-lib"
cp "$lib"/*.jq "$lib/runtime.sh" "$WB_RUN/test-lib/"
sed -e 's@/etc/init.d/nikki@"$WB_RUN/nikki.init"@g' -e 's@/var/run/nikki/@$WB_RUN/nikki-state/@g' "$n" >"$WB_RUN/test-lib/network"
touch "$WB_RUN/nikki.init"
cat >"$WB_RUN/pidof" <<'PIDOF'
#!/bin/sh
[ "$*" = 'mihomo nikki-mihomo' ] || exit 2
exit "${PROCESS_RC:-1}"
PIDOF
chmod +x "$WB_RUN/pidof"
for mode in enabled pending unreadable; do
    reject env NIKKI_CONFIG="$mode" sh "$WB_RUN/test-lib/network" guard "$WB_RUN/auto"
done
for rc in 0 2; do
    reject env PROCESS_RC="$rc" NIKKI_CONFIG=disabled sh "$WB_RUN/test-lib/network" guard "$WB_RUN/auto" 2>"$WB_RUN/reason"
    grep -q Mihomo "$WB_RUN/reason"
done
test ! -f "$WB_RUN/current"
nft -s -nn list ruleset | diff "$WB_RUN/before-service" -
ip -4 -N rule | diff "$WB_RUN/before4" -
ip -6 -N rule | diff "$WB_RUN/before6" -
nikki_reject() {
    reject env NIKKI_CONFIG=disabled "$@" sh "$WB_RUN/test-lib/network" guard "$WB_RUN/auto" 2>"$WB_RUN/reason"
    grep -q 'Nikki' "$WB_RUN/reason"
    test ! -f "$WB_RUN/current"
}
mkdir "$WB_RUN/nikki-state"
check_reason() {
    want=$1; shift
    rc=0
    env NIKKI_CONFIG=disabled "$@" sh "$WB_RUN/test-lib/network" check "$WB_RUN/auto" 2>"$WB_RUN/reason" || rc=$?
    test "$rc" = "$want" || { echo "preflight expected $want got $rc" >&2; exit 1; }
    test ! -f "$WB_RUN/current"
}
check_reason 43 NIKKI_SERVICE=active
check_reason 44 NIKKI_TPROXY=196
check_reason 45 NIKKI_DUMMY=br-lan
check_reason 46 NIKKI_SERVICE=failed
for flag in started bridge_nf_call_iptables bridge_nf_call_ip6tables; do
    touch "$WB_RUN/nikki-state/$flag.flag"
    nikki_reject
    rm "$WB_RUN/nikki-state/$flag.flag"
done
for t in 196 200 11 main 080 0 255; do nikki_reject NIKKI_TPROXY="$t"; done
nikki_reject NIKKI_TUN=196
ip link add br-wanb type bridge
nikki_reject NIKKI_DUMMY=br-wanb
ip link show dev br-wanb >/dev/null
ip link del br-wanb
for name in br-lan wan1 wan lo '-bad' 'bad name'; do nikki_reject NIKKI_DUMMY="$name"; done
ip link add nikki-dummy type dummy
nikki_reject
ip link del nikki-dummy
ip -6 rule add pref 157 lookup 81
nikki_reject
ip -6 rule del pref 157 lookup 81
ip -4 route add 198.18.0.0/15 dev wan1 table 80
nikki_reject
ip -4 route del 198.18.0.0/15 dev wan1 table 80
nft -s -nn list ruleset | diff "$WB_RUN/before-service" -
ip -4 -N rule | diff "$WB_RUN/before4" -
ip -6 -N rule | diff "$WB_RUN/before6" -
NIKKI_CONFIG=disabled sh "$WB_RUN/test-lib/network" check "$WB_RUN/auto"
rm "$WB_RUN/pidof"
NIKKI_SERVICE=failed "$n" boot-guard "$WB_RUN/auto"
python3 packets.py lan-blocked
reject env NIKKI_SERVICE=failed "$n" activate
NIKKI_SERVICE=failed "$n" remove
python3 packets.py lan-direct
NIKKI_SERVICE=empty "$n" check "$WB_RUN/auto"
python3 packets.py lan-direct
nft add table inet nikki
nft 'add chain inet nikki pre { type filter hook prerouting priority mangle; policy accept; }'
nft 'add rule inet nikki pre iifname "br-lan" meta l4proto tcp meta mark set 0x40'
nft -s -nn list ruleset >"$WB_RUN/before-nikki"
for op in check guard prepare restore; do
    reject "$n" "$op" "$WB_RUN/auto"
    test ! -f "$WB_RUN/current"
    nft -s -nn list ruleset | diff "$WB_RUN/before-nikki" -
    ip -4 -N rule | diff "$WB_RUN/before4" -
    ip -6 -N rule | diff "$WB_RUN/before6" -
done
nft delete table inet nikki
python3 packets.py lan-direct
"$n" check "$WB_RUN/auto"
"$n" guard "$WB_RUN/auto"
"$n" prepare "$WB_RUN/auto"
"$n" activate
"$n" reconcile
"$n" status >"$WB_RUN/report"
jq -e '.guards_ready and (.drift|not) and (.mesh_ready|not) and .wan_up==["wan"]' "$WB_RUN/report"
for af in -4 -6; do
    test -z "$(ip "$af" rule show pref 121)"
    ip "$af" rule show pref 123 | grep -q prohibit
done
reject ip route get 203.0.113.1 mark 0xa0000
reject ip route get 203.0.113.1 mark 0x64
python3 packets.py 0x20000 203.0.113.1 pass
python3 packets.py 0xa0000 203.0.113.1 drop
python3 packets.py 0x64 203.0.113.1 drop
"$n" hold
"$n" restore "$WB_RUN/auto"
# Same priority, foreign protocol, and extra routes after successful activation.
ip rule add pref 100 lookup 42
ip -6 rule add pref 120 fwmark 0x60000/0xf0000 lookup 11 protocol 99
ip route add 198.18.0.0/15 dev wan1 table 196 proto static
ip -6 route add 2001:db8:40::/64 dev wan1 table 196 proto static
reject "$n" activate
"$n" remove
ip -4 -N rule show pref 100 | grep -q 'lookup 42'
ip -6 -N rule show pref 120 | grep -q 'proto 99'
ip -N route show table 196 | grep -q '198.18.0.0/15'
ip -6 -N route show table 196 | grep -q '2001:db8:40::/64'
for af in -4 -6; do
    test -z "$(ip "$af" -N route show table all proto 196)"
done
python3 packets.py lan-direct
ip rule del pref 100 lookup 42
ip -6 rule del pref 120 fwmark 0x60000/0xf0000 lookup 11 protocol 99
ip route del 198.18.0.0/15 dev wan1 table 196 proto static
ip -6 route del 2001:db8:40::/64 dev wan1 table 196 proto static
ip -4 -N rule | diff "$WB_RUN/before4" -
ip -6 -N rule | diff "$WB_RUN/before6" -
"$n" restore "$WB_RUN/auto"
reject env NIKKI_SERVICE=active "$n" activate
reject env NIKKI_SERVICE=active "$n" reconcile
grep -qx pending "$WB_RUN/phase"
python3 packets.py lan-blocked
"$n" reconcile
grep -qx active "$WB_RUN/phase"
python3 packets.py 0x20000 203.0.113.1 pass
NIKKI_SERVICE=active "$n" hold
NIKKI_SERVICE=active "$n" remove
NIKKI_SERVICE=active "$n" verify-off
python3 packets.py lan-direct
"$n" restore "$WB_RUN/auto"
nft add table inet nikki
reject "$n" reconcile
reject "$n" activate
"$n" hold
python3 packets.py lan-blocked
"$n" remove
python3 packets.py lan-direct
nft list table inet nikki
nft delete table inet nikki
"$n" remove
ip -4 -N rule | diff "$WB_RUN/before4" -
ip -6 -N rule | diff "$WB_RUN/before6" -
nft list table inet foreign
reject nft list table inet wellboard
"$n" verify-off
ip rule add pref 100 fwmark 0x10000/0xf0000 lookup 196 protocol 196
reject "$n" verify-off
ip rule del pref 100 fwmark 0x10000/0xf0000 lookup 196 protocol 196
ip -6 route add local default dev lo table 196 proto 196
reject "$n" verify-off
ip -6 route del local default dev lo table 196 proto 196
nft add table inet wellboard
reject "$n" verify-off
nft delete table inet wellboard
"$n" verify-off
echo 'PASS: standalone, dual-slot resolution and cleanup'
EOF
