package routing_test

import (
	"bytes"
	"encoding/json"
	"net/netip"
	"os"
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

func wb03Geo(t *testing.T) ([]byte, Sources) {
	t.Helper()
	data, err := os.ReadFile("testdata/wb03-geo.json")
	if err != nil {
		t.Fatal(err)
	}
	if path := os.Getenv("WB03_PROFILE_CASES"); path != "" {
		live, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var cases struct {
			Geo struct {
				Valid   bool
				Profile json.RawMessage
			}
		}
		if err := json.Unmarshal(live, &cases); err != nil {
			t.Fatal(err)
		}
		if !cases.Geo.Valid || !bytes.Equal(bytes.TrimSpace(data), cases.Geo.Profile) {
			t.Fatal("WB-03 geo fixture drift")
		}
		data = cases.Geo.Profile
	}
	return data, Sources{
		GeoIP:   map[netip.Prefix]string{netip.MustParsePrefix("192.0.2.0/24"): "DE"},
		Mesh:    map[string]Endpoint{"inferit": {Available: true}, "unlisted": {Available: true}},
		Groups:  map[string]Pool{"ab": {Ordered: true}},
		Servers: map[string]Endpoint{"a": {Available: true}, "b": {Available: true}, "c": {Available: true}},
	}
}

func TestV0GeographyMesh(t *testing.T) {
	data, s := wb03Geo(t)
	f := Flow{IP: netip.MustParseAddr("192.0.2.1")}
	for _, want := range []Action{{Kind: Mesh, Target: "inferit"}, vpn("a"), vpn("b"), vpn("c"), block} {
		c := CompileV0(data, nil, s)
		if len(c.Errors) > 0 {
			t.Fatal(c.Errors)
		}
		d := c.Simulate(f)
		if d.Country != "DE" || d.Action != want || !reflect.DeepEqual(d.Failover, []Action{{Kind: Group, Target: "ab"}, vpn("c"), block}) {
			t.Fatalf("want %v, got %+v", want, d)
		}
		if want.Kind == Mesh {
			if d.WAN != "mesh0" || c.Simulate(Flow{IP: netip.MustParseAddr("198.51.100.1")}).Action != block {
				t.Fatal("wrong mesh interface or geography default", d)
			}
			s.Mesh[want.Target] = Endpoint{}
		} else if want.Kind == Server {
			s.Servers[want.Target] = Endpoint{}
		}
	}
}

func TestV0InvalidBindings(t *testing.T) {
	data, s := wb03Geo(t)
	for _, tc := range []struct{ from, to string }{
		{`"inferit"`, `"unlisted"`},
		{`"geo"`, `"missing"`},
		{`"MESH"`, `"GEO_AUTO"`},
		{`"de"`, `"d1"`},
	} {
		bad := bytes.Replace(data, []byte(tc.from), []byte(tc.to), 1)
		if c := CompileV0(bad, nil, s); len(c.Errors) == 0 || len(c.CoreConfig.Rules) != 0 {
			t.Errorf("unsafe binding %s: %v", tc.to, c.Errors)
		}
	}
}

func TestV0MissingSelectors(t *testing.T) {
	data, s := wb03Geo(t)
	rule := `"rules": [{"id":"empty","name":"empty","enabled":true,"priority":1,"action":{"kind":"DIRECT"},"failure":{"kind":"BLOCK"}}]`
	bad := bytes.Replace(data, []byte(`"rules": []`), []byte(rule), 1)
	if c := CompileV0(bad, nil, s); !reflect.DeepEqual(c.Errors, []string{"empty: missing selectors"}) || len(c.CoreConfig.Rules) != 0 {
		t.Fatal(c.Errors)
	}
}
