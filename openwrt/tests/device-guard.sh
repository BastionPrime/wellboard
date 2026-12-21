#!/bin/sh
set -eu
root=$(cd "$(dirname "$0")/../.." && pwd)
lib=$root/openwrt/files/usr/share/wellboard
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

jq '.bypass={pc2:"02:00:00:00:00:01"} + {} | .redirect=7894' "$root/openwrt/tests/plan.json" >"$tmp/site"
contract=$root/openwrt/tests/plan-v0.json
resolve() { jq -L "$lib" -e --slurpfile site "$tmp/site" -f "$lib/plan.jq" "$1"; }
render() { jq -r --argjson guard "$1" --argjson one null --argjson two null -f "$lib/rules.jq" "$2"; }

resolve "$contract" >"$tmp/legacy"
jq '.device_guards=[]' "$contract" >"$tmp/input"
resolve "$tmp/input" >"$tmp/empty"
render false "$tmp/legacy" >"$tmp/legacy.nft"
render false "$tmp/empty" >"$tmp/empty.nft"
cmp "$tmp/legacy.nft" "$tmp/empty.nft"
if grep -q device_guard "$tmp/legacy.nft"; then exit 1; fi

jq '.device_guards=[{mac:"02:00:00:00:00:01",ipv4:"192.168.1.107"},{mac:"02:00:00:00:00:02"} ]' "$contract" >"$tmp/input"
resolve "$tmp/input" >"$tmp/plan"
resolve "$tmp/plan" >"$tmp/reloaded"
cmp "$tmp/plan" "$tmp/reloaded"
for guard in true false; do
    render "$guard" "$tmp/plan" >"$tmp/rules"
    sed -n '/^chain device_guard {$/,/^}$/p' "$tmp/rules" >"$tmp/chain"
    diff -u "$tmp/chain" - <<'RULES'
chain device_guard {
fib daddr type { broadcast, multicast, local } return
ip6 daddr { fe80::/10, ff00::/8 } return
ether saddr 02:00:00:00:00:01 ip saddr != 192.168.1.107 counter drop
ip saddr 192.168.1.107 ether saddr != 02:00:00:00:00:01 counter drop
ether saddr 02:00:00:00:00:01 meta nfproto ipv6 counter drop
ether saddr 02:00:00:00:00:02 meta nfproto ipv4 counter drop
ether saddr 02:00:00:00:00:02 meta nfproto ipv6 counter drop
}
RULES
    sed -n '/^chain ingress {/,/^}$/p' "$tmp/rules" | sed -n '2,5p' >"$tmp/ingress"
    diff -u "$tmp/ingress" - <<'RULES'
iifname != { "br-lan" } return
jump device_guard
ether saddr { 02:00:00:00:00:01 } counter return
fib daddr type { broadcast, multicast } return
RULES
    if [ "$guard" = true ]; then
        if grep -Eq 'tproxy to|^chain redirect_in' "$tmp/rules"; then exit 1; fi
    else
        grep -q 'tproxy to' "$tmp/rules"
        grep -q '^chain redirect_in' "$tmp/rules"
    fi
done

for change in     '.device_guards=null'     '.device_guards={}'     '.device_guards[0].mac="01:00:00:00:00:01"'     '.device_guards[0].mac="00:00:00:00:00:00"'     '.device_guards[0].mac="02:00:00:00:00:0A"'     '.device_guards[0].mac+="\n"'     '.device_guards[0].ipv4=null'     '.device_guards[0].ipv4="192.168.01.107"'     '.device_guards[0].ipv4="192.168.1.256"'     '.device_guards[0].ipv4="192.168.1.107/32"'     '.device_guards[0].ipv4+="\u0000"'     '.device_guards[0].other=true'     'del(.device_guards[0].mac)'     '.device_guards[1].mac=.device_guards[0].mac'     '.device_guards[1].ipv4=.device_guards[0].ipv4'; do
    jq "$change" "$tmp/input" >"$tmp/bad"
    if resolve "$tmp/bad" > /dev/null 2>&1; then
        echo "accepted invalid device guard: $change" >&2
        exit 1
    fi
done

echo 'device-guard: checks passed'
