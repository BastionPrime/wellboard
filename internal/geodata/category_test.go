package geodata

import (
	"net/netip"
	"testing"

	"github.com/metacubex/mihomo/component/geodata/router"
	"google.golang.org/protobuf/proto"
)

func TestCategoryMatchers(t *testing.T) {
	encode := func(v proto.Message) []byte {
		t.Helper()
		b, e := proto.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	site := &router.GeoSite{CountryCode: "CATEGORY-RU", Domain: []*router.Domain{
		{Type: router.Domain_Full, Value: "one.test"}, {Type: router.Domain_Domain, Value: "tree.test"},
		{Type: router.Domain_Plain, Value: "needle"}, {Type: router.Domain_Regex, Value: `^abc[0-9]+\.test$`}}}
	sites := encode(&router.GeoSiteList{Entry: []*router.GeoSite{{CountryCode: "OTHER"}, site}})
	m, err := SiteMatcher(sites, "category-ru")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"one.test": true, "www.one.test": false, "tree.test": true, "www.tree.test": true, "notree.test": false, "aneedle.test": true, "abc34.test": true, "abc.test": false} {
		if m.ApplyDomain(name) != want {
			t.Error(name)
		}
	}
	if _, err := SiteMatcher(sites, "google"); err != ErrBadTag {
		t.Fatal(err)
	}
	if _, err := SiteMatcher(append(sites, 0x0a, 0xff), "category-ru"); err == nil {
		t.Fatal("truncated database")
	}
	if _, err := SiteMatcher(append(sites, sites...), "category-ru"); err == nil {
		t.Fatal("duplicate category")
	}
	site.Domain[0].Type = 99
	if _, err := SiteMatcher(encode(&router.GeoSiteList{Entry: []*router.GeoSite{site}}), "category-ru"); err == nil {
		t.Fatal("unknown domain kind")
	}
	group := &router.GeoIP{CountryCode: "PRIVATE", Cidr: []*router.CIDR{{Ip: []byte{10, 0, 0, 0}, Prefix: 8}, {Ip: netip.MustParseAddr("fd00::").AsSlice(), Prefix: 8}}}
	ips := func() []byte { return encode(&router.GeoIPList{Entry: []*router.GeoIP{group}}) }
	ip, err := IPMatcher(ips(), "private")
	if err != nil {
		t.Fatal(err)
	}
	for addr, want := range map[string]bool{"10.1.1.1": true, "11.1.1.1": false, "fd01::1": true, "2001:db8::1": false} {
		if ip.Match(netip.MustParseAddr(addr)) != want {
			t.Error(addr)
		}
	}
	group.Cidr[0].Prefix = 33
	if _, err := IPMatcher(ips(), "private"); err == nil {
		t.Fatal("invalid IPv4 prefix")
	}
}
