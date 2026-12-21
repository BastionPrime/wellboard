package profilecmd

import (
	"bytes"
	"github.com/metacubex/mihomo/component/geodata"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/log"
	"net/netip"
	"os"
	"path/filepath"
	"testing"

	"github.com/metacubex/mihomo/component/geodata/router"
	"github.com/wellboard/wellboard/internal/apply"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/routing"
	"google.golang.org/protobuf/proto"
)

func TestLocalCategories(t *testing.T) {
	h, _ := fixture(t)
	p := model.Profile{ID: "lab", SchemaVersion: 1, Revision: 1, DefaultAction: model.RouteAction{Kind: "BLOCK"}, Rules: []model.Rule{{ID: "selected", Name: "Selected", Enabled: true, Priority: 1, Action: model.RouteAction{Kind: "DIRECT"}, Failure: model.FailurePolicy{Kind: "BLOCK"}, Condition: &model.Condition{Op: "AND", Children: []model.Condition{{Op: "geoip", Value: "DE"}, {Op: "geosite", Value: "Media"}}}}}}
	compile := func() (routing.CompileResult, error) {
		raw := encode(t, p)
		var parsed model.Profile
		if !model.StrictJSON(raw, &parsed) || parsed.Validate() != nil {
			t.Fatal("invalid fixture")
		}
		pins, err := h.resolve(parsed)
		if err != nil {
			return routing.CompileResult{}, err
		}
		return h.compile(parsed, apply.Plan{Profile: raw, Sources: pins})
	}
	put := func(name string, v proto.Message) {
		t.Helper()
		b, err := proto.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(h.current, name), string(b))
	}
	if _, err := compile(); err == nil {
		t.Fatal("missing databases")
	}
	put("GeoIP.dat", &router.GeoIPList{Entry: []*router.GeoIP{{CountryCode: "DE", Cidr: []*router.CIDR{{Ip: []byte{192, 0, 2, 0}, Prefix: 24}}}}})
	if _, err := compile(); err == nil {
		t.Fatal("missing site")
	}
	put("GeoSite.dat", &router.GeoSiteList{Entry: []*router.GeoSite{{CountryCode: "MEDIA", Domain: []*router.Domain{{Type: router.Domain_Full, Value: "one.test"}}}}})
	oldMode, oldLevel := geodata.GeodataMode(), log.Level()
	configureGeo(h.current)
	t.Cleanup(func() {
		geodata.ClearGeoIPCache()
		geodata.ClearGeoSiteCache()
		C.SetManagedGeoDir("")
		geodata.SetGeodataMode(oldMode)
		log.SetLevel(oldLevel)
	})
	ipData, siteData := read(t, C.Path.GeoIP()), read(t, C.Path.GeoSite())
	raw := encode(t, p)
	call(t, h, "validate", raw, true)
	call(t, h, "compile", encode(t, apply.Plan{Profile: raw, Sources: map[string]string{}}), false)
	var plan apply.Plan
	if !model.StrictJSON(call(t, h, "resolve", raw, true), &plan) || len(plan.Sources) != 2 {
		t.Fatal("missing category pins")
	}
	plan.Profile = raw
	call(t, h, "compile", encode(t, plan), true)
	if !bytes.Equal(ipData, read(t, C.Path.GeoIP())) || !bytes.Equal(siteData, read(t, C.Path.GeoSite())) {
		t.Fatal("database modified")
	}
	c, err := compile()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ host, ip, want string }{{"one.test", "192.0.2.3", "DIRECT"}, {"www.one.test", "192.0.2.3", "BLOCK"}, {"one.test", "198.51.100.1", "BLOCK"}} {
		d := c.Simulate(routing.Flow{Domain: tc.host, IP: netip.MustParseAddr(tc.ip), Protocol: "TCP", DstPort: 443})
		if d.Action.Kind != tc.want {
			t.Fatal(tc, d)
		}
	}
	p.Rules[0].Condition.Children[1].Value = "absent"
	if _, err := compile(); err == nil {
		t.Fatal("missing category")
	}
	p.Rules[0].Condition.Children[1].Value = "Media"
	path := filepath.Join(h.current, "GeoSite.dat")
	put("GeoSite.dat", &router.GeoSiteList{Entry: []*router.GeoSite{{CountryCode: "MEDIA", Domain: []*router.Domain{{Type: router.Domain_Full, Value: "two.test"}}}}})
	put("GeoIP.dat", &router.GeoIPList{Entry: []*router.GeoIP{{CountryCode: "DE", Cidr: []*router.CIDR{{Ip: []byte{198, 51, 100, 0}, Prefix: 24}}}}})
	var next apply.Plan
	if !model.StrictJSON(call(t, h, "resolve", raw, true), &next) || next.Sources[ipPin] == plan.Sources[ipPin] || next.Sources[sitePin] == plan.Sources[sitePin] {
		t.Fatal("snapshot not advanced")
	}
	next.Profile = raw
	for _, tc := range []struct {
		plan     apply.Plan
		host, ip string
	}{{plan, "one.test", "192.0.2.3"}, {next, "two.test", "198.51.100.1"}} {
		result, err := h.compile(p, tc.plan)
		if err != nil {
			t.Fatal(err)
		}
		for _, host := range []string{"one.test", "two.test"} {
			for _, ip := range []string{"192.0.2.3", "198.51.100.1"} {
				got := result.Simulate(routing.Flow{Domain: host, IP: netip.MustParseAddr(ip), Protocol: "TCP", DstPort: 443})
				want := "BLOCK"
				if host == tc.host && ip == tc.ip {
					want = "DIRECT"
				}
				if got.Action.Kind != want {
					t.Errorf("snapshot %s %s: %s %s got %s want %s", tc.host, tc.ip, host, ip, got.Action.Kind, want)
				}
			}
		}
	}
	write(t, path, "broken")
	restored, err := h.compile(p, plan)
	if err != nil {
		t.Fatal(err)
	}
	flow := routing.Flow{Domain: "one.test", IP: netip.MustParseAddr("192.0.2.3"), Protocol: "TCP", DstPort: 443}
	if restored.Simulate(flow).Action.Kind != "DIRECT" {
		t.Fatal("lost previous generation")
	}
	write(t, filepath.Join(h.vault, plan.Sources[sitePin]), "bad snapshot")
	if _, err := h.compile(p, plan); err == nil {
		t.Fatal("accepted corrupt pinned category")
	}
	call(t, h, "validate", raw, false)
	if string(read(t, path)) != "broken" {
		t.Fatal("invalid database replaced")
	}
	write(t, path, string(siteData))
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path+".old", path); err != nil {
		t.Fatal(err)
	}
	if _, err := compile(); err == nil {
		t.Fatal("accepted symlink")
	}
	p.Rules[0].Enabled = false
	if _, err := compile(); err != nil {
		t.Fatal(err)
	}
}
