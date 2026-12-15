package routing_test

import (
	"encoding/json"
	. "github.com/wellboard/wellboard/internal/routing"
	"net/netip"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	b, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestGolden183(t *testing.T) {
	type row struct {
		Domain, Rule string
		Action       Action
	}
	var g struct {
		PC1 []row
		PC2 row
	}
	data, err := os.ReadFile("../../test/golden/routing/acceptance-18.3.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(data, &g); err != nil || len(g.PC1) != 5 {
		t.Fatal("invalid fixture", err)
	}
	profile, inv, s := acceptance(t)
	c := CompileV0(profile, inv, s)
	s.Services = nil
	other := CompileV0(profile, inv, s)
	if len(c.Errors) > 0 || !reflect.DeepEqual(mustJSON(t, c), mustJSON(t, other)) {
		t.Fatal("unstable profile compilation", c.Errors, other.Errors)
	}
	count := 0
	pre := c.NetworkPlan.PreRouting
	if len(pre) != 1 || !pre[0].SkipFakeIP || c.RuleMap[pre[0].ID] != g.PC2.Rule {
		t.Fatal(pre)
	}
	for _, proto := range []string{"tcp", "udp"} {
		for family, ip := range []string{"192.0.2.1", "2001:db8::1"} {
			for _, test := range g.PC1 {
				for id, want := range map[string]row{"pc1": test, "pc2": g.PC2} {
					f := Flow{Source: inv[id].Addresses[family], MAC: inv[id].MACs[0], Domain: test.Domain, IP: netip.MustParseAddr(ip), Protocol: proto, DstPort: 443}
					count++
					if f.Source.BitLen() != f.IP.BitLen() {
						t.Fatal(f)
					}
					if d := c.Simulate(f); !reflect.DeepEqual(d, other.Simulate(f)) || d.RuleID != want.Rule || d.Action != want.Action {
						t.Errorf("%+v: got %+v want %+v", f, d, want)
					}
				}
			}
		}
	}
	if count != 40 {
		t.Fatal(count)
	}
}

// Snapshot of WB-03 contracts/fixtures/acceptance-profile.json; set WB03_PROFILE
// in integration runs to detect drift from the sibling checkout.
func acceptance(t *testing.T) ([]byte, Inventory, Sources) {
	t.Helper()
	data, err := os.ReadFile("testdata/acceptance-profile.json")
	if err != nil {
		t.Fatal(err)
	}
	if path := os.Getenv("WB03_PROFILE"); path != "" {
		live, err := os.ReadFile(path)
		if err != nil || !reflect.DeepEqual(data, live) {
			t.Fatal("WB-03 fixture drift", err)
		}
		data = live
	}
	_, inv, s := scenario()
	for id, ip := range map[string]string{"pc1": "2001:db8:1::11", "pc2": "2001:db8:1::12"} {
		d := inv[id]
		d.Addresses = append(d.Addresses, netip.MustParseAddr(ip))
		inv[id] = d
	}
	s.Servers["uk"] = Endpoint{Available: true}
	return data, inv, s
}

func TestPositionGroupRestore(t *testing.T) {
	_, inv, s := scenario()
	p := Profile{Default: direct, Rules: []Rule{
		{ID: "a", Stage: User, Priority: 10, Position: 2, When: Is("group", "home"), Action: direct},
		{ID: "z", Stage: User, Priority: 10, Position: 1, When: Is("group", "work"), Action: vpn("de"), Failover: []Action{block}},
	}}
	first := valid(t, p, inv, s)
	if !strings.Contains(strings.Join(first.Warnings, " "), "a: unreachable after z") {
		t.Fatal(first.Warnings)
	}
	expected := mustJSON(t, first)
	data := mustJSON(t, p)
	var restored Profile
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	slices.Reverse(restored.Rules)
	for _, profile := range []Profile{p, restored} {
		c := valid(t, profile, inv, s)
		b := mustJSON(t, c)
		if string(b) != string(expected) || c.Simulate(Flow{Device: "pc1"}).RuleID != "z" {
			t.Fatal("unstable tie")
		}
	}
	inv["pc1"].MACs[0] = "02:00:00:00:00:03"
	p.Rules[1].Failover[0] = direct
	if d := first.Simulate(Flow{Device: "pc1", MAC: "02:00:00:00:00:01"}); d.Action != vpn("de") || d.Failover[0] != block {
		t.Fatal(d)
	}
}
func TestOrderedGroupAndCountry(t *testing.T) {
	_, i, s := scenario()
	s.Servers["de"] = Endpoint{Country: "DE"}
	s.Groups = map[string]Pool{"spare": {Ordered: true, Members: []string{"de", "nl"}}}
	backup := Action{Group, "spare"}
	p := Profile{Default: vpn("de"), DefaultFailover: []Action{backup, block}}
	if c := Compile(p, i, s); len(c.Errors) == 0 {
		t.Fatal("hidden cycle")
	}
	p.Default = Action{GeoAuto, "world"}
	s.Geo = map[string]Geography{"world": {Unknown: direct, Routes: map[string]Action{"FI": vpn("fi")}}}
	ip := netip.MustParseAddr("192.0.2.1")
	s.GeoIP = map[netip.Prefix]string{netip.MustParsePrefix("192.0.2.0/24"): "FR"}
	c := valid(t, p, i, s)
	if d := c.Simulate(Flow{IP: ip}); d.Action != vpn("nl") || d.Available {
		t.Fatal(d)
	}
	if d := c.Simulate(Flow{IP: netip.MustParseAddr("203.0.113.1")}); d.Action != direct {
		t.Fatal(d)
	}
	s.GeoIP[netip.MustParsePrefix("192.0.2.1/24")] = "DE"
	if c := Compile(p, i, s); len(c.Errors) == 0 || len(c.CoreConfig.Rules) != 0 {
		t.Fatal("invalid snapshot accepted")
	}
}
func TestUnknownNested(t *testing.T) {
	_, inv, s := scenario()
	p := Profile{Default: block, Rules: []Rule{{ID: "except", Stage: Exception, Action: direct, When: Not(Or(Is("domain", "example.org"), Is("protocol", "udp")))}}}
	c := valid(t, p, inv, s)
	if d := c.Simulate(Flow{Protocol: "tcp", UnknownReason: "ECH"}); d.Action != block || len(d.Warnings) == 0 {
		t.Fatal(d)
	}
	if d := c.Simulate(Flow{Protocol: "tcp", Domain: "other.test"}); d.Action != direct {
		t.Fatal(d)
	}
}
