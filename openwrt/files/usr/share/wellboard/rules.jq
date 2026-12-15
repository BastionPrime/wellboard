def names: map(@json)|join(", ");
def bypass:
  if .bypass==[] then empty else "ether saddr { \(.bypass|join(", ")) } counter return" end;
def mesh:
  if .mode=="exact" then "mark 0x64" else "mark & 0xff == 0x64" end;
def intercept($port;$match):
  "\($match) tproxy to :\($port) meta mark set meta mark | 0x10000 counter accept",
  "\($match) counter drop";
# Adapted from OpenWrt-nikki 2f47af5 hijack.ut (GPL-3.0): classify
# before dstnat, including established flows; only NAT the first packet.
def natmark($match): "\($match) meta mark set meta mark | 0x30000 counter accept";
def pin($mark;$dev):
  "meta mark & 0xf0000 != \($mark) return",
  (if $dev!=null and $dev.up and ($dev.index>0) and ((.mesh+.lan+["lo"])|index($dev.name)==null) then
    ($dev.addr[] | "oif \($dev.index) oifname \($dev.name|@json) \(if contains(":") then "ip6" else "ip" end) saddr \(.) return")
   else empty end),
  "counter drop", "}";
"add table inet wellboard",
"delete table inet wellboard",
"table inet wellboard {",
"comment \"wellboard:network:v1\"",
"chain ingress { type filter hook prerouting priority -105; policy accept;",
"iifname != { \(.lan|names) } return", bypass,
"fib daddr type { broadcast, multicast } return",
(if .dns!=0 then
   "fib daddr type local meta l4proto { tcp, udp } th dport 53 jump local_dns" else empty end),
"fib daddr type local return",
"ip6 daddr { fe80::/10, ff00::/8 } return",
"meta mark & 0xf0000 == 0 meta \(mesh) return",
"meta mark & 0xff == 0x64 counter drop",
"meta mark & 0xf0000 != 0 counter drop",
(if $guard or (.ipv6|not) then "meta nfproto ipv6 counter drop" else empty end),
(if $guard then "counter drop" else
   (if .dns!=0 then natmark("meta l4proto { tcp, udp } th dport 53") else empty end),
   (if .redirect then natmark("meta l4proto tcp") else empty end),
   intercept(.port;"meta l4proto { tcp, udp }"),"counter drop" end),
"}",
"chain local_dns {",
"meta mark & 0xf0000 != 0 counter drop",
(if (.ipv6|not) then "meta nfproto ipv6 counter drop" else empty end),
(if $guard or .dns==0 then "counter drop" else natmark("meta l4proto { tcp, udp }") end),
"}",
(if ($guard|not) and (.dns!=0 or .redirect) then
 "chain redirect_in { type nat hook prerouting priority -104; policy accept;",
 "iifname != { \(.lan|names) } return",
 "meta mark & 0xf0000 != 0x30000 return",
 (if .dns!=0 then "meta l4proto { tcp, udp } th dport 53 counter redirect to :\(.dns)" else empty end),
 (if .redirect then "meta l4proto tcp counter redirect to :\(.redirect)" else empty end),"}"
 else empty end),
"chain shield { type filter hook forward priority -10; policy accept;",
"iifname != { \(.lan|names) } return", bypass,
"meta \(mesh) oifname { \(.mesh|names) } return", "counter drop", "}",
"chain listener { type filter hook input priority -10; policy accept;",
"meta mark & 0xf0000 == 0x10000 iifname { \(.lan|names) } socket transparent 1 return",
(if $guard or (.dns==0 and .redirect==null) then empty else
 "iifname { \(.lan|names) } meta mark & 0xf0000 == 0x30000 ct status dnat meta l4proto { tcp, udp } th dport { \([.dns,.redirect]|map(select(.!=null and .!=0)|tostring)|join(", ")) } return" end),
"meta mark & 0x10000 != 0 counter drop",
"iifname != \"lo\" meta l4proto { tcp, udp } th dport \(.port) counter drop",
(if .redirect then "iifname != \"lo\" tcp dport \(.redirect) counter drop" else empty end),
(if .dns!=0 then "iifname != \"lo\" meta l4proto { tcp, udp } th dport \(.dns) counter drop" else empty end),"}",
"chain output { type filter hook output priority 250; policy accept;",
(if .mode=="exact" then "socket mark 0x64 meta mark != 0x64 counter drop" else "socket mark & 0xff == 0x64 meta mark & 0xff != 0x64 counter drop" end),
"socket mark & 0xf0000 == 0x60000 meta mark & 0xf0000 != 0x60000 counter drop",
"socket mark & 0xf0000 == 0xa0000 meta mark & 0xf0000 != 0xa0000 counter drop",
"meta mark & 0xff == 0x64 jump inferit",
"meta mark & 0xf0000 != { 0, 0x20000, 0x60000, 0xa0000 } counter drop",
"jump check1", "jump check2", "}",
"chain final_path { type filter hook postrouting priority 300; policy accept;",
"meta mark & 0xff == 0x64 jump inferit",
"meta mark & 0xf0000 == 0x60000 jump check1",
"meta mark & 0xf0000 == 0xa0000 jump check2", "}",
"chain inferit {",
(if .mode=="exact" then "meta mark != 0x64 counter drop" else "meta mark & 0xf0000 != { 0, 0x20000 } counter drop" end),
"oifname != { \(.mesh|names) } counter drop", "}",
"chain check1 {", pin("0x60000";$one),
"chain check2 {", pin("0xa0000";$two),
"}"
