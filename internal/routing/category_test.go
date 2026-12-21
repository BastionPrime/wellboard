package routing_test

import (
	geo "github.com/metacubex/mihomo/component/geodata"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/rules"
	"github.com/metacubex/mihomo/rules/common"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/metacubex/mihomo/component/geodata/router"
	"github.com/wellboard/wellboard/internal/geodata"
	. "github.com/wellboard/wellboard/internal/routing"
	"google.golang.org/protobuf/proto"
)

func TestDATCategoryRouting(t *testing.T) {
	encode := func(v proto.Message) []byte {
		t.Helper()
		b, err := proto.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	sites := encode(&router.GeoSiteList{Entry: []*router.GeoSite{{CountryCode: "MEDIA", Domain: []*router.Domain{{Type: router.Domain_Full, Value: "one.test"}, {Type: router.Domain_Domain, Value: "tree.test"}}}}})
	ips := encode(&router.GeoIPList{Entry: []*router.GeoIP{{CountryCode: "LAB-NET", Cidr: []*router.CIDR{{Ip: []byte{192, 0, 2, 0}, Prefix: 24}}}}})
	site, err := geodata.SiteMatcher(sites, "media")
	if err != nil {
		t.Fatal(err)
	}
	ip, err := geodata.IPMatcher(ips, "lab-net")
	if err != nil {
		t.Fatal(err)
	}
	s := Sources{SiteCategories: map[string]func(string) bool{"media": site.ApplyDomain}, IPCategories: map[string]func(netip.Addr) bool{"lab-net": ip.Match}}
	p := Profile{Default: block, Rules: []Rule{{ID: "allow", Stage: User, Action: direct, When: And(Is("geoip", "LAB-NET"), Is("geosite", "media"))}}}
	c := valid(t, p, nil, s)
	lines := strings.Join(c.CoreConfig.Rules, "\n")
	if !strings.Contains(lines, "GEOIP,LAB-NET") || !strings.Contains(lines, "GEOSITE,media") {
		t.Fatal(lines)
	}
	delete(s.IPCategories, "lab-net")
	if len(Compile(p, nil, s).Errors) == 0 {
		t.Fatal("missing IP category")
	}
	s.IPCategories["lab-net"] = ip.Match
	delete(s.SiteCategories, "media")
	if len(Compile(p, nil, s).Errors) == 0 {
		t.Fatal("missing site category")
	}
	s.IPCategories["lab-net"] = nil
	for _, tc := range []struct {
		host, addr string
		want       Action
	}{
		{"one.test", "192.0.2.1", direct}, {"www.one.test", "192.0.2.1", block}, {"www.tree.test", "192.0.2.1", direct}, {"tree.test", "198.51.100.1", block}, {"one.test", "", block},
	} {
		a, _ := netip.ParseAddr(tc.addr)
		d := c.Simulate(Flow{Domain: tc.host, IP: a, Protocol: "TCP", DstPort: 443})
		if d.Action != tc.want {
			t.Errorf("%+v: %+v", tc, d)
		}
	}
}

func TestGeoNoResolve(t *testing.T) {
	dir := t.TempDir()
	prev := geo.GeodataMode()
	C.SetManagedGeoDir(dir)
	geo.SetGeodataMode(true)
	t.Cleanup(func() { geo.ClearGeoIPCache(); C.SetManagedGeoDir(""); geo.SetGeodataMode(prev) })
	data, err := proto.Marshal(&router.GeoIPList{Entry: []*router.GeoIP{{CountryCode: "PRIVATE", Cidr: []*router.CIDR{{Ip: []byte{10, 0, 0, 0}, Prefix: 8}}}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "GeoIP.dat"), data, 0600); err != nil {
		t.Fatal(err)
	}
	matcher, err := geodata.IPMatcher(data, "private")
	if err != nil {
		t.Fatal(err)
	}
	s := Sources{IPCategories: map[string]func(netip.Addr) bool{"private": matcher.Match}}
	p := Profile{Default: block, Rules: []Rule{{ID: "local", Stage: User, Action: direct, When: Is("geoip_no_resolve", "PRIVATE")}}}
	c := valid(t, p, nil, s)
	raw := c.CoreConfig.Rules[0]
	tp, body, target, params := common.ParseRulePayload(raw, true)
	r, err := rules.ParseRule(tp, body, target, params, nil)
	if err != nil {
		t.Fatal(raw, err)
	}
	for _, tc := range []struct {
		addr string
		want bool
	}{{"", false}, {"10.1.1.1", true}, {"192.0.2.1", false}} {
		ip, _ := netip.ParseAddr(tc.addr)
		calls := 0
		ok, _ := r.Match(&C.Metadata{Host: "one.test", DstIP: ip}, C.RuleMatchHelper{ResolveIP: func() { calls++ }})
		got := c.Simulate(Flow{Domain: "one.test", IP: ip, Protocol: "TCP", DstPort: 443})
		if calls != 0 || ok != tc.want || (got.Action == direct) != tc.want || (!tc.want && got.RuleID != "default") {
			t.Fatal(tc, raw, calls, ok, got)
		}
	}
}

func TestProcessNameRouting(t *testing.T) {
	p := Profile{Default: block, Rules: []Rule{{ID: "local", Stage: User, Action: direct, When: Is("process_name", "bittorrent")}}}
	c := valid(t, p, nil, Sources{})
	raw := c.CoreConfig.Rules[0]
	tp, body, target, params := common.ParseRulePayload(raw, true)
	r, err := rules.ParseRule(tp, body, target, params, nil)
	if err != nil {
		t.Fatal(raw, err)
	}
	for _, tc := range []struct {
		name string
		want bool
	}{{"", false}, {"BitTorrent", true}, {"bittorrent-helper", false}, {"other", false}} {
		md := &C.Metadata{}
		ok, _ := r.Match(md, C.RuleMatchHelper{FindProcess: func() { md.Process = tc.name }})
		got := c.Simulate(Flow{Process: tc.name, Protocol: "TCP", DstPort: 443})
		if ok != tc.want || (got.Action == direct) != tc.want || (!tc.want && got.RuleID != "default") {
			t.Fatal(tc, raw, ok, got)
		}
	}
}

func TestCIDRWithoutDNS(t *testing.T) {
	for _, tc := range []struct{ prefix, inside, outside string }{{"192.0.2.0/24", "192.0.2.1", "203.0.113.1"}, {"2001:db8::/32", "2001:db8::1", "2001:db9::1"}} {
		p := Profile{Default: block, Rules: []Rule{{ID: "local", Stage: User, Action: direct, When: Is("cidr_no_resolve", tc.prefix)}}}
		c := valid(t, p, nil, Sources{})
		raw := c.CoreConfig.Rules[0]
		tp, body, target, params := common.ParseRulePayload(raw, true)
		r, err := rules.ParseRule(tp, body, target, params, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, addr := range []string{tc.inside, tc.outside, ""} {
			ip, _ := netip.ParseAddr(addr)
			calls := 0
			ok, _ := r.Match(&C.Metadata{Host: "example.org", DstIP: ip}, C.RuleMatchHelper{ResolveIP: func() { calls++ }})
			got := c.Simulate(Flow{Domain: "example.org", IP: ip, Protocol: "TCP", DstPort: 443})
			if calls != 0 || ok != (addr == tc.inside) || (got.Action == direct) != ok {
				t.Fatal(tc.prefix, addr, raw, calls, got)
			}
		}
	}
}
