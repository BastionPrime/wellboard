package routing_test

import (
	"encoding/json"
	"net/netip"
	"reflect"
	"testing"

	. "github.com/wellboard/wellboard/internal/routing"
)

func TestGraphNodeEdit183(t *testing.T) {
	_, inv, s := scenario()
	table := func(excluded string) Profile {
		return Profile{Default: direct, Rules: []Rule{
			{ID: "z", Stage: User, Priority: 10, Position: 0, Action: vpn("fi"), Failover: []Action{block}, When: And(Is("device", "pc1"), Not(Or(Is("domain", excluded), Is("protocol", "udp"))))},
			{ID: "a", Stage: User, Priority: 10, Position: 1, Action: vpn("de"), When: Is("device", "pc1")},
		}}
	}
	original := table("before.test")
	before := valid(t, original, inv, s)
	// The condition tree is the editor graph. Edit only a leaf below NOT/OR.
	graph := original.Rules[0].When
	graph.Children[1].Children[0].Children[0].Value = "after.test"
	var restored Profile
	if err := json.Unmarshal(mustJSON(t, original), &restored); err != nil {
		t.Fatal(err)
	}
	expected := table("after.test")
	if !reflect.DeepEqual(restored, expected) {
		t.Fatal(restored)
	}
	got, want := valid(t, restored, inv, s), valid(t, expected, inv, s)
	if !reflect.DeepEqual(mustJSON(t, got), mustJSON(t, want)) {
		t.Fatal("compiled graph differs from table")
	}
	for _, tc := range []struct{ host, proto, old, new string }{{"before.test", "tcp", "a", "z"}, {"after.test", "tcp", "z", "a"}, {"other.test", "udp", "a", "a"}} {
		f := Flow{Device: "pc1", Domain: tc.host, Protocol: tc.proto}
		if d := got.Simulate(f); d.RuleID != tc.new || before.Simulate(f).RuleID != tc.old || !reflect.DeepEqual(d, want.Simulate(f)) {
			t.Fatal(f, d)
		}
	}
}

func TestGeoSnapshotIsolation(t *testing.T) {
	_, inv, s := scenario()
	prefix := netip.MustParsePrefix("192.0.2.0/24")
	s.GeoIP = map[netip.Prefix]string{prefix: "DE"}
	s.GeoSite = map[string][]string{"media": {"media.test"}}
	p := Profile{Default: block, Rules: []Rule{{ID: "site", Stage: User, Action: direct, When: And(Is("geoip", "DE"), Is("geosite", "media"))}}}
	f := Flow{IP: netip.MustParseAddr("192.0.2.1"), Domain: "media.test"}
	old := valid(t, p, inv, s)
	want := old.Simulate(f)
	if want.Action != direct || want.Country != "DE" {
		t.Fatal(want)
	}
	check := func() {
		t.Helper()
		if d := old.Simulate(f); !reflect.DeepEqual(d, want) {
			t.Fatal(d)
		}
	}
	s.GeoSite["media"][0] = "other.test"
	check()
	s.GeoSite["media"] = []string{"new.test"}
	check()
	s.GeoIP[prefix] = "FR"
	check()
	fresh := valid(t, p, inv, s)
	if d := fresh.Simulate(f); d.Action != block || d.Country != "FR" {
		t.Fatal(d)
	}
}

func TestV0GeographyMesh(t *testing.T) {
	data, inv, s := acceptance(t)
	var profile map[string]any
	if err := json.Unmarshal(data, &profile); err != nil {
		t.Fatal(err)
	}
	s.GeoIP = map[netip.Prefix]string{netip.MustParsePrefix("192.0.2.0/24"): "DE"}
	s.Mesh = map[string]Endpoint{"exit": {Available: true}, "unlisted": {Available: true}}
	profile["mesh_endpoints"] = []any{map[string]string{"id": "exit", "interface": "wg0"}}
	route := map[string]string{"kind": Mesh, "target_id": "exit"}
	countries := map[string]any{"DE": route}
	profile["geography"] = []any{map[string]any{"id": "world", "countries": countries, "default": block}}
	action := map[string]string{"kind": GeoAuto, "target_id": "world"}
	profile["default_action"] = action
	compile := func() CompileResult { return CompileV0(mustJSON(t, profile), inv, s) }
	c := compile()
	f := Flow{Device: "pc1", Domain: "control.test", IP: netip.MustParseAddr("192.0.2.1")}
	if d := c.Simulate(f); d.Action != (Action{Kind: Mesh, Target: "exit"}) || d.WAN != "wg0" {
		t.Fatal(c.Errors, d)
	}
	invalid := func() {
		t.Helper()
		if bad := compile(); len(bad.Errors) == 0 || len(bad.CoreConfig.Rules) != 0 {
			t.Fatal("unsafe binding", bad.Errors)
		}
	}
	route["target_id"] = "unlisted"
	invalid()
	route["target_id"] = "exit"
	delete(action, "target_id")
	invalid()
	action["target_id"] = "world"
	countries["DE"] = action
	invalid()
	countries["DE"] = route
	countries["de"] = route
	invalid()
}
