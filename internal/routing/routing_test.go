package routing_test

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wellboard/wellboard/internal/catalog"
	"github.com/wellboard/wellboard/internal/lan"
	. "github.com/wellboard/wellboard/internal/routing"
	"github.com/wellboard/wellboard/internal/templates"
)

var direct = Action{Kind: Direct}
var block = Action{Kind: Block}

func vpn(id string) Action { return Action{Kind: Server, Target: id} }
func scenario() (Profile, Inventory, Sources) {
	inv := Inventory{"pc1": {MACs: []string{"02:00:00:00:00:01"}, Groups: []string{"work", "home"}, Addresses: []netip.Addr{netip.MustParseAddr("192.168.1.1")}}, "pc2": {MACs: []string{"02:00:00:00:00:02"}, Addresses: []netip.Addr{netip.MustParseAddr("192.168.1.2")}}}
	src := Sources{Services: catalog.Services(), Servers: map[string]Endpoint{}}
	for _, id := range []string{"de", "nl", "fi", "de2", "fr"} {
		src.Servers[id] = Endpoint{Available: true, Country: id, WAN: "wan1"}
	}
	pc := Is("device", "pc1")
	return Profile{Default: direct, Rules: []Rule{
		{ID: "bypass", Stage: Exempt, When: Is("device", "pc2"), Action: Action{Kind: Bypass}},
		{ID: "exact", Stage: Exception, Priority: 10, When: And(pc, Is("domain", "www.youtube.com")), Action: vpn("fi")},
		{ID: "yt", Stage: User, Priority: 20, When: And(pc, Is("service", "youtube")), Action: vpn("de")},
		{ID: "nf", Stage: User, Priority: 30, When: And(pc, Is("service", "netflix")), Action: vpn("nl")},
	}}, inv, src
}
func valid(t *testing.T, p Profile, i Inventory, s Sources) CompileResult {
	t.Helper()
	c := Compile(p, i, s)
	if len(c.Errors) > 0 {
		t.Fatal(c.Errors)
	}
	return c
}
func TestAcceptance183(t *testing.T) {
	p, i, s := scenario()
	c := valid(t, p, i, s)
	if len(c.NetworkPlan.PreRouting) != 1 || !c.NetworkPlan.PreRouting[0].SkipFakeIP || len(c.RuleMap) != len(c.CoreConfig.Rules)+1 {
		t.Fatal(c.NetworkPlan)
	}
	for _, line := range c.CoreConfig.Rules {
		if strings.Contains(line, "192.168.1.2/") {
			t.Fatal(line)
		}
	}
	raw, _ := json.Marshal(p)
	var graph Profile
	if err := json.Unmarshal(raw, &graph); err != nil {
		t.Fatal(err)
	}
	slices.Reverse(graph.Rules)
	other := valid(t, graph, i, s)
	a, _ := json.Marshal(c)
	b, _ := json.Marshal(other)
	if string(a) != string(b) {
		t.Fatal("unstable round trip")
	}
	for _, proto := range []string{"tcp", "udp"} {
		for host, want := range map[string]Action{"www.YouTube.com.": vpn("fi"), "v.googlevideo.com": vpn("de"), "www.netflix.com": vpn("nl"), "notyoutube.com": direct, "": block} {
			f := Flow{Domain: host, Protocol: proto, DstPort: 443, Device: "pc1"}
			if d := c.Simulate(f); d.Action != want {
				t.Fatal(host, d)
			}
			f.Device = "pc2"
			if d := c.Simulate(f); d.Action.Kind != Bypass {
				t.Fatal(d)
			}
		}
	}
	s.Servers["de"] = Endpoint{}
	for _, backup := range []Action{block, vpn("fr"), direct} {
		p.Rules[2].Failover = []Action{backup}
		c = valid(t, p, i, s)
		d := c.Simulate(Flow{Device: "pc1", Domain: "googlevideo.com"})
		if d.Available || d.Action != backup || d.RuleID != "yt" {
			t.Fatal(d)
		}
		if c.Simulate(Flow{Device: "pc1", Domain: "netflix.com"}).Action != vpn("nl") {
			t.Fatal("failover leaked")
		}
	}
	s.Servers["de"] = Endpoint{Available: true}
	c = valid(t, p, i, s)
	if c.Simulate(Flow{Device: "pc1", Domain: "googlevideo.com"}).Action != vpn("de") {
		t.Fatal("recovery")
	}
}
func TestConditions(t *testing.T) {
	_, i, s := scenario()
	e := And(Conditions(map[string][]string{"protocol": {"udp"}, "dst-port": {"80", "440-444"}, "group": {"work"}}), Not(Is("domain", "other.test")))
	p := Profile{Default: direct, Rules: []Rule{{ID: "r", Stage: User, When: e, Action: vpn("fi")}}}
	c := valid(t, p, i, s)
	f := Flow{Device: "pc1", Protocol: "UDP", DstPort: 443}
	if d := c.Simulate(f); d.Action != block || len(d.Warnings) == 0 {
		t.Fatal(d)
	}
	f.Domain = "x.test"
	if c.Simulate(f).Action != vpn("fi") {
		t.Fatal("not")
	}
	f.Protocol = "tcp"
	f.Domain = ""
	if c.Simulate(f).Action != direct {
		t.Fatal("false AND unknown")
	}
	p.Rules[0].Failover = []Action{vpn("nl"), vpn("fi")}
	if c := Compile(p, i, s); len(c.Errors) == 0 || len(c.CoreConfig.Rules) > 0 {
		t.Fatal("accepted cycle")
	}
}
func TestGeo(t *testing.T) {
	_, i, s := scenario()
	s.GeoIP = map[netip.Prefix]string{netip.MustParsePrefix("2001:db8::/32"): "DE", netip.MustParsePrefix("2001:db8:1::/48"): "NL"}
	s.Groups = map[string]Pool{"pool": {Selected: "fi", Members: []string{"fi", "de"}}}
	s.Mesh = map[string]Endpoint{"inferit": {Available: true}}
	mesh := Action{Mesh, "inferit"}
	s.Geo = map[string]Geography{"auto": {Pool: "pool", Routes: map[string]Action{"NL": mesh}, Unknown: Action{Group, "pool"}}}
	c := valid(t, Profile{Default: Action{GeoAuto, "auto"}}, i, s)
	ds := c.SimulateAddresses(Flow{}, []netip.Addr{netip.MustParseAddr("2001:db8::1"), netip.MustParseAddr("2001:db8:1::1"), netip.MustParseAddr("192.0.2.1")})
	if ds[0].Action != vpn("de") || ds[1].Action != mesh || ds[2].Action != vpn("fi") || len(ds[0].Warnings) == 0 {
		t.Fatal(ds)
	}
}
func TestDHCP(t *testing.T) {
	p, i, s := scenario()
	old := i["pc2"].Addresses[0]
	var live []lan.Observation
	for n := 1; n <= 30; n++ {
		live = append(live, lan.Observation{MAC: fmt.Sprintf("02:00:00:00:00:%02x", n), IP: netip.MustParseAddr(fmt.Sprintf("192.168.1.%d", n+10))})
	}
	live = append(live, lan.Observation{MAC: live[2].MAC, IP: old})
	inv := lan.Snapshot(i, live, time.Now())
	if len(inv) != 30 {
		t.Fatal(len(inv))
	}
	c := valid(t, p, inv, s)
	if c.Simulate(Flow{Source: old}).Action.Kind == Bypass || c.Simulate(Flow{Source: live[1].IP}).Action.Kind != Bypass {
		t.Fatal("policy transferred by IP")
	}
}
func TestCatalog(t *testing.T) {
	l, err := catalog.Parse("A.com\na.com\n2001:db8::1\nsuffix,example.org")
	if err != nil || len(l) != 3 {
		t.Fatal(l, err)
	}
	other, err := catalog.Parse(l.Export())
	if err != nil || !reflect.DeepEqual(l, other) {
		t.Fatal(other, err)
	}
	_, i, s := scenario()
	s.Lists = map[string]Expr{"l": l.Expression()}
	s.Services["custom"] = Is("list", "l")
	p, c := templates.Preview(Profile{Default: direct}, "custom", 1, vpn("fi"), i, s)
	if len(c.Errors) > 0 || catalog.Delete("l", p, s) == nil {
		t.Fatal(c.Errors)
	}
	p, _ = templates.Preview(p, "custom", 2, vpn("de"), i, s)
	if len(p.Rules) != 1 || p.Rules[0].Action != vpn("fi") {
		t.Fatal(p)
	}
}
func TestScale(t *testing.T) {
	p := Profile{Default: direct}
	for n := 0; n < 300; n++ {
		id := fmt.Sprint(n)
		p.Rules = append(p.Rules, Rule{ID: id, Stage: User, Position: n, When: Is("domain", id+".test"), Action: block})
	}
	start := time.Now()
	c := valid(t, p, nil, Sources{})
	elapsed := time.Since(start)
	samples := make([]time.Duration, 200)
	for j := range samples {
		start = time.Now()
		d := c.Simulate(Flow{Domain: "299.test"})
		samples[j] = time.Since(start)
		if d.RuleID != "299" || len(d.Trace) != 300 {
			t.Fatal(d.RuleID)
		}
	}
	slices.Sort(samples)
	t.Log("compile", elapsed, "p95", samples[189])
	if elapsed > 5*time.Second || samples[189] > 100*time.Millisecond {
		t.Fatal("latency budget")
	}
}

func TestStagesAndShadow(t *testing.T) {
	p, i, s := scenario()
	p.Rules = append(p.Rules, Rule{ID: "admin", Stage: Local, When: Is("ip", "10.0.0.0/8"), Action: direct}, Rule{ID: "infra", Stage: Infrastructure, When: Is("ip", "10.1.1.1"), Action: block}, Rule{ID: "shadow", Stage: User, Priority: 30, When: Is("device", "pc2"), Action: block})
	c := valid(t, p, i, s)
	if !strings.Contains(strings.Join(c.Warnings, " "), "unreachable after bypass") {
		t.Fatal(c.Warnings)
	}
	for ip, id := range map[string]string{"10.1.1.1": "infra", "10.1.1.2": "admin", "1.1.1.1": "bypass"} {
		if d := c.Simulate(Flow{Device: "pc2", IP: netip.MustParseAddr(ip)}); d.RuleID != id {
			t.Fatal(d)
		}
	}
}
func TestRuleMapGolden(t *testing.T) {
	p, i, s := scenario()
	c := valid(t, p, i, s)
	got, _ := json.Marshal(c.RuleMap)
	want, err := os.ReadFile("../../test/golden/routing/rulemap.json")
	if err != nil || strings.TrimSpace(string(want)) != string(got) {
		t.Fatal(string(got), err)
	}
}

func TestUnknownCountryAndMAC(t *testing.T) {
	p, i, s := scenario()
	c := valid(t, p, i, s)
	if d := c.Simulate(Flow{Source: i["pc2"].Addresses[0], MAC: "02:01:02:03:04:05"}); d.Action != block {
		t.Fatal(d)
	}
	s.GeoIP = map[netip.Prefix]string{netip.MustParsePrefix("192.0.2.0/24"): "DE"}
	p.Rules = []Rule{{ID: "geo", Stage: User, When: Not(Is("geoip", "DE")), Action: direct}}
	p.Default = block
	c = valid(t, p, i, s)
	if d := c.Simulate(Flow{IP: netip.MustParseAddr("203.0.113.1")}); d.Action != block || len(d.Warnings) == 0 {
		t.Fatal(d)
	}
}
