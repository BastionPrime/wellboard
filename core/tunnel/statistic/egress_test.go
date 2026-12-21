package statistic

import (
	"context"
	"fmt"
	"github.com/metacubex/mihomo/common/utils"
	C "github.com/metacubex/mihomo/constant"
	"net/netip"
	"testing"
	"time"
)

func TestPathAgeAndAmbiguity(t *testing.T) {
	before := time.Now()
	key := pathKey{netip.MustParseAddrPort("203.0.113.5:47002"), netip.MustParseAddrPort("198.51.100.74:18080")}
	item := func(device string, expires int) string {
		return fmt.Sprintf(`{"elem":{"val":{"concat":["203.0.113.5",47002,"198.51.100.74",18080,%q]},"expires":%d}}`, device, expires)
	}
	parse := func(elements string) map[pathKey]pathSample {
		return parsePaths([]byte(`{"nftables":[{"metainfo":{}},{"set":{"family":"inet","table":"wellboard","name":"tcp_path4","size":1024,"timeout":8,"elem":[`+elements+`]}}]}`), "tcp_path4", before)
	}
	fresh := item("wan2", 7)
	for _, tc := range []struct {
		name, elems string
		age         int
		want        string
	}{
		{"established", fresh, 3, "wan2"}, {"reused", fresh, 1, ""}, {"rounded", fresh, 2, ""}, {"conflict", fresh + "," + item("wan1", 6), 4, ""}, {"expired", item("wan1", 0), 12, ""}, {"short ttl", item("wan2", 1), 10, ""}, {"invalid ttl", item("wan2", 9), 10, ""}, {"invalid name", item("a/b", 7), 4, ""}, {"empty", "", 12, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := parse(tc.elems)[key].after(before.Add(-time.Duration(tc.age) * time.Second))
			if got != tc.want {
				t.Fatal(got)
			}
		})
	}
	other := key
	other.local = netip.MustParseAddrPort("203.0.113.5:47003")
	if parse(fresh)[other].after(before.Add(-time.Minute)) != "" {
		t.Fatal("wrong port")
	}
}

func TestUDPPathEvidence(t *testing.T) {
	before := time.Now()
	start := before.Add(-4 * time.Second)
	peer := netip.MustParseAddrPort("203.0.113.2:18443")
	key := udpKey(47002, peer)
	item := func(src, dst, dev string, ttl int) string {
		return fmt.Sprintf(`{"elem":{"val":{"concat":[%q,47002,%q,18443,%q]},"expires":%d}}`, src, dst, dev, ttl)
	}
	parse := func(name, elems string) map[pathKey]pathSample {
		return parsePaths([]byte(fmt.Sprintf(`{"nftables":[{"set":{"family":"inet","table":"wellboard","name":%q,"size":1024,"timeout":8,"elem":[%s]}}]}`, name, elems)), name, before)
	}
	row := item("192.0.2.1", "203.0.113.2", "pppoe-wan", 7)
	if parse("udp_path4", row)[key].after(start) != "pppoe-wan" {
		t.Fatal("valid marked path missing")
	}
	for _, tc := range []struct {
		name, elems string
		k           pathKey
		since       time.Time
	}{
		{"udp_path4", row, key, before.Add(-time.Second)},
		{"udp_path4", item("192.0.2.1", "203.0.113.2", "eth1", 6), key, before.Add(-time.Minute)},
		{"udp_path4", row, udpKey(47003, peer), start},
		{"udp_path4", row, udpKey(47002, netip.MustParseAddrPort("203.0.113.2:18444")), start},
		{"udp_path4", row + "," + item("192.0.2.5", "203.0.113.2", "eth1", 7), key, start},
		{"udp_path4", row + "," + item("192.0.2.1", "203.0.113.2", "eth1", 6), key, start},
		{"udp_path4", item("192.0.2.1", "203.0.113.2", "lo", 7), key, start},
		{"tcp_path4", row, key, start}, {"udp_path6", row, key, start},
	} {
		if parse(tc.name, tc.elems)[tc.k].after(tc.since) != "" {
			t.Fatal("false attribution", tc)
		}
	}
	v6 := item("2001:db8::1", "2001:db8::2", "wan6", 8)
	if parse("udp_path6", v6)[udpKey(47002, netip.MustParseAddrPort("[2001:db8::2]:18443"))].after(start) != "wan6" {
		t.Fatal("IPv6 path missing")
	}
}

func TestUDPSharedTransportUnknown(t *testing.T) {
	m := new(Manager)
	peer := netip.MustParseAddrPort("203.0.113.2:18443")
	key := udpKey(47002, peer)
	add := func(port uint16) {
		info := &TrackerInfo{UUID: utils.NewUUIDV4(), transport: key, Start: time.Now().Add(-5 * time.Second), Chain: C.Chain{"vpn"}, RouteInfo: &C.RouteInfo{Revision: 1, ID: "example"}, Metadata: &C.Metadata{SrcIP: netip.MustParseAddr("192.0.2.9"), DstIP: netip.MustParseAddr("203.0.113.5"), SrcPort: port, DstPort: 443, NetWork: C.UDP}}
		m.Join(&udpTracker{TrackerInfo: info, manager: m})
	}
	calls := 0
	read := func(_ context.Context, name string) map[pathKey]pathSample {
		calls++
		if name != "udp_path4" {
			t.Fatal(name)
		}
		return map[pathKey]pathSample{key: {device: "eth1", oldest: time.Now().Add(-time.Second)}}
	}
	add(50100)
	one := m.connectionEvents(context.Background(), read)
	if len(one) != 1 || one[0].EgressInterface != "eth1" {
		t.Fatal(one)
	}
	add(50101)
	add(50102)
	rows := m.connectionEvents(context.Background(), read)
	if len(rows) != 3 || calls != 2 {
		t.Fatal(len(rows), calls)
	}
	for _, row := range rows {
		if row.EgressInterface != "" {
			t.Fatal("shared transport misattributed")
		}
	}
}
