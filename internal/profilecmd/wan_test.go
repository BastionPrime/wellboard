package profilecmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/wellboard/wellboard/internal/apply"
	"github.com/wellboard/wellboard/internal/model"
)

func TestOpenWrtWANSlots(t *testing.T) {
	h, raw := fixture(t)
	var p model.Profile
	if !model.StrictJSON(raw, &p) {
		t.Fatal("fixture")
	}
	p.Servers = []model.ProfileServer{{ID: "edge", Name: "Edge", Type: "vless", SecretRef: "local", WanBindingID: "wanb"}}
	p.ServerGroups = []model.ServerGroup{}
	p.Rules = []model.Rule{}
	p.DefaultAction = model.RouteAction{Kind: "SERVER", TargetID: "edge"}
	p.DefaultFailover = nil
	p.Geography = nil
	p.WanBindings = []model.WanBinding{{ID: "wanb", Interface: "pppoe-wanb", Strict: true}}
	dir := filepath.Join(h.current, "proxies")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "local"), `{"type":"vless","server":"192.0.2.1","port":443,"uuid":"00000000-0000-4000-8000-000000000001"}`)
	site := filepath.Join(t.TempDir(), "site.json")
	t.Setenv("WB_SITE", site)
	for _, tc := range []struct{ first, second, slot string }{{"wan", "wanb", "wan2"}, {"wanb", "wan", "wan1"}, {"wan", "other", ""}, {"wanb", "wanb", ""}} {
		write(t, site, `{"wan1":{"network":"`+tc.first+`","table":1},"wan2":{"network":"`+tc.second+`","table":3}}`)
		b := encode(t, p)
		if tc.slot == "" {
			call(t, h, "resolve", b, false)
			continue
		}
		var plan apply.Plan
		if err := json.Unmarshal(call(t, h, "resolve", b, true), &plan); err != nil || plan.Sources == nil {
			t.Fatal("resolve", err)
		}
		plan.Profile = b
		var a artifacts
		if err := json.Unmarshal(call(t, h, "compile", encode(t, plan), true), &a); err != nil {
			t.Fatal("compile", err)
		}
		var body coreArtifact
		if err := json.Unmarshal(read(t, filepath.Join(h.artifacts, a.Core.ConfigRef+".json")), &body); err != nil {
			t.Fatal("artifact", err)
		}
		if body.Bindings["edge"] != (binding{WAN: tc.slot, Interface: "pppoe-wanb"}) || len(a.Network.WAN) != 1 || a.Network.WAN[0] != "wanb" {
			t.Fatal("wrong binding", body.Bindings, a.Network.WAN)
		}
	}
}
