package main

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/wellboard/wellboard/internal/coreclient"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/wellboard/wellboard/internal/apply"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/routing"
	"github.com/wellboard/wellboard/internal/store"
)

func read(t *testing.T, path string) []byte {
	t.Helper()
	b, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func write(t *testing.T, path, s string) {
	t.Helper()
	if e := os.WriteFile(path, []byte(s), 0600); e != nil {
		t.Fatal(e)
	}
}
func encode(t *testing.T, v any) []byte {
	t.Helper()
	b, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func call(t *testing.T, h helper, op string, b []byte, success bool) []byte {
	t.Helper()
	var out bytes.Buffer
	err := h.run(op, bytes.NewReader(b), &out)
	if (err == nil) != success || ((!success || op == "probe") && out.Len() != 0) {
		t.Fatalf("%s: %v output=%s", op, err, out.String())
	}
	return out.Bytes()
}
func fixture(t *testing.T) (helper, []byte) {
	h := helper{t.TempDir(), t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "leases")}
	write(t, h.leases, "0 02:00:00:00:00:01 192.168.1.1 * *\n0 02:00:00:00:00:02 192.168.1.2 * *\n")
	return h, read(t, "../../contracts/fixtures/acceptance-profile.json")
}
func TestAcceptance(t *testing.T) {
	h, raw := fixture(t)
	var plan apply.Plan
	if err := json.Unmarshal(call(t, h, "resolve", raw, true), &plan); err != nil || plan.Sources == nil || len(plan.Sources) != 0 {
		t.Fatal(err, plan)
	}
	plan.Profile = raw
	b := encode(t, plan)
	var a artifacts
	if err := json.Unmarshal(call(t, h, "compile", b, true), &a); err != nil {
		t.Fatal(err)
	}
	call(t, h, "probe", b, true)
	var p model.Profile
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	c, err := h.compile(p, plan)
	if err != nil {
		t.Fatal(err)
	}
	body := read(t, filepath.Join(h.artifacts, a.Core.ConfigRef+".json"))
	if !bytes.Equal(body, encode(t, c.CoreConfig)) || check(a, body) != nil || !slices.Equal(a.Network.WAN, []string{"w1", "w2"}) {
		t.Fatal(a)
	}
	type row struct {
		Domain, Rule string
		Action       routing.Action
	}
	var g struct {
		PC1 []row
		PC2 row
	}
	if err = json.Unmarshal(read(t, "../../test/golden/routing/acceptance-18.3.json"), &g); err != nil || len(g.PC1) != 5 || !slices.Equal(a.Network.Bypass, []string{g.PC2.Rule}) {
		t.Fatal(err, a)
	}
	for _, x := range g.PC1 {
		for id, want := range map[string]row{"pc1": x, "pc2": g.PC2} {
			d := c.NetworkPlan.Bindings[id]
			got := c.Simulate(routing.Flow{Source: d.Addresses[0], MAC: d.MACs[0], Domain: x.Domain, IP: netip.MustParseAddr("192.0.2.1"), Protocol: "tcp", DstPort: 443})
			if got.RuleID != want.Rule || got.Action != want.Action {
				t.Fatal(got, want)
			}
		}
	}
	a.Core.RuleIDs[0] = "!"
	if check(a, body) == nil {
		t.Fatal("bad rule id")
	}
}
func TestPinnedOffline(t *testing.T) {
	h, raw := fixture(t)
	var p model.Profile
	if e := json.Unmarshal(raw, &p); e != nil {
		t.Fatal(e)
	}
	p.RuleSources = []model.RuleSource{{ID: "list", Name: "List", Kind: "domain", URLRef: "local"}}
	p.Services[0].RuleSourceIDs = []string{"list"}
	raw = encode(t, p)
	call(t, h, "resolve", raw, false)
	const data = "example.org\n"
	path := filepath.Join(h.current, "local")
	write(t, path, data)
	var plan apply.Plan
	if e := json.Unmarshal(call(t, h, "resolve", raw, true), &plan); e != nil || plan.Sources["list"] != store.Digest([]byte(data)) {
		t.Fatal(e, plan)
	}
	plan.Profile = raw
	write(t, path, "changed.test")
	b := encode(t, plan)
	call(t, h, "probe", b, true)
	var a artifacts
	if e := json.Unmarshal(call(t, h, "compile", b, true), &a); e != nil {
		t.Fatal(e)
	}
	if !bytes.Contains(read(t, filepath.Join(h.artifacts, a.Core.ConfigRef+".json")), []byte("example.org")) {
		t.Fatal("pin not used")
	}
	write(t, filepath.Join(h.vault, plan.Sources["list"]), "changed.test")
	call(t, h, "compile", b, false)
	call(t, h, "probe", b, false)
}
func TestInvalid(t *testing.T) {
	h, raw := fixture(t)
	call(t, h, "resolve", []byte(`{`), false)
	call(t, h, "resolve", []byte(`{}`), false)
	call(t, h, "compile", raw, false)
	call(t, h, "probe", []byte(`{"profile":{},"sources":{}}`), false)
	call(t, h, "other", raw, false)
}

func TestExtended(t *testing.T) {
	h, raw := fixture(t)
	var p model.Profile
	if !model.StrictJSON(raw, &p) {
		t.Fatal("fixture")
	}
	p.Servers = []model.ProfileServer{{ID: "edge", Name: "Edge", Type: "vless", SecretRef: "local", WanBindingID: "w1"}}
	p.ServerGroups = []model.ServerGroup{}
	p.Rules = []model.Rule{}
	p.DefaultAction = model.RouteAction{Kind: "SERVER", TargetID: "edge"}
	p.DefaultFailover = nil
	p.Geography = nil
	legacy := apply.Plan{Profile: encode(t, p), Sources: map[string]string{}}
	call(t, h, "resolve", legacy.Profile, true)
	call(t, h, "compile", encode(t, legacy), true)
	dir := filepath.Join(h.current, "proxies")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "local")
	write(t, file, `{"type":"vless","server":"192.0.2.1","port":443,"uuid":"00000000-0000-4000-8000-000000000001"}`)
	raw = encode(t, p)
	var plan apply.Plan
	pins := call(t, h, "resolve", raw, true)
	if bytes.Contains(pins, []byte("uuid")) || !model.StrictJSON(pins, &plan) || len(plan.Sources["edge"]) != 64 {
		t.Fatal("pins")
	}
	plan.Profile = raw
	write(t, file, `{}`)
	call(t, h, "resolve", raw, false)
	if root := os.Getenv("WB_TEST_HOME"); root != "" {
		h.artifacts = filepath.Join(root, "artifacts")
	}
	var a artifacts
	if json.Unmarshal(call(t, h, "compile", encode(t, plan), true), &a) != nil {
		t.Fatal("manifest")
	}
	call(t, h, "probe", encode(t, plan), true)
	body := read(t, filepath.Join(h.artifacts, a.Core.ConfigRef+".json"))
	if !bytes.Equal(body, bytes.TrimSpace(read(t, "../../test/golden/routing/extended.json"))) || store.Digest(body) != a.Core.SHA256 {
		t.Fatal("extended golden mismatch")
	}
	if root := os.Getenv("WB_TEST_HOME"); root != "" {
		client := coreclient.New(filepath.Join(root, "core.sock"))
		ctx := context.Background()
		m := encode(t, a.Core)
		if client.CheckManifest(ctx, m) != nil || client.ApplyManifest(ctx, m) != nil || client.ApplyManifest(ctx, m) == nil {
			t.Fatal("CoreControl round trip")
		}
	}
	write(t, filepath.Join(h.vault, plan.Sources["edge"]), `{}`)
	call(t, h, "compile", encode(t, plan), false)
}
func TestDirectTarget(t *testing.T) {
	h, raw := fixture(t)
	var p model.Profile
	if !model.StrictJSON(raw, &p) {
		t.Fatal("fixture")
	}
	p.DefaultAction = model.RouteAction{Kind: "DIRECT", TargetID: "edge"}
	if _, err := json.Marshal(p); err == nil {
		t.Fatal("export accepted DIRECT target")
	}
	p.DefaultAction.TargetID = ""
	raw = encode(t, p)
	for _, v := range []string{`"edge"`, `""`, `null`} {
		bad := bytes.Replace(raw, []byte(`"default_action":{"kind":"DIRECT"}`), []byte(`"default_action":{"kind":"DIRECT","target_id":`+v+`}`), 1)
		call(t, h, "resolve", bad, false)
		call(t, h, "compile", encode(t, apply.Plan{Profile: bad, Sources: map[string]string{}}), false)
	}
}
