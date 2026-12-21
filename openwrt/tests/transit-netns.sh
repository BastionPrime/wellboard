#!/bin/sh
set -eu
[ "$#" = 1 ] || exit 2
probe=$(realpath "$1")
cd "$(dirname "$0")"
exec unshare -n sh -es -- "$probe" <<'LAB'
[ -z "$(nft list tables)" ]
ip link set lo up
ip link add br-lan type veth peer name client
ip link set br-lan up
ip link set client up
ip addr add 192.0.2.1/24 dev br-lan
ip link add wan1 type dummy
ip link set wan1 up
ip addr add 203.0.113.2/24 dev wan1
sysctl -qw net.ipv4.ip_forward=1
nft add table inet fixture115
WB_TEST_TRANSIT_NETNS=1 "$1" -test.v -test.run '^TestTransitNetns104$'
LAB
