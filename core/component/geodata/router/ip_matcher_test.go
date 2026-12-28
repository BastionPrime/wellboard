package router

import (
	"math/rand"
	"net/netip"
	"testing"

	"github.com/metacubex/mihomo/component/cidr"
)

func geoCIDR(s string) *CIDR {
	p := netip.MustParsePrefix(s)
	return &CIDR{Ip: p.Addr().AsSlice(), Prefix: uint32(p.Bits())}
}

func referenceIPSet(t testing.TB, list []*CIDR) *cidr.IpCidrSet {
	t.Helper()
	set := cidr.NewIpCidrSet()
	for _, c := range list {
		a, ok := netip.AddrFromSlice(c.Ip)
		if !ok || set.AddIpCidr(netip.PrefixFrom(a, int(c.Prefix))) != nil {
			t.Fatal("invalid fixture")
		}
	}
	if err := set.Merge(); err != nil {
		t.Fatal(err)
	}
	return set
}

func compareGeoIPs(t *testing.T, list []*CIDR, probes []netip.Addr) {
	t.Helper()
	want := referenceIPSet(t, list)
	got, err := NewGeoIPMatcher(list)
	if err != nil || got.Count() != len(list) {
		t.Fatal("count or load", err)
	}
	for _, addr := range probes {
		if got.Match(addr) != want.IsContain(addr) || NewNotIpMatcherGroup(got).Match(addr) == want.IsContain(addr) {
			t.Fatalf("matcher differs on %s", addr)
		}
	}
}

func TestGeoIPMatcherBoundaries(t *testing.T) {
	probes := []netip.Addr{{}}
	for _, ip := range []string{"0.0.0.0", "9.255.255.255", "10.0.0.0", "10.1.1.1", "10.255.255.255", "11.0.0.0", "11.0.0.1", "11.0.0.2", "11.0.0.3", "11.0.0.4", "255.255.255.255", "::", "::1", "::ffff:10.1.1.1", "::ffff:10.2.1.1", "2001:db8::", "2001:db8:ffff:ffff:ffff:ffff:ffff:ffff", "2001:db9::", "fe80::1%test", "ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff"} {
		probes = append(probes, netip.MustParseAddr(ip))
	}
	for _, prefixes := range [][]string{
		nil, {"0.0.0.0/0"}, {"::/0"}, {"::/0", "0.0.0.0/0"},
		{"10.0.0.0/9", "10.0.0.0/8", "10.1.1.1/32", "10.0.0.0/8", "11.0.0.0/31", "11.0.0.3/32"},
		{"255.255.255.255/32", "0.0.0.0/32", "10.1.1.1/8", "2001:db8::1/32", "fe80::1/128", "::/128"},
		{"::ffff:10.1.1.1/112", "10.0.0.0/32", "2001:db8::/64", "2001:db8::/32", "ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff/128"},
	} {
		var list []*CIDR
		for _, prefix := range prefixes {
			list = append(list, geoCIDR(prefix))
		}
		compareGeoIPs(t, list, probes)
	}
	for _, c := range []*CIDR{{Ip: []byte{1}}, {Ip: make([]byte, 4), Prefix: 33}, {Ip: make([]byte, 16), Prefix: 129}, {Ip: make([]byte, 4), Prefix: ^uint32(0)}} {
		if _, err := NewGeoIPMatcher([]*CIDR{geoCIDR("10.0.0.0/8"), c}); err == nil {
			t.Fatal("accepted invalid address or prefix")
		}
	}
}

func TestGeoIPMatcherMixed(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	var list []*CIDR
	var probes []netip.Addr
	for i := 0; i < 8192; i++ {
		length := 4
		if i%3 == 0 {
			length = 16
		}
		ip := make([]byte, length)
		rng.Read(ip)
		a, _ := netip.AddrFromSlice(ip)
		bits := 13 + rng.Intn(length*8-12)
		p := netip.PrefixFrom(a, bits).Masked()
		list = append(list, &CIDR{Ip: ip, Prefix: uint32(bits)})
		probes = append(probes, a, p.Addr(), p.Addr().Prev(), a.Next(), a.WithZone("lo"))
	}
	compareGeoIPs(t, list, probes)
}

func BenchmarkGeoIPMatcherLarge(b *testing.B) {
	for _, order := range []string{"ordered", "shuffled"} {
		b.Run(order, func(b *testing.B) {
			const size = 146127
			list := make([]*CIDR, size)
			for i := range list {
				j := uint32(2 * i)
				list[i] = &CIDR{Ip: []byte{10, byte(j >> 16), byte(j >> 8), byte(j)}, Prefix: 32}
				if i >= 110000 {
					list[i] = &CIDR{Ip: []byte{0x20, 1, 0x0d, 0xb8, byte(j >> 16), byte(j >> 8), byte(j), 0, 0, 0, 0, 0, 0, 0, 0, 0}, Prefix: 56}
				}
			}
			if order == "shuffled" {
				rand.New(rand.NewSource(42)).Shuffle(len(list), func(i, j int) { list[i], list[j] = list[j], list[i] })
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				matcher, err := NewGeoIPMatcher(list)
				if err != nil || matcher.Count() != size || !matcher.Match(netip.MustParseAddr("10.0.0.2")) || matcher.Match(netip.MustParseAddr("10.0.0.1")) {
					b.Fatal("failed large lookup")
				}
			}
		})
	}
}
