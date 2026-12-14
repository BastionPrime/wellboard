#!/bin/sh
set -eu
cd "$(dirname "$0")"
exec unshare -n sh -es <<'LAB'
export WB_RUN=$(mktemp -d "$PWD/run.XXXXXX")
trap 'rm -rf "$WB_RUN"' EXIT
export PATH="$WB_RUN:$PATH"
cat >"$WB_RUN/ubus" <<'UBUS'
#!/bin/sh
case "$2" in
network.interface.wan) echo '{"up":true,"l3_device":"wan1"}';;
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
ip -N rule >"$WB_RUN/before"
$n check plan.json
$n prepare plan.json
$n reconcile
$n status | jq -e '.phase=="guard"' >/dev/null
$n activate
$n reconcile
$n restore plan.json
ip route get 203.0.113.1 mark 0x64 | grep 'dev wg1'
ip route del default dev wg1 table 200
reject ip route get 203.0.113.1 mark 0x64
ip route get 203.0.113.1 mark 0x60000 | grep 'dev wan1'
python3 packets.py
ip route replace default dev wan2 table 11
python3 packets.py wrong
ip route del default dev wan2 table 11
reject ip route get 203.0.113.1 mark 0x60000
$n remove
$n remove
ip -N rule | diff "$WB_RUN/before" -
reject nft list table inet wellboard
jq '.mode="masked" | .ipv6=false' plan.json >"$WB_RUN/masked"
reject "$n" check "$WB_RUN/masked"
ip rule del pref 110
ip rule add pref 110 fwmark 100/255 table 200
$n restore "$WB_RUN/masked"
reject ip route get 203.0.113.1 mark 0x20064
$n remove
ip rule add pref 100 lookup 42
reject "$n" prepare "$WB_RUN/masked"
ip rule show | grep 'lookup 42'
echo PASS
LAB
