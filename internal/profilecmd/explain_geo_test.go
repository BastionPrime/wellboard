package profilecmd

import (
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/metacubex/mihomo/component/geodata/router"
	"github.com/wellboard/wellboard/internal/apply"
	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/model"
	"google.golang.org/protobuf/proto"
)

func TestForecastGeoIPSnapshot(t *testing.T) {
	h, _ := fixture(t)
	group := func(name, network string) *router.GeoIP {
		prefix := netip.MustParsePrefix(network)
		return &router.GeoIP{CountryCode: name, Cidr: []*router.CIDR{{Ip: prefix.Addr().AsSlice(), Prefix: uint32(prefix.Bits())}}}
	}
	data, err := proto.Marshal(&router.GeoIPList{Entry: []*router.GeoIP{group("LAB", "192.0.2.0/24"), group("FI", "192.0.2.0/25"), group("V6", "2001:db8::/32"), group("UNUSED", "192.0.2.0/24")}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(h.current, "GeoIP.dat")
	write(t, path, string(data))
	p := model.Profile{ID: "p", SchemaVersion: 1, Revision: 9, DefaultAction: model.RouteAction{Kind: "DIRECT"}}
	query := func(plan apply.Plan, ip string) c.Route {
		t.Helper()
		input := encode(t, map[string]any{"plan": plan, "query": c.Request{Destination: ip}})
		var r c.Route
		if err := json.Unmarshal(call(t, h, "explain", input, true), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	none := query(apply.Plan{Profile: encode(t, p), Sources: map[string]string{}}, "192.0.2.68")
	if none.GeoIP == nil || none.GeoIP.Checked != 0 || none.GeoIP.Matches == nil {
		t.Fatal("missing empty category state")
	}
	for i, tag := range []string{"LAB", "fi", "V6", "UNUSED"} {
		action := "DIRECT"
		if i == 0 {
			action = "BLOCK"
		}
		p.Rules = append(p.Rules, model.Rule{ID: "rule-" + tag, Name: tag, Enabled: i != 3, Priority: i + 1, Condition: &model.Condition{Op: "geoip", Value: tag}, Action: model.RouteAction{Kind: action}, Failure: model.FailurePolicy{Kind: "BLOCK"}})
	}
	var plan apply.Plan
	plan.Profile = encode(t, p)
	if err = json.Unmarshal(call(t, h, "resolve", plan.Profile, true), &plan); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		ip, kind string
		tags     []string
	}{
		{"192.0.2.68", "BLOCK", []string{"FI", "LAB"}}, {"192.0.2.180", "BLOCK", []string{"LAB"}},
		{"2001:db8::68", "DIRECT", []string{"V6"}}, {"203.0.113.1", "DIRECT", nil},
	} {
		r := query(plan, tc.ip)
		if r.GeoIP == nil || r.GeoIP.Checked != 3 || !slices.Equal(r.GeoIP.Matches, tc.tags) || r.Country != "" || r.Kind != tc.kind {
			t.Fatalf("unexpected result %s: %v %s %s", tc.ip, r.GeoIP, r.Country, r.Kind)
		}
	}
	write(t, filepath.Join(h.vault, plan.Sources[ipPin]), "bad")
	call(t, h, "explain", encode(t, map[string]any{"plan": plan, "query": c.Request{Destination: "192.0.2.68"}}), false)
}
