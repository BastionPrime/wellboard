package model

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestProfileCorpus(t *testing.T) {
	raw, err := os.ReadFile("../../contracts/model/profile-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases map[string]struct {
		Valid   bool
		Profile json.RawMessage
	}
	if err = json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for name, c := range cases {
		var p Profile
		if (StrictJSON(c.Profile, &p) && p.Validate() == nil) != c.Valid {
			t.Error(name)
		}
	}
	var p Profile
	if !StrictJSON(cases["geo"].Profile, &p) || p.Validate() != nil {
		t.Fatal("geo")
	}
	for _, id := range []string{"unknown", "geo", "a"} {
		p.Geography[0].Countries["de"] = RouteAction{"MESH", id}
		if p.Validate() == nil {
			t.Fatal(id)
		}
	}
	p.Geography[0].Countries["de"] = RouteAction{"SERVER", "a"}
	if p.Validate() == nil {
		t.Fatal("primary repeated inside group")
	}
	p.Geography[0].Countries["de"] = RouteAction{"BLOCK", ""}
	p.DefaultFailover.Targets = []string{"ab", "b"}
	if p.Validate() == nil {
		t.Fatal("expanded duplicate")
	}
	p.DefaultFailover.Targets = []string{"ab", "c"}
	p.DefaultAction.TargetID = "inferit"
	if p.Validate() == nil {
		t.Fatal("mesh is not a geo policy")
	}
}
func TestProfileCollections(t *testing.T) {
	b, e := json.Marshal(Profile{Rules: List[Rule]{{}}, Services: List[Service]{{}}})
	if e != nil || bytes.Contains(b, []byte("null")) {
		t.Fatal(string(b), e)
	}
}

func TestProfileWireFields(t *testing.T) {
	for _, tc := range []struct {
		raw string
		dst any
	}{
		{`{"kind":"BLOCK","target_id":""}`, &RouteAction{}},
		{`{"kind":"BYPASS","target_id":""}`, &RouteAction{}},
		{`{"kind":"DIRECT","unknown":true}`, &RouteAction{}},
		{`{"kind":"BLOCK","target_id":""}`, &FailurePolicy{}},
		{`{"kind":"DIRECT","final":""}`, &FailurePolicy{}},
		{`{"kind":"FALLBACK","targets":["a"],"target_id":"","final":"BLOCK"}`, &FailurePolicy{}},
		{`{"id":"s","name":"s","url_ref":"ref"}`, &Subscription{}},
		{`{"id":"a","name":"a","type":"ss"}`, &ProfileServer{}},
		{`{"id":"w","interface":"wan"}`, &WanBinding{}},
		{`{"strategy":"select","selected_id":null}`, &ServerGroup{}},
		{`{"strategy":"select","selected_id":""}`, &ServerGroup{}},
	} {
		if StrictJSON([]byte(tc.raw), tc.dst) {
			t.Errorf("decoded %s", tc.raw)
		}
	}
}

func TestStandalone(t *testing.T) {
	p := Profile{ID: "profile", SchemaVersion: 1, Revision: 1, DefaultAction: RouteAction{Kind: "DIRECT"}}
	raw, _ := json.Marshal(p)
	if err := json.Unmarshal(raw, &p); err != nil || !p.Standalone() {
		t.Fatal("DIRECT")
	}
	p.Servers = []ProfileServer{{ID: "edge", Name: "Edge", Type: "vless"}}
	p.ServerGroups = []ServerGroup{{ID: "pool", Name: "Pool", Strategy: "ordered", ServerIDs: []string{"edge"}}}
	p.DefaultAction = RouteAction{Kind: "GROUP", TargetID: "pool"}
	if !p.Standalone() {
		t.Fatal("ordinary group")
	}
	for _, kind := range []string{"MESH", "GEO_AUTO", "UNKNOWN", "BYPASS"} {
		q := p
		q.DefaultAction = RouteAction{Kind: kind}
		if q.Standalone() {
			t.Fatal(kind)
		}
	}
	p.WanBindings = []WanBinding{{ID: "wanb", Interface: "uplink2", Strict: true}}
	p.Servers[0].WanBindingID = "wanb"
	if !p.Standalone() {
		t.Fatal("strict WAN binding on an ordinary group should not require mesh")
	}
	p.WanBindings[0].Strict = false
	if p.Standalone() {
		t.Fatal("non-strict pin")
	}
	p.WanBindings[0].Strict = true
	p.WanBindings = append(p.WanBindings, WanBinding{ID: "wan", Interface: "uplink2", Strict: true})
	if p.Standalone() {
		t.Fatal("shared uplink device")
	}
	p.WanBindings[1].Interface = "uplink1"
	if !p.Standalone() {
		t.Fatal("two independent pins")
	}
	p.Servers[0].WanBindingID = "unknown"
	if p.Standalone() {
		t.Fatal("unknown WAN")
	}
	p.Servers[0].WanBindingID = "wanb"
	p.MeshEndpoints = []MeshEndpoint{{ID: "mesh", Interface: "wg1"}}
	if p.Standalone() {
		t.Fatal("mesh inventory")
	}
	p.Geography = []GeoPolicy{{ID: "geo", Countries: map[string]RouteAction{"de": {Kind: "MESH", TargetID: "mesh"}}, Default: RouteAction{Kind: "BLOCK"}}}
	p.DefaultAction = RouteAction{Kind: "GEO_AUTO", TargetID: "geo"}
	if p.Validate() != nil || p.Standalone() {
		t.Fatal("indirect mesh")
	}
}

func TestNestedGroupValidation(t *testing.T) {
	p := Profile{ID: "profile", SchemaVersion: 1, Revision: 1, DefaultAction: RouteAction{Kind: "GROUP", TargetID: "root"}, Servers: []ProfileServer{{ID: "fi", Name: "FI", Type: "vless"}, {ID: "nl", Name: "NL", Type: "vless"}, {ID: "vn", Name: "VN", Type: "vless"}}, ServerGroups: []ServerGroup{{ID: "root", Name: "Root", Strategy: "ordered", ServerIDs: []string{"eu", "vn"}}, {ID: "eu", Name: "Europe", Strategy: "fallback", ServerIDs: []string{"fi", "nl"}}}}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if !StrictJSON(raw, &p) || !p.Standalone() {
		t.Fatal("forward reference rejected")
	}
	if p.ServerGroups[0].ServerIDs[0] != "eu" {
		t.Fatal("group flattened in profile")
	}
	p.DefaultFailover = &FailurePolicy{Kind: "FALLBACK", TargetID: "fi", Final: "BLOCK"}
	if p.Validate() == nil {
		t.Fatal("nested primary reused as reserve")
	}
	p.DefaultFailover = nil
	p.DefaultAction = RouteAction{Kind: "DIRECT"}
	for _, members := range [][]string{{"root"}, {"eu"}, {"unknown"}, {"fi", "fi"}, {"fi", "vn"}} {
		p.ServerGroups[1].ServerIDs = members
		if p.Validate() == nil {
			t.Errorf("accepted invalid inactive branch %v", members)
		}
	}
}

func TestSavedSelectValidation(t *testing.T) {
	p := Profile{
		ID: "profile", SchemaVersion: 1, Revision: 1,
		Servers: []ProfileServer{{ID: "a", Name: "A", Type: "vless"}, {ID: "b", Name: "B", Type: "vless"}},
		ServerGroups: []ServerGroup{
			{ID: "outer", Name: "Outer", Strategy: "select", ServerIDs: []string{"a", "inner"}, SelectedID: "inner"},
			{ID: "inner", Name: "Inner", Strategy: "select", ServerIDs: []string{"b"}, SelectedID: "b"},
		},
		DefaultAction:   RouteAction{Kind: "GROUP", TargetID: "outer"},
		DefaultFailover: &FailurePolicy{Kind: "FALLBACK", TargetID: "a", Final: "BLOCK"},
	}
	raw, err := json.Marshal(p)
	if err != nil || !StrictJSON(raw, &p) || !p.Standalone() || p.ServerGroups[0].SelectedID != "inner" {
		t.Fatal("saved nested selection did not round-trip", err)
	}
	p.DefaultFailover.TargetID = "b"
	if p.Validate() == nil {
		t.Fatal("selected leaf repeated in explicit failover")
	}
	p.DefaultFailover = nil
	p.ServerGroups[0].SelectedID = "b"
	if p.Validate() == nil {
		t.Fatal("selected a descendant rather than a direct member")
	}
	p.ServerGroups[0].SelectedID = "inner"
	p.ServerGroups[0].Strategy = "fallback"
	if p.Validate() == nil {
		t.Fatal("accepted selection on non-select group")
	}
	p.ServerGroups[0].Strategy = "select"
	p.ServerGroups[0].SelectedID = ""
	if p.Validate() != nil || p.Standalone() {
		t.Fatal("legacy select must remain valid but unsupported in standalone")
	}
	p.ServerGroups[0].SelectedID = "a"
	p.ServerGroups[1].ServerIDs = []string{"b", "outer"}
	if p.Validate() == nil {
		t.Fatal("accepted cycle in an unselected branch")
	}
}

func TestSubscriptionBoundGroup(t *testing.T) {
	p := Profile{
		ID: "profile", SchemaVersion: 1, Revision: 1,
		DefaultAction: RouteAction{Kind: "GROUP", TargetID: "pool"},
		Subscriptions: []Subscription{
			{ID: "feed", Name: "Feed", URLRef: "feed-ref", Enabled: true},
			{ID: "other-feed", Name: "Other feed", URLRef: "other-ref", Enabled: true},
			{ID: "empty-feed", Name: "Empty feed", URLRef: "empty-ref", Enabled: true},
		},
		Servers: []ProfileServer{
			{ID: "a", Name: "A", Type: "vless", SubscriptionID: "feed"},
			{ID: "b", Name: "B", Type: "vless", SubscriptionID: "feed", Disabled: true},
			{ID: "c", Name: "C", Type: "vless", SubscriptionID: "feed", Missing: true},
			{ID: "foreign", Name: "Foreign", Type: "vless", SubscriptionID: "other-feed"},
			{ID: "manual", Name: "Manual", Type: "vless"},
		},
		ServerGroups: []ServerGroup{
			{ID: "pool", Name: "Pool", Strategy: "select", ServerIDs: []string{"c", "a", "b"}, SelectedID: "c", SubscriptionID: "feed"},
			{ID: "nested", Name: "Nested", Strategy: "ordered", ServerIDs: []string{"manual"}},
		},
	}
	raw, err := json.Marshal(p)
	if err != nil || !StrictJSON(raw, &p) || !p.Standalone() || p.ServerGroups[0].SubscriptionID != "feed" ||
		!slices.Equal(p.ServerGroups[0].ServerIDs, []string{"c", "a", "b"}) || p.ServerGroups[0].SelectedID != "c" {
		t.Fatal("bound group failed round-trip", err)
	}
	for _, tc := range []struct {
		name, subscription, strategy, selected string
		ids                                    []string
		valid                                  bool
	}{
		{"ordered", "feed", "ordered", "", []string{"b", "c", "a"}, true},
		{"fallback", "feed", "fallback", "", []string{"a", "b", "c"}, true},
		{"select without choice", "feed", "select", "", []string{"a", "b", "c"}, true},
		{"without binding", "", "url-test", "", []string{"nested", "a"}, true},
		{"missing disabled server", "feed", "ordered", "", []string{"a", "c"}, false},
		{"missing missing server", "feed", "ordered", "", []string{"a", "b"}, false},
		{"foreign feed member", "feed", "ordered", "", []string{"a", "b", "foreign"}, false},
		{"manual member", "feed", "ordered", "", []string{"a", "b", "manual"}, false},
		{"nested group member", "feed", "ordered", "", []string{"a", "b", "nested"}, false},
		{"duplicate member", "feed", "ordered", "", []string{"a", "a", "b"}, false},
		{"unknown feed", "unknown", "ordered", "", []string{"a"}, false},
		{"server is not feed", "a", "ordered", "", []string{"a"}, false},
		{"empty feed", "empty-feed", "ordered", "", []string{}, false},
		{"url-test", "feed", "url-test", "", []string{"a", "b", "c"}, false},
		{"load-balance", "feed", "load-balance", "", []string{"a", "b", "c"}, false},
		{"selection outside group", "feed", "select", "foreign", []string{"a", "b", "c"}, false},
		{"selection on ordered group", "feed", "ordered", "a", []string{"a", "b", "c"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p.ServerGroups[0] = ServerGroup{ID: "pool", Name: "Pool", Strategy: tc.strategy, SubscriptionID: tc.subscription, SelectedID: tc.selected, ServerIDs: tc.ids}
			if err := p.Validate(); (err == nil) != tc.valid {
				t.Fatal(err)
			}
		})
	}
}

func TestServerGroupSubscriptionWire(t *testing.T) {
	for _, value := range []string{`null`, `""`, `"bad id"`, `123`} {
		var g ServerGroup
		if StrictJSON([]byte(`{"subscription_id":`+value+`}`), &g) {
			t.Errorf("accepted subscription_id %s", value)
		}
	}
	var g ServerGroup
	if !StrictJSON([]byte(`{"id":"pool"}`), &g) || g.SubscriptionID != "" {
		t.Fatal("omitted subscription ID must remain valid")
	}
	raw, err := json.Marshal(g)
	if err != nil || bytes.Contains(raw, []byte(`"subscription_id"`)) {
		t.Fatal("empty subscription ID must be omitted", err)
	}
}

func TestTagBoundGroup(t *testing.T) {
	p := Profile{
		ID: "profile", SchemaVersion: 1, Revision: 1,
		DefaultAction: RouteAction{Kind: "GROUP", TargetID: "pool"},
		Subscriptions: []Subscription{{ID: "feed", Name: "Feed", URLRef: "ref", Enabled: true}},
		Servers: []ProfileServer{
			{ID: "a", Name: "A", Type: "vless", Tags: List[string]{"Европа.١", "Европа.٢"}},
			{ID: "b", Name: "B", Type: "vless", Disabled: true, Tags: List[string]{"Европа.١"}},
			{ID: "c", Name: "C", Type: "vless", Missing: true, SubscriptionID: "feed", Tags: List[string]{"Европа.١"}},
			{ID: "d", Name: "D", Type: "vless", Tags: List[string]{"европа.١"}},
		},
		ServerGroups: []ServerGroup{
			{ID: "pool", Name: "Pool", Strategy: "select", ServerIDs: []string{"c", "a", "b"}, SelectedID: "c", Tag: "Европа.١"},
			{ID: "nested", Name: "Nested", Strategy: "ordered", ServerIDs: []string{"d"}},
		},
	}
	raw, err := json.Marshal(p)
	if err != nil || !StrictJSON(raw, &p) || !p.Standalone() || p.ServerGroups[0].Tag != "Европа.١" ||
		!slices.Equal(p.ServerGroups[0].ServerIDs, []string{"c", "a", "b"}) || p.ServerGroups[0].SelectedID != "c" ||
		!slices.Equal(p.Servers[0].Tags, []string{"Европа.١", "Европа.٢"}) {
		t.Fatal("tag-bound group failed round-trip", err)
	}
	for _, tc := range []struct {
		name   string
		change func(*ServerGroup)
	}{
		{"ordered", func(g *ServerGroup) { g.Strategy, g.SelectedID = "ordered", "" }},
		{"fallback", func(g *ServerGroup) { g.Strategy, g.SelectedID = "fallback", "" }},
		{"case-sensitive match", func(g *ServerGroup) { g.Tag, g.SelectedID, g.ServerIDs = "европа.١", "d", []string{"d"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := p.ServerGroups[0]
			tc.change(&p.ServerGroups[0])
			defer func() { p.ServerGroups[0] = g }()
			if err := p.Validate(); err != nil {
				t.Fatal(err)
			}
		})
	}
	for _, tc := range []struct {
		name   string
		change func(*ServerGroup)
	}{
		{"missing disabled", func(g *ServerGroup) { g.ServerIDs = []string{"a", "c"} }},
		{"missing missing", func(g *ServerGroup) { g.ServerIDs, g.SelectedID = []string{"a", "b"}, "a" }},
		{"wrong case member", func(g *ServerGroup) { g.ServerIDs = []string{"a", "c", "d"} }},
		{"unknown tag", func(g *ServerGroup) { g.Tag = "unknown" }},
		{"invalid tag", func(g *ServerGroup) { g.Tag = "-bad" }},
		{"nested group", func(g *ServerGroup) { g.ServerIDs = []string{"a", "c", "nested"} }},
		{"duplicate", func(g *ServerGroup) { g.ServerIDs = []string{"a", "c", "c"} }},
		{"subscription and tag", func(g *ServerGroup) { g.SubscriptionID, g.ServerIDs = "feed", []string{"c"} }},
		{"unsupported strategy", func(g *ServerGroup) { g.Strategy, g.SelectedID = "url-test", "" }},
		{"bad selected ID", func(g *ServerGroup) { g.SelectedID = "d" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := p.ServerGroups[0]
			tc.change(&p.ServerGroups[0])
			defer func() { p.ServerGroups[0] = g }()
			if p.Validate() == nil {
				t.Fatal("invalid group accepted")
			}
		})
	}
}

func TestServerTagValidation(t *testing.T) {
	p := Profile{ID: "profile", SchemaVersion: 1, Revision: 1, DefaultAction: RouteAction{Kind: "DIRECT"},
		Servers: []ProfileServer{{ID: "a", Name: "A", Type: "vless"}}}
	raw, err := json.Marshal(p)
	if err != nil || !StrictJSON(raw, &p) || p.Validate() != nil {
		t.Fatal("base profile", err)
	}
	limit := List[string]{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k", "l", "m", "n", "o", "p"}
	for _, tc := range []struct {
		tags  List[string]
		valid bool
	}{
		{nil, true}, {List[string]{}, true}, {limit, true}, {append(slices.Clone(limit), "q"), false},
		{List[string]{"A", "a", "١_北.𐐀-9"}, true}, {List[string]{"a", "a"}, false},
		{List[string]{strings.Repeat("界", 32)}, true}, {List[string]{strings.Repeat("界", 33)}, false},
		{List[string]{""}, false}, {List[string]{"_a"}, false}, {List[string]{"a/b"}, false},
		{List[string]{"a💡"}, false}, {List[string]{"a\n"}, false}, {List[string]{"a\u0301"}, false},
	} {
		p.Servers[0].Tags = tc.tags
		if err := p.Validate(); (err == nil) != tc.valid {
			t.Errorf("tags %q: %v", tc.tags, err)
		}
	}
	for _, raw := range []string{`{"disabled":false}`, `{"disabled":false,"tags":[]}`} {
		if !StrictJSON([]byte(raw), new(ProfileServer)) {
			t.Errorf("rejected %s", raw)
		}
	}
	for _, raw := range []string{`{"disabled":false,"tags":null}`, `{"disabled":false,"tags":"a"}`} {
		if json.Unmarshal([]byte(raw), new(ProfileServer)) == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	for _, raw := range []string{`{"tag":null}`, `{"tag":""}`, `{"tag":".a"}`} {
		if json.Unmarshal([]byte(raw), new(ServerGroup)) == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestHealthCheckGroupValidation(t *testing.T) {
	base := func() Profile {
		p := Profile{
			ID: "profile", SchemaVersion: 1, Revision: 1,
			Servers:       []ProfileServer{{ID: "a", Name: "A", Type: "vless"}, {ID: "b", Name: "B", Type: "vless"}},
			ServerGroups:  []ServerGroup{{ID: "pool", Name: "Pool", Strategy: "fallback", HealthCheck: HealthCheckHTTPS204, ServerIDs: []string{"a", "b"}}},
			DefaultAction: RouteAction{Kind: "GROUP", TargetID: "pool"},
		}
		raw, err := json.Marshal(p)
		if err != nil || !StrictJSON(raw, &p) || !p.Standalone() || p.ServerGroups[0].HealthCheck != HealthCheckHTTPS204 {
			t.Fatal("checked group did not round-trip", err)
		}
		return p
	}
	for name, mutate := range map[string]func(*Profile){
		"unknown":      func(p *Profile) { p.ServerGroups[0].HealthCheck = "other" },
		"ordered":      func(p *Profile) { p.ServerGroups[0].Strategy = "ordered" },
		"selected":     func(p *Profile) { p.ServerGroups[0].SelectedID = "a" },
		"subscription": func(p *Profile) { p.ServerGroups[0].SubscriptionID = "sub" },
		"tag":          func(p *Profile) { p.ServerGroups[0].Tag = "tag" },
		"single":       func(p *Profile) { p.ServerGroups[0].ServerIDs = []string{"a"} },
		"duplicate":    func(p *Profile) { p.ServerGroups[0].ServerIDs = []string{"a", "a"} },
		"missing ref":  func(p *Profile) { p.ServerGroups[0].ServerIDs = []string{"a", "missing"} },
		"nested": func(p *Profile) {
			p.ServerGroups = append(p.ServerGroups, ServerGroup{ID: "outer", Name: "Outer", Strategy: "ordered", ServerIDs: []string{"pool"}})
		},
		"direct": func(p *Profile) { p.DefaultFailover = &FailurePolicy{Kind: "DIRECT"} },
		"extra fallback": func(p *Profile) {
			p.Servers = append(p.Servers, ProfileServer{ID: "c", Name: "C", Type: "vless"})
			p.DefaultFailover = &FailurePolicy{Kind: "FALLBACK", TargetID: "c", Final: "BLOCK"}
		},
		"fallback target": func(p *Profile) {
			p.DefaultAction = RouteAction{Kind: "SERVER", TargetID: "c"}
			p.Servers = append(p.Servers, ProfileServer{ID: "c", Name: "C", Type: "vless"})
			p.DefaultFailover = &FailurePolicy{Kind: "FALLBACK", TargetID: "pool", Final: "BLOCK"}
		},
		"geography": func(p *Profile) {
			p.Geography = []GeoPolicy{{ID: "geo", Default: p.DefaultAction, Countries: map[string]RouteAction{"de": {Kind: "BLOCK"}}}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := base()
			mutate(&p)
			if p.Validate() == nil {
				t.Fatal("accepted invalid checked group composition")
			}
		})
	}
	p := base()
	for i := 2; i < 65; i++ {
		id := fmt.Sprintf("edge-%d", i)
		p.Servers = append(p.Servers, ProfileServer{ID: id, Name: id, Type: "vless"})
		p.ServerGroups[0].ServerIDs = append(p.ServerGroups[0].ServerIDs, id)
	}
	if p.Validate() == nil {
		t.Fatal("accepted 65 members")
	}
	p.ServerGroups[0].ServerIDs = p.ServerGroups[0].ServerIDs[:64]
	if err := p.Validate(); err != nil {
		t.Fatal("rejected 64 members", err)
	}
	for _, mode := range []string{`""`, `"https_204_60s"`, `"unknown"`, `null`, `false`} {
		var g ServerGroup
		ok := StrictJSON([]byte(`{"health_check":`+mode+`}`), &g)
		if ok != (mode == `""` || mode == `"https_204_60s"`) {
			t.Fatalf("unexpected result for %s: %v", mode, ok)
		}
	}
}
