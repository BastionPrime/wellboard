#!/bin/sh
# OpenWrt integration test. Every route and nft rule lives in a disposable netns.
set -eu
umask 077
work=$(mktemp -d /tmp/wb-egress.XXXXXX)
ns=wb-egress-$$
created=''
servers=''
cleanup() {
    for pid in $servers; do kill "$pid" 2>/dev/null || :; done
    for pid in $servers; do wait "$pid" 2>/dev/null || :; done
    for name in $created; do ip netns del "$name"; done
    rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 1' INT TERM HUP
for name in "$ns" "$ns-1" "$ns-2"; do
    ip netns add "$name"
    created="$name $created"
    ip -n "$name" link set lo up
done
src() { ip netns exec "$ns" "$@"; }
for i in 1 2; do
    peer=$ns-$i
    ip -n "$ns" link add wan$i type veth peer name edge$i
    ip -n "$ns" link set edge$i netns "$peer"
    ip -n "$ns" addr add 203.0.113.$((4*i+1))/30 dev wan$i
    ip -n "$ns" link set wan$i up
    ip -n "$peer" addr add 203.0.113.$((4*i+2))/30 dev edge$i
    ip -n "$peer" link set edge$i up
    ip -n "$peer" addr add 198.51.100.74/32 dev lo
    ip -n "$ns" route add 198.51.100.74/32 via 203.0.113.$((4*i+2)) dev wan$i table 1$i
    ip -n "$ns" rule add pref 201$i fwmark 0x${i}00/0x3f00 table 1$i
    mkdir "$work/$i"
    echo "exit-$i" >"$work/$i/probe"
    chmod 644 "$work/$i/probe"
    ip netns exec "$peer" /usr/sbin/uhttpd -f -p 198.51.100.74:18080 -h "$work/$i" </dev/null >/dev/null 2>&1 &
    servers="$! $servers"
done
sleep 1
for pid in $servers; do kill -0 "$pid"; done
ip -n "$ns" route add 198.51.100.74/32 via 203.0.113.6 dev wan1
src nft -f - <<'NFT'
table inet wb_test {
    set path4 { type ipv4_addr . inet_service . ipv4_addr . inet_service . ifname; flags dynamic,timeout; timeout 5s; size 64; }
    chain select_wan {
        type route hook output priority mangle; policy accept;
        tcp sport 47001 meta mark set 0x20100
        tcp sport 47002 meta mark set 0x20200
    }
    chain translate {
        type nat hook postrouting priority srcnat; policy accept;
        oifname "wan2" tcp dport 18080 snat ip to 203.0.113.9
    }
    chain observe {
        type filter hook postrouting priority 301; policy accept;
        meta mark & 0xf0000 == 0x20000 meta l4proto tcp ct direction original update @path4 { ct original ip saddr . ct original proto-src . ct original ip daddr . ct original proto-dst . oifname }
        oifname "wan1" ip saddr 203.0.113.5 tcp sport 47001 counter
        oifname "wan2" ip saddr 203.0.113.9 tcp sport 47002 counter
    }
}
NFT
for i in 1 2; do
    src curl --noproxy '*' -fsS -m3 --local-port 4700$i --interface 203.0.113.5 -w '%{local_ip}:%{local_port}' -o "$work/body" http://198.51.100.74:18080/probe >"$work/socket"
    test "$(cat "$work/socket")" = "203.0.113.5:4700$i"
    test "$(cat "$work/body")" = "exit-$i"
    echo "$(cat "$work/socket") -> $(cat "$work/body")"
done
src nft -j list set inet wb_test path4 >"$work/paths"
jq -Mc '.nftables[].set.elem // empty' "$work/paths"
src nft -j list chain inet wb_test observe | jq -ec '[.nftables[].rule.expr[]?.counter.packets // empty] | select(length == 2 and all(.[]; .>0))'
jq -e '[.nftables[].set.elem[]? | (.elem.val // .).concat] | sort == [["203.0.113.5",47001,"198.51.100.74",18080,"wan1"],["203.0.113.5",47002,"198.51.100.74",18080,"wan2"]]' "$work/paths" >/dev/null
sleep 6
src nft -j list set inet wb_test path4 | jq -e '[.nftables[].set.elem[]?] | length==0' >/dev/null
echo 'source, SNAT, egress, receive and expiry: OK'
