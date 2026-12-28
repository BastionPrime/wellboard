package geodata

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"testing"

	"github.com/metacubex/mihomo/component/geodata/router"
	"google.golang.org/protobuf/proto"
)

func marshalBatchFixture(t testing.TB, data proto.Message) []byte {
	t.Helper()
	b, err := proto.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func batchSite(tag, domain string) *router.GeoSite {
	return &router.GeoSite{CountryCode: tag, Domain: []*router.Domain{{Type: router.Domain_Full, Value: domain}}}
}

func batchIP(tag, addr string, prefix uint32) *router.GeoIP {
	return &router.GeoIP{CountryCode: tag, Cidr: []*router.CIDR{{Ip: netip.MustParseAddr(addr).AsSlice(), Prefix: prefix}}}
}

func TestVisitCategoryMatchers(t *testing.T) {
	tags := []string{"bETA", "ALPHA"}
	siteDat := marshalBatchFixture(t, &router.GeoSiteList{Entry: []*router.GeoSite{
		batchSite("BETA", "beta.test"), {CountryCode: "OTHER"}, batchSite("Alpha", "alpha.test"),
	}})
	var names []string
	err := VisitSiteMatchers(siteDat, tags, func(tag string, m router.DomainMatcher) {
		names = append(names, tag)
		single, err := SiteMatcher(siteDat, strings.ToUpper(tag))
		if err != nil {
			t.Fatal(err)
		}
		for _, domain := range []string{"alpha.test", "beta.test", "www.alpha.test"} {
			if got := m.ApplyDomain(domain); got != (domain == tag+".test") || got != single.ApplyDomain(domain) {
				t.Errorf("%s: ApplyDomain(%q) = %t", tag, domain, got)
			}
		}
	})
	if err != nil || strings.Join(names, ",") != "alpha,beta" {
		t.Fatalf("sites: names = %v, err = %v", names, err)
	}

	ipDat := marshalBatchFixture(t, &router.GeoIPList{Entry: []*router.GeoIP{
		batchIP("Alpha", "10.0.0.0", 8), {CountryCode: "OTHER"}, batchIP("BETA", "2001:db8::", 32),
	}})
	names = nil
	err = VisitIPMatchers(ipDat, tags, func(tag string, m router.IPMatcher) {
		names = append(names, tag)
		single, err := IPMatcher(ipDat, strings.ToUpper(tag))
		if err != nil {
			t.Fatal(err)
		}
		for i, addr := range []netip.Addr{netip.MustParseAddr("10.1.2.3"), netip.MustParseAddr("2001:db8::1"), netip.MustParseAddr("11.1.2.3")} {
			want := (tag == "alpha" && i == 0) || (tag == "beta" && i == 1)
			if got := m.Match(addr); got != want || got != single.Match(addr) {
				t.Errorf("%s: Match(%s) = %t", tag, addr, got)
			}
		}
	})
	if err != nil || strings.Join(names, ",") != "alpha,beta" {
		t.Fatalf("IPs: names = %v, err = %v", names, err)
	}
}

func TestVisitCategoryMatchersRejectInvalid(t *testing.T) {
	alpha := batchSite("ALPHA", "alpha.test")
	beta := batchSite("BETA", "beta.test")
	sites := func(entries ...*router.GeoSite) []byte {
		return marshalBatchFixture(t, &router.GeoSiteList{Entry: entries})
	}
	good := sites(alpha, beta)
	tags := []string{"alpha", "beta"}
	for _, tc := range []struct {
		name string
		data []byte
		tags []string
		want error
	}{
		{"no tags", good, nil, ErrInvalidTag},
		{"invalid tag", good, []string{"alpha", "bad tag"}, ErrInvalidTag},
		{"missing tag", sites(alpha), tags, ErrBadTag},
		{"duplicate requested tag", good, []string{"alpha", "ALPHA"}, errCategory},
		{"duplicate record", sites(alpha, beta, batchSite("beta", "other.test")), tags, errCategory},
		{"truncated tail", append(sites(alpha, beta), 0x0a, 0xff), tags, errCategory},
		{"empty domain list", sites(alpha, &router.GeoSite{CountryCode: "BETA"}), tags, errCategory},
		{"empty domain", sites(alpha, batchSite("BETA", "")), tags, errCategory},
		{"invalid domain kind", sites(alpha, &router.GeoSite{CountryCode: "BETA", Domain: []*router.Domain{{Type: 99, Value: "beta.test"}}}), tags, errCategory},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := VisitSiteMatchers(tc.data, tc.tags, nil); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}

	badRegex := &router.GeoSite{CountryCode: "BETA", Domain: []*router.Domain{{Type: router.Domain_Regex, Value: "["}}}
	if err := VisitSiteMatchers(sites(alpha, badRegex), tags, nil); err == nil {
		t.Fatal("accepted invalid regex with nil visitor")
	}

	for _, tc := range []struct {
		name string
		beta *router.GeoIP
	}{
		{"empty CIDRs", &router.GeoIP{CountryCode: "BETA"}},
		{"reverse match", &router.GeoIP{CountryCode: "BETA", Cidr: batchIP("BETA", "10.0.0.0", 8).Cidr, ReverseMatch: true}},
		{"invalid address", &router.GeoIP{CountryCode: "BETA", Cidr: []*router.CIDR{{Ip: []byte{10, 0, 0}, Prefix: 8}}}},
		{"invalid prefix", batchIP("BETA", "10.0.0.0", 33)},
		{"host bits", batchIP("BETA", "10.1.0.0", 8)},
		{"mapped IPv6", batchIP("BETA", "::ffff:10.0.0.0", 104)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := marshalBatchFixture(t, &router.GeoIPList{Entry: []*router.GeoIP{batchIP("ALPHA", "10.0.0.0", 8), tc.beta}})
			if err := VisitIPMatchers(data, tags, nil); !errors.Is(err, errCategory) {
				t.Fatalf("err = %v, want %v", err, errCategory)
			}
		})
	}
}

func BenchmarkCategoryMatchers(b *testing.B) {
	const count = 90
	var sites router.GeoSiteList
	var ips router.GeoIPList
	tags := make([]string, 0, count)
	for i := 0; i < count; i++ {
		tag := fmt.Sprintf("TAG-%03d", i)
		tags = append(tags, strings.ToLower(tag))
		site := &router.GeoSite{CountryCode: tag}
		ip := &router.GeoIP{CountryCode: tag}
		for j := 0; j < 64; j++ {
			site.Domain = append(site.Domain, &router.Domain{Type: router.Domain_Full, Value: fmt.Sprintf("host-%d-%d.test", i, j)})
			ip.Cidr = append(ip.Cidr, &router.CIDR{Ip: []byte{10, byte(i), byte(j), 0}, Prefix: 24})
		}
		sites.Entry = append(sites.Entry, site)
		ips.Entry = append(ips.Entry, ip)
	}
	siteDat := marshalBatchFixture(b, &sites)
	ipDat := marshalBatchFixture(b, &ips)
	for _, tc := range []struct {
		name string
		run  func() error
	}{
		{"site/batch", func() error { return VisitSiteMatchers(siteDat, tags, nil) }},
		{"site/single", func() error {
			for _, tag := range tags {
				if _, err := SiteMatcher(siteDat, tag); err != nil {
					return err
				}
			}
			return nil
		}},
		{"ip/batch", func() error { return VisitIPMatchers(ipDat, tags, nil) }},
		{"ip/single", func() error {
			for _, tag := range tags {
				if _, err := IPMatcher(ipDat, tag); err != nil {
					return err
				}
			}
			return nil
		}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if err := tc.run(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
