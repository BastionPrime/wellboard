package profilecmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/wellboard/wellboard/internal/apply"
	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
)

// Regression for resolve/compile over an explicit failover chain with a
// nested ordered group: the core artifact must carry pins and bindings for
// the whole A -> B -> C chain in order, unused servers stay out, the BLOCK
// final stays implied (REJECT is never listed) and a DIRECT final is appended.
func TestFailover(t *testing.T) {
	h, _ := fixture(t)
	dir := filepath.Join(h.current, "proxies")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "vless-a"), `{"type":"vless","server":"192.0.2.1","port":443,"uuid":"00000000-0000-4000-8000-000000000001"}`)
	write(t, filepath.Join(dir, "hy2-b"), `{"type":"hysteria2","server":"192.0.2.2","port":443,"password":"synthetic-password"}`)
	write(t, filepath.Join(dir, "vless-c"), `{"type":"vless","server":"192.0.2.3","port":443,"uuid":"00000000-0000-4000-8000-000000000003"}`)
	write(t, filepath.Join(dir, "vless-u"), `{"type":"vless","server":"192.0.2.4","port":443,"uuid":"00000000-0000-4000-8000-000000000004"}`)
	base := func() model.Profile {
		return model.Profile{
			ID:            "failover",
			SchemaVersion: 1,
			Revision:      1,
			Servers: []model.ProfileServer{
				{ID: "a", Name: "A", Type: "vless", SecretRef: "vless-a"},
				{ID: "b", Name: "B", Type: "hysteria2", SecretRef: "hy2-b"},
				{ID: "c", Name: "C", Type: "vless", SecretRef: "vless-c"},
				{ID: "u", Name: "Unused", Type: "vless", SecretRef: "vless-u"},
			},
			ServerGroups: []model.ServerGroup{
				{ID: "pool", Name: "Pool", Strategy: "ordered", ServerIDs: []string{"b", "nested"}},
				{ID: "nested", Name: "Nested", Strategy: "fallback", ServerIDs: []string{"c"}},
			},
			DefaultAction: model.RouteAction{Kind: "SERVER", TargetID: "a"},
		}
	}
	var cfg coreArtifact
	decode := func(body []byte) {
		t.Helper()
		cfg = coreArtifact{}
		if err := json.Unmarshal(body, &cfg); err != nil {
			t.Fatal(err)
		}
	}
	checkManifest := func(a artifacts, body []byte) {
		t.Helper()
		if a.Core.SocketRef != "core" || a.Core.Revision != 1 || a.Core.ConfigRef != a.Core.SHA256 || a.Core.SHA256 != store.Digest(body) || h.check(a, body) != nil {
			t.Fatal("manifest", a.Core)
		}
	}
	proxies := func(ids ...string) {
		t.Helper()
		if len(cfg.Proxies) != len(ids) || len(cfg.Bindings) != len(ids) {
			t.Fatal("proxy or binding count", len(cfg.Proxies), len(cfg.Bindings))
		}
		for i, id := range ids {
			if cfg.Proxies[i]["name"] != id || cfg.Bindings[id] != (binding{WAN: "AUTO"}) {
				t.Fatal("unexpected proxy or binding", i, id)
			}
		}
	}
	chain := func(primary string, fallback ...string) {
		t.Helper()
		if len(cfg.Rules) != 1 || cfg.Rules[0] != "MATCH,"+primary || len(cfg.Routes) != 1 || cfg.Routes[0].ID != "default" || cfg.Routes[0].Primary != primary || !slices.Equal(cfg.Routes[0].Fallback, fallback) {
			t.Fatal("chain", cfg.Rules, cfg.Routes)
		}
	}
	pins := func(plan apply.Plan, ids ...string) {
		t.Helper()
		got := make([]string, 0, len(plan.Sources))
		for id := range plan.Sources {
			got = append(got, id)
		}
		slices.Sort(got)
		if !slices.Equal(got, ids) {
			t.Fatal("pins", got)
		}
		for _, id := range ids {
			if len(plan.Sources[id]) != 64 {
				t.Fatal("pins", id, plan.Sources[id])
			}
		}
	}
	run := func(p model.Profile) (apply.Plan, artifacts, []byte) {
		raw := encode(t, p)
		var plan apply.Plan
		if err := json.Unmarshal(call(t, h, "resolve", raw, true), &plan); err != nil {
			t.Fatal(err)
		}
		plan.Profile = raw
		var a artifacts
		if err := json.Unmarshal(call(t, h, "compile", encode(t, plan), true), &a); err != nil {
			t.Fatal(err)
		}
		return plan, a, read(t, filepath.Join(h.artifacts, a.Core.ConfigRef+".json"))
	}

	// A active: pins and bindings cover the whole chain in order, the
	// unused server stays out and REJECT is implied by the BLOCK final.
	p := base()
	p.DefaultFailover = &model.FailurePolicy{Kind: "FALLBACK", Targets: []string{"pool"}, Final: "BLOCK"}
	plan, a, body := run(p)
	pins(plan, "a", "b", "c")
	decode(body)
	checkManifest(a, body)
	proxies("a", "b", "c")
	chain("a", "b", "c")

	p.Subscriptions = []model.Subscription{{ID: "feed", Name: "Feed", URLRef: "url", Enabled: true}}
	p.Servers[0].SubscriptionID = "feed"
	p.Subscriptions[0].ExpiresAt = 1700000000
	p.Servers[1].SubscriptionID = "feed"
	_, _, body = run(p)
	decode(body)
	if cfg.Bindings["a"].ExpiresAt != 1700000000 || cfg.Bindings["b"].ExpiresAt != 1700000000 || cfg.Bindings["c"].ExpiresAt != 0 {
		t.Fatal("wrong expiry mapping")
	}
	p.Servers[1].SubscriptionID = ""
	p.Servers[0].Missing = true
	p.Servers[0].SecretRef = ""
	plan, _, body = run(p)
	pins(plan, "b", "c")
	decode(body)
	proxies("b", "c")
	chain("b", "c")
	p.DefaultFailover = nil
	plan, _, body = run(p)
	pins(plan)
	decode(body)
	if len(cfg.Proxies) != 0 || !slices.Equal(cfg.Rules, []string{"MATCH,REJECT"}) {
		t.Fatal("missing primary without fallback must block")
	}
	p.Servers[0].SubscriptionID = ""
	if err := p.Validate(); err == nil {
		t.Fatal("manual server marked missing")
	}

	// Disabled A promotes B; a missing pin for the active backup must fail.
	p = base()
	p.Servers[0].Disabled = true
	p.DefaultFailover = &model.FailurePolicy{Kind: "FALLBACK", Targets: []string{"pool"}, Final: "BLOCK"}
	plan, a, body = run(p)
	pins(plan, "b", "c")
	decode(body)
	checkManifest(a, body)
	proxies("b", "c")
	chain("b", "c")
	delete(plan.Sources, "c")
	if err := h.run("compile", bytes.NewReader(encode(t, plan)), new(bytes.Buffer)); !errors.Is(err, model.ErrProfile) {
		t.Fatal("missing backup pin:", err)
	}

	// A DIRECT final is appended to the chain instead of the implied REJECT.
	p = base()
	p.DefaultFailover = &model.FailurePolicy{Kind: "FALLBACK", Targets: []string{"pool"}, Final: "DIRECT"}
	plan, a, body = run(p)
	pins(plan, "a", "b", "c")
	decode(body)
	checkManifest(a, body)
	proxies("a", "b", "c")
	chain("a", "b", "c", "DIRECT")
}

func TestSavedSelectArtifact(t *testing.T) {
	h, _ := fixture(t)
	dir := filepath.Join(h.current, "proxies")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	// The skipped server has no source file: resolving must never pin it.
	write(t, filepath.Join(dir, "chosen"), `{"type":"vless","server":"192.0.2.1","port":443,"uuid":"00000000-0000-4000-8000-000000000001"}`)
	p := model.Profile{
		ID: "selection", SchemaVersion: 1, Revision: 1,
		Servers: []model.ProfileServer{
			{ID: "skipped", Name: "Skipped", Type: "vless", SecretRef: "skipped"},
			{ID: "chosen", Name: "Chosen", Type: "vless", SecretRef: "chosen"},
		},
		ServerGroups: []model.ServerGroup{
			{ID: "outer", Name: "Outer", Strategy: "select", ServerIDs: []string{"skipped", "inner"}, SelectedID: "inner"},
			{ID: "inner", Name: "Inner", Strategy: "select", ServerIDs: []string{"chosen"}, SelectedID: "chosen"},
		},
		DefaultAction: model.RouteAction{Kind: "GROUP", TargetID: "outer"},
	}
	check := func(want string, proxyCount int, fallback ...string) {
		t.Helper()
		raw := encode(t, p)
		var plan apply.Plan
		if err := json.Unmarshal(call(t, h, "resolve", raw, true), &plan); err != nil {
			t.Fatal(err)
		}
		if len(plan.Sources) != proxyCount || proxyCount != 0 && plan.Sources["chosen"] == "" {
			t.Fatal("unexpected pins", plan.Sources)
		}
		plan.Profile = raw
		var a artifacts
		if err := json.Unmarshal(call(t, h, "compile", encode(t, plan), true), &a); err != nil {
			t.Fatal(err)
		}
		var cfg coreArtifact
		if err := json.Unmarshal(read(t, filepath.Join(h.artifacts, a.Core.ConfigRef+".json")), &cfg); err != nil {
			t.Fatal(err)
		}
		if !a.Network.Standalone || len(cfg.Proxies) != proxyCount || len(cfg.Bindings) != proxyCount ||
			!slices.Equal(cfg.Rules, []string{"MATCH," + want}) || len(cfg.Routes) != 1 || !slices.Equal(cfg.Routes[0].Fallback, fallback) {
			t.Fatalf("unexpected artifact: rules=%v routes=%+v standalone=%v", cfg.Rules, cfg.Routes, a.Network.Standalone)
		}
	}
	check("chosen", 1)
	p.Servers[1].Disabled = true
	check("REJECT", 0)
	p.ServerGroups[1].SelectedID = ""
	call(t, h, "resolve", encode(t, p), false)
}

func TestOrderedWithSavedSelectFailover(t *testing.T) {
	h, _ := fixture(t)
	dir := filepath.Join(h.current, "proxies")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "chosen"), `{"type":"vless","server":"192.0.2.1","port":443,"uuid":"00000000-0000-4000-8000-000000000001"}`)
	write(t, filepath.Join(dir, "neighbor"), `{"type":"vless","server":"192.0.2.2","port":443,"uuid":"00000000-0000-4000-8000-000000000002"}`)
	write(t, filepath.Join(dir, "reserve"), `{"type":"vless","server":"192.0.2.3","port":443,"uuid":"00000000-0000-4000-8000-000000000003"}`)
	p := model.Profile{
		ID: "nested-failover", SchemaVersion: 1, Revision: 1,
		Subscriptions: []model.Subscription{
			{ID: "primary-feed", Name: "Primary", URLRef: "primary-url", Enabled: true},
			{ID: "reserve-feed", Name: "Reserve", URLRef: "reserve-url", Enabled: true},
		},
		Servers: []model.ProfileServer{
			{ID: "chosen", Name: "Chosen", Type: "vless", SecretRef: "chosen", SubscriptionID: "primary-feed"},
			{ID: "neighbor", Name: "Neighbor", Type: "vless", SecretRef: "neighbor"},
			{ID: "reserve", Name: "Reserve", Type: "vless", SecretRef: "reserve", SubscriptionID: "reserve-feed"},
		},
		ServerGroups: []model.ServerGroup{
			{ID: "ordered", Name: "Ordered", Strategy: "ordered", ServerIDs: []string{"choice", "reserve"}},
			{ID: "choice", Name: "Choice", Strategy: "select", ServerIDs: []string{"neighbor", "chosen"}, SelectedID: "chosen"},
		},
		DefaultAction:   model.RouteAction{Kind: "GROUP", TargetID: "ordered"},
		DefaultFailover: &model.FailurePolicy{Kind: "BLOCK"},
	}
	check := func(name, want string, fallback ...string) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			raw := encode(t, p)
			var plan apply.Plan
			if err := json.Unmarshal(call(t, h, "resolve", raw, true), &plan); err != nil {
				t.Fatal(err)
			}
			plan.Profile = raw
			var a artifacts
			if err := json.Unmarshal(call(t, h, "compile", encode(t, plan), true), &a); err != nil {
				t.Fatal(err)
			}
			body := read(t, filepath.Join(h.artifacts, a.Core.ConfigRef+".json"))
			var cfg coreArtifact
			if err := json.Unmarshal(body, &cfg); err != nil {
				t.Fatal(err)
			}
			if !a.Network.Standalone || a.Core.SHA256 != store.Digest(body) || h.check(a, body) != nil {
				t.Fatal("invalid standalone artifact", a.Core)
			}
			primary := want
			var ids []string
			if want == "REJECT" {
				primary = ""
			} else {
				ids = append([]string{want}, fallback...)
			}
			if !slices.Equal(cfg.Rules, []string{"MATCH," + want}) || len(cfg.Routes) != 1 ||
				cfg.Routes[0].ID != "default" || cfg.Routes[0].Primary != primary || !slices.Equal(cfg.Routes[0].Fallback, fallback) {
				t.Fatalf("want MATCH,%s with fallback %v; got rules=%v routes=%+v", want, fallback, cfg.Rules, cfg.Routes)
			}
			if len(plan.Sources) != len(ids) || len(cfg.Proxies) != len(ids) || len(cfg.Bindings) != len(ids) {
				t.Fatalf("want only %v pinned and emitted, got %d pins, %d proxies, %d bindings", ids, len(plan.Sources), len(cfg.Proxies), len(cfg.Bindings))
			}
			for _, protocol := range []string{"tcp", "udp"} {
				query := c.Request{Destination: "203.0.113.1", Protocol: protocol, Port: 8443, Family: 4}
				request := encode(t, map[string]any{"plan": plan, "query": query})
				var route c.Route
				if err := json.Unmarshal(call(t, h, "explain", request, true), &route); err != nil {
					t.Fatal(err)
				}
				action := model.RouteAction{Kind: "BLOCK"}
				if primary != "" {
					action = model.RouteAction{Kind: "SERVER", TargetID: primary}
				}
				backup := model.RouteAction{Kind: "BLOCK"}
				if len(fallback) > 0 {
					backup = model.RouteAction{Kind: "SERVER", TargetID: fallback[0]}
				}
				if route.Revision != p.Revision || route.Kind != action.Kind || route.TargetID != action.TargetID || route.Fallback != backup {
					t.Fatalf("%s forecast differs from artifact: got %s/%s next=%v want %v next=%v", protocol, route.Kind, route.TargetID, route.Fallback, action, backup)
				}
			}
			slices.Sort(ids)
			for i, id := range ids {
				if len(plan.Sources[id]) != 64 || cfg.Proxies[i]["name"] != id || cfg.Bindings[id] != (binding{WAN: "AUTO"}) {
					t.Fatal("unexpected pin, proxy or binding for", id)
				}
			}
		})
		p.Revision++
	}
	check("both available", "chosen", "reserve")
	p.Servers[0].Missing, p.Servers[0].SecretRef = true, ""
	check("chosen missing", "reserve")
	p.Subscriptions[1].Enabled = false
	check("chosen missing and reserve disabled", "REJECT")
	p.Subscriptions[1].Enabled = true
	p.Servers[0].Missing, p.Servers[0].SecretRef = false, "chosen"
	check("chosen returns", "chosen", "reserve")
	p.Subscriptions[0].Enabled = false
	check("primary subscription disabled", "reserve")
	p.Subscriptions[1].Enabled = false
	check("both subscriptions disabled", "REJECT")
	p.Subscriptions[0].Enabled = true
	check("only primary subscription reenabled", "chosen")
	p.Subscriptions[1].Enabled = true
	check("both subscriptions reenabled", "chosen", "reserve")
	p.Servers[0].Tags = []string{"Работа", "eu"}
	p.Servers[1].Tags = []string{"Работа"}
	p.ServerGroups[1].Tag = "Работа"
	check("tag group keeps direct selection", "chosen", "reserve")
	p.Servers[0].Tags = []string{"eu"}
	call(t, h, "resolve", encode(t, p), false)
	p.ServerGroups[1].ServerIDs = []string{"neighbor"}
	call(t, h, "resolve", encode(t, p), false)
	p.ServerGroups[1].SelectedID = "neighbor"
	check("explicit reselection after tag removal", "neighbor", "reserve")
}

func TestHealthCheckArtifact(t *testing.T) {
	h := helper{current: t.TempDir(), vault: t.TempDir()}
	dir := filepath.Join(h.current, "proxies")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	p := model.Profile{
		ID: "profile", SchemaVersion: 1, Revision: 1,
		DefaultAction: model.RouteAction{Kind: "BLOCK"},
		ServerGroups: []model.ServerGroup{
			{ID: "checked", Name: "Checked", Strategy: "fallback", HealthCheck: model.HealthCheckHTTPS204},
			{ID: "plain", Name: "Plain", Strategy: "fallback", ServerIDs: []string{"edge-1", "edge-2"}},
		},
	}
	for i := 1; i <= 14; i++ {
		id := fmt.Sprintf("edge-%d", i)
		p.Servers = append(p.Servers, model.ProfileServer{ID: id, Name: id, Type: "vless", SecretRef: id})
		p.ServerGroups[0].ServerIDs = append(p.ServerGroups[0].ServerIDs, id)
		write(t, filepath.Join(dir, id), fmt.Sprintf(`{"type":"vless","server":"192.0.2.%d","port":443,"uuid":"00000000-0000-4000-8000-000000000001"}`, i))
	}
	for i := 1; i <= 34; i++ {
		id, group := fmt.Sprintf("rule-%d", i), "checked"
		if i == 34 {
			group = "plain"
		}
		p.Rules = append(p.Rules, model.Rule{
			ID: id, Name: id, Priority: i, Enabled: true,
			Condition: &model.Condition{Op: "domain", Value: id + ".example"},
			Action:    model.RouteAction{Kind: "GROUP", TargetID: group},
			Failure:   model.FailurePolicy{Kind: "BLOCK"},
		})
	}
	raw := encode(t, p)
	if !model.StrictJSON(raw, &p) || !p.Standalone() {
		t.Fatal("invalid fixture profile")
	}
	c, err := h.compileInventory(p, apply.Plan{Profile: raw}, nil)
	if err != nil {
		t.Fatal(err, c.Errors)
	}
	pins := map[string]string{}
	if err := h.pinProxies(p, pins, targets(c)); err != nil {
		t.Fatal(err)
	}
	body, err := h.artifact(p, c, pins)
	if err != nil {
		t.Fatal(err)
	}
	var cfg coreArtifact
	if err := json.Unmarshal(body, &cfg); err != nil {
		t.Fatal(err)
	}
	// Each domain predicate also emits a fail-closed rule for unknown evidence.
	if len(cfg.Rules) != 69 || len(cfg.Routes) != 69 || len(cfg.Proxies) != 14 || len(cfg.Bindings) != 14 ||
		bytes.Count(body, []byte(`"health_check":"https_204_60s"`)) != 33 || bytes.Count(body, []byte(`"health_check"`)) != 33 {
		t.Fatalf("unexpected artifact counts: rules=%d routes=%d proxies=%d bindings=%d", len(cfg.Rules), len(cfg.Routes), len(cfg.Proxies), len(cfg.Bindings))
	}
	i := 0
	for _, r := range cfg.Routes {
		if r.Primary == "" {
			if r.HealthCheck != "" || len(r.Fallback) != 0 {
				t.Fatalf("terminal rule carries checked chain: %+v", r)
			}
			continue
		}
		if i >= len(p.Rules) {
			t.Fatalf("unexpected proxy route: %+v", r)
		}
		members, mode := p.ServerGroups[0].ServerIDs, model.HealthCheckHTTPS204
		if i == 33 {
			members, mode = p.ServerGroups[1].ServerIDs, ""
		}
		if r.ID != p.Rules[i].ID || r.Primary != members[0] || !slices.Equal(r.Fallback, members[1:]) || r.HealthCheck != mode {
			t.Fatalf("route %d: %+v", i, r)
		}
		i++
	}
	if i != len(p.Rules) {
		t.Fatalf("got %d proxy routes", i)
	}
	delete(pins, "edge-14")
	if _, err := h.artifact(p, c, pins); !errors.Is(err, model.ErrProfile) {
		t.Fatalf("missing checked member pin: %v", err)
	}
}
