#!/bin/sh
set -eu
cd "$(dirname "$0")"
exec unshare -n sh -es <<'LAB'
export WB_RUN=$(mktemp -d "$PWD/run.XXXXXX")
trap 'rm -rf "$WB_RUN"' EXIT
export PATH="$WB_RUN:$PATH"
cat >"$WB_RUN/ubus" <<'UBUS'
#!/bin/sh
if [ "$1 $2 $3 $4 $5" = '-t 2 call service list' ] && [ "$6" = '{"name":"nikki"}' ]; then echo '{}'; exit 0; fi
case "$2" in
network.interface.wan) [ ! -f "$WB_RUN/down" ] || exit 1; echo '{"up":true,"l3_device":"wan1"}';;
network.interface.wanb) echo '{"up":true,"l3_device":"wan2"}';;
esac
UBUS
chmod +x "$WB_RUN/ubus"
n=../files/usr/share/wellboard/network
reject() { if "$@"; then echo "unexpected success: $*" >&2; exit 1; fi; }
ip link set lo up
ip link add br-lan type veth peer name client
ip link set br-lan up
ip link set client up
ip addr add 192.0.2.1/24 dev br-lan
ip addr add 2001:db8:1::1/64 dev br-lan nodad
for i in 1 2; do
    ip link add wan$i type dummy
    ip link set wan$i up
    ip addr add 198.51.100.$i/32 dev wan$i
    ip route add default dev wan$i table 1$i
done
ip route add default dev wan2
ip link add wg1 type dummy
ip link set wg1 up
ip route add default dev wg1 table 200
ip rule add pref 110 fwmark 100 table 200
sysctl -qw net.ipv4.ip_forward=1
sysctl -qw net.ipv6.conf.all.forwarding=1
ip rule add pref 2010 fwmark 0x100/0x3f00 table 11
ip rule add pref 2011 fwmark 0x200/0x3f00 table 12
ip -6 -N rule >"$WB_RUN/before6"
ip -N rule >"$WB_RUN/before"
nft add table inet foreign
ip rule add pref 3000 fwmark 0x10000/0xff0000 table 44
reject "$n" check plan.json
ip rule del pref 3000
cat >"$WB_RUN/uci" <<'UCI'
#!/bin/sh
case "$3" in
    mwan3.globals.mmx_mask) echo "${MASK:-0x3f00}";;
    *flow_offloading_hw) echo "${HW:-0}";;
esac
UCI
chmod +x "$WB_RUN/uci"
reject env MASK=0xff0000 "$n" check plan.json
reject env HW=1 "$n" check plan.json
$n check plan.json
$n prepare plan.json
$n reconcile
$n status | jq -e '.phase=="guard"' >/dev/null
$n activate
$n reconcile
$n restore plan.json
ip route get 203.0.113.1 mark 0x64 | grep 'dev wg1'
export WB_SITE="$WB_RUN/site"
jq 'del(.mode)|.bypass={pc2:.bypass[0]}' plan.json >"$WB_SITE"
jq '.owned_mask=8192' plan-v0.json >"$WB_RUN/bad"
reject "$n" check "$WB_RUN/bad"
$n restore plan-v0.json
$n status >"$WB_RUN/status"
jq -e '.guards_ready and .mesh_ready and .wan_up==["wan","wanb"] and (.drift|not)' "$WB_RUN/status"
if [ -n "${WB_SCHEMAS:-}" ]; then
    python3 - "$WB_SCHEMAS" "$WB_RUN/status" <<'SCHEMA'
import json, sys, jsonschema
for kind, path in [('plan','plan-v0.json'),('status',sys.argv[2])]:
    jsonschema.validate(json.load(open(path)),json.load(open(f'{sys.argv[1]}/network-{kind}.schema.json')))
SCHEMA
fi
# Model mwan3's zero-mask selector; the main default stays on wan2.
check_count() {
    nft -j list chain ip mwan_test observe | jq -e --arg label "$1" --argjson count "$2" '
        [.nftables[].rule | select(.comment == $label) | .expr[].counter.packets // empty] == [$count]' >/dev/null
}
check_mwan() {
mode=$1
nft -f - <<'MWAN'
table ip mwan_test {
    chain select_wan { type route hook output priority mangle; policy accept; }
    chain observe { type filter hook postrouting priority 310; policy accept; }
}
MWAN
ip rule add pref 2012 fwmark 0x300/0x3f00 table 12
for policy in 3 1 3; do
    case $policy in 3) expected=wan2;; 1) expected=wan1;; esac
    nft flush chain ip mwan_test select_wan
    nft add rule ip mwan_test select_wan meta mark and 0x3f00 == 0 meta mark set meta mark or "0x${policy}00"
    nft flush chain ip mwan_test observe
    nft add rule ip mwan_test observe ip daddr 203.0.113.1 udp dport 443 oifname "$expected" meta mark "0x20${policy}00" counter
    python3 packets.py 0x20000 203.0.113.1 pass
    nft list chain ip mwan_test observe | grep -q 'counter packets 1 bytes'
    echo "AUTO: $expected"
    # Keep the main default usable while the selected mwan3 table loses its route.
    if [ "$policy" = 1 ]; then
        stale_mark=0x100/0x3f00
        ip rule add pref 3001 fwmark "$stale_mark" unreachable
        ip route del default dev wan1 table 11
        nft add rule ip mwan_test observe ip daddr 203.0.113.1 udp dport 443 oifname wan2 counter comment stale_any
        nft add rule ip mwan_test observe ip daddr 203.0.113.1 udp dport 443 oifname wan2 meta mark 0x20100 counter comment stale_auto
        python3 - <<'STALE'
import errno, socket
with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as sock:
    sock.setsockopt(socket.SOL_SOCKET, socket.SO_MARK, 0x20000)
    try:
        sock.sendto(b'stale', ('203.0.113.1', 443))
    except OSError as exc:
        if exc.errno not in (errno.ENETUNREACH, errno.EHOSTUNREACH, errno.EPERM):
            raise
    else:
        raise AssertionError('stale WAN selection unexpectedly accepted')
STALE
        check_count stale_any 0
        # Without mwan3's terminal rule AUTO follows main, but PIN must still fail closed.
        ip rule del pref 3001 fwmark "$stale_mark" unreachable
        python3 packets.py 0x60000 203.0.113.1 drop
        check_count stale_any 0
        python3 packets.py 0x20000 203.0.113.1 pass
        check_count stale_any 1
        check_count stale_auto 1
        echo "Control: $mode without mwan3 unreachable, AUTO follows main and PIN stays blocked"
        ip route add default dev wan1 table 11
        python3 packets.py 0x20000 203.0.113.1 pass
        nft list chain ip mwan_test observe | grep 'oifname "wan1"' | grep -q 'counter packets 2 bytes'
        echo "AUTO: $mode stale WAN1 blocked, restored WAN1 passed"
    fi
    # Exact mesh marks must fail closed if mwan3 changes the mark.
    nft add rule ip mwan_test observe ip daddr 203.0.113.1 udp dport 443 oifname wg1 meta mark "0x${policy}64" counter
    nft add rule ip mwan_test observe ip daddr 203.0.113.1 udp dport 443 oifname != wg1 meta mark and 0xff == 0x64 counter
    if [ "$mode" = exact ]; then
        python3 packets.py 0x64 203.0.113.1 drop
    else
        python3 packets.py 0x64 203.0.113.1 pass
        nft list chain ip mwan_test observe | grep 'oifname "wg1"' | grep -q 'counter packets 1 bytes'
    fi
    nft list chain ip mwan_test observe | grep 'oifname != "wg1"' | grep -q 'counter packets 0 bytes'
    echo "MESH: $mode policy=$expected no WAN leak"
    if [ "$policy" = 1 ]; then
        nft add rule ip mwan_test observe ip daddr 203.0.113.1 udp dport 443 oifname wan2 meta mark 0x2000 counter comment legacy_mark
        python3 packets.py 0x2000 203.0.113.1 pass
        check_count legacy_mark 1
        check_count stale_auto 1
        check_count stale_any 2
        echo 'Control: 0x2000 stays on wan2 while policy selects wan1'
    fi
done
nft delete table ip mwan_test
ip rule del pref 2012 fwmark 0x300/0x3f00 table 12
}
check_mwan exact
ip -6 -N rule >"$WB_RUN/active6"
ip -N rule >"$WB_RUN/active4"
$n reconcile
ip -6 -N rule | diff "$WB_RUN/active6" -
ip -N rule | diff "$WB_RUN/active4" -
touch "$WB_RUN/down"
$n reconcile
python3 packets.py wrong
$n status | jq -e '.wan_up==["wanb"]'
rm "$WB_RUN/down"
$n hold
python3 packets.py guard
python3 packets.py wrong
$n resume
python3 packets.py 0x64 203.0.113.1 pass
python3 packets.py 0x20064 203.0.113.1 drop
python3 packets.py 0xa0000 203.0.113.1 pass
ip link set wan1 mtu 1492
ip -6 addr add 2001:db8:3::1/64 dev wan1 nodad
ip -6 addr add 2001:db8:4::1/64 dev wan2 nodad
ip -6 route add default dev wan1 table 11
$n reconcile
python3 packets.py mtu
python3 packets.py 0x60000 2001:db8:2::1 pass
ip -6 route replace default dev wan2 table 11
python3 packets.py 0x60000 2001:db8:2::1 drop
ip -6 route del default dev wan2 table 11
python3 packets.py 0x60000 2001:db8:2::1 drop
nft add chain inet wellboard drift
$n status | jq -e '.drift and (.guards_ready|not)'
$n reconcile
ip route del default dev wg1 table 200
reject ip route get 203.0.113.1 mark 0x64
ip route get 203.0.113.1 mark 0x60000 | grep 'dev wan1'
python3 packets.py
$n status | jq -e '.drift and (.mesh_ready|not)'
$n reconcile
ip route replace default dev wan2 table 11
python3 packets.py wrong
$n status | jq -e '.wan_up==["wanb"]'
ip route del default dev wan2 table 11
reject ip route get 203.0.113.1 mark 0x60000
$n remove
$n remove
ip -N rule | diff "$WB_RUN/before" -
ip -6 -N rule | diff "$WB_RUN/before6" -
nft list table inet foreign
ip route show table 12 | grep 'dev wan2'
reject nft list table inet wellboard
jq '.mode="masked" | .ipv6=false' plan.json >"$WB_RUN/masked"
reject "$n" check "$WB_RUN/masked"
ip rule del pref 110
ip rule add pref 110 fwmark 100/255 table 200
$n restore "$WB_RUN/masked"
reject ip route get 203.0.113.1 mark 0x20064
ip route add default dev wg1 table 200
ip route add default dev wan1 table 11
check_mwan masked
python3 packets.py 0x20164 203.0.113.1 pass
python3 packets.py 0x60064 203.0.113.1 drop
$n remove
ip rule add pref 100 lookup 42
reject "$n" prepare "$WB_RUN/masked"
ip rule show | grep 'lookup 42'
echo PASS
LAB
