package routing_test

import (
	. "github.com/wellboard/wellboard/internal/routing"
	"slices"
	"testing"
)

func TestNestedGroupChoice(t *testing.T) {
	_, inv, s := scenario()
	p := Profile{Default: Action{Kind: Group, Target: "choice"}}
	s.Groups = map[string]Pool{
		"choice": {Members: []string{"auto", "manual"}, Selected: "auto"},
		"auto":   {Members: []string{"fi", "nl"}, Ordered: true},
		"manual": {Members: []string{"de", "fr"}, Selected: "fr"},
	}
	check := func(want Action) {
		t.Helper()
		c := valid(t, p, inv, s)
		got := c.Simulate(Flow{Protocol: "TCP", DstPort: 443})
		if got.Action != want {
			t.Fatalf("want %v, got %+v", want, got)
		}
	}
	check(vpn("fi"))
	s.Servers["fi"] = Endpoint{}
	check(vpn("nl"))
	s.Servers["nl"] = Endpoint{}
	check(block)
	choice := s.Groups["choice"]
	choice.Selected = "manual"
	s.Groups["choice"] = choice
	check(vpn("fr"))
	s.Servers["fr"] = Endpoint{}
	check(block)
	for name, pool := range map[string]Pool{"cycle": {Members: []string{"choice"}, Ordered: true}, "missing": {Members: []string{"absent"}, Ordered: true}, "duplicate": {Members: []string{"de", "de"}, Ordered: true}} {
		s.Groups["manual"] = pool
		if len(Compile(p, inv, s).Errors) == 0 {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestV0SavedSelectOverridesCatalog(t *testing.T) {
	data := func(selection string) []byte {
		return []byte(`{"schema_version":1,"id":"profile","revision":1,
			"servers":[{"id":"fi"},{"id":"de"}],
			"server_groups":[{"id":"choice","strategy":"select","server_ids":["fi","de"]` + selection + `}],
			"default_action":{"kind":"GROUP","target_id":"choice"}}`)
	}
	_, _, s := scenario()
	s.Groups = map[string]Pool{"choice": {Ordered: true, Selected: "fi"}}
	c := CompileV0(data(`,"selected_id":"de"`), nil, s)
	if len(c.Errors) != 0 || !slices.Equal(c.CoreConfig.Rules, []string{"MATCH,de"}) || len(c.CoreConfig.Fallback) != 0 {
		t.Fatalf("saved choice: %+v, %v", c.CoreConfig, c.Errors)
	}
	for _, field := range []string{"", `,"selected_id":"absent"`} {
		c := CompileV0(data(field), nil, s)
		if len(c.Errors) == 0 || len(c.CoreConfig.Rules) != 0 {
			t.Fatalf("compiled invalid choice %q: %+v", field, c.CoreConfig)
		}
	}
}

func TestV0GroupStrategyOwnership(t *testing.T) {
	_, _, s := scenario()
	data := func(strategy, choice string) []byte {
		return []byte(`{"schema_version":1,"id":"profile","revision":1,
 "servers":[{"id":"fi"},{"id":"de"}],
 "server_groups":[{"id":"choice","strategy":"` + strategy + `","server_ids":["fi","de"]` + choice + `}],
 "default_action":{"kind":"GROUP","target_id":"choice"}}`)
	}
	for _, pool := range []Pool{{Ordered: true}, {Selected: "de"}, {}} {
		s.Groups = map[string]Pool{"choice": pool}
		for _, strategy := range []string{"unknown", "url-test", "load-balance", "select", ""} {
			c := CompileV0(data(strategy, ""), nil, s)
			if len(c.Errors) == 0 || len(c.CoreConfig.Rules) != 0 {
				t.Errorf("%q accepted catalog %+v: %v", strategy, pool, c.CoreConfig.Rules)
			}
		}
		for _, strategy := range []string{"ordered", "fallback"} {
			c := CompileV0(data(strategy, ""), nil, s)
			if len(c.Errors) != 0 || !slices.Equal(c.CoreConfig.Rules, []string{"MATCH,fi"}) || len(c.CoreConfig.Fallback) != 1 {
				t.Errorf("%q inherited catalog %+v: %+v %v", strategy, pool, c.CoreConfig, c.Errors)
			}
			c = CompileV0(data(strategy, `,"selected_id":"fi"`), nil, s)
			if len(c.Errors) == 0 || len(c.CoreConfig.Rules) != 0 {
				t.Errorf("%q accepted conflicting selected_id", strategy)
			}
		}
	}
}

func TestV0UnusedGroup(t *testing.T) {
	_, _, s := scenario()
	s.Groups = map[string]Pool{"unused": {Ordered: true}}
	for _, strategy := range []string{"unknown", "url-test", "load-balance", "select"} {
		profile := `{"schema_version":1,"id":"profile","revision":1,
 "servers":[{"id":"fi"},{"id":"de"}],
 "server_groups":[{"id":"unused","strategy":"` + strategy + `","server_ids":["de"]},
 {"id":"outer","strategy":"fallback","server_ids":["fi","unused"]}],`
		primary := `"default_action":{"kind":"SERVER","target_id":"fi"}`
		c := CompileV0([]byte(profile+primary+`}`), nil, s)
		if len(c.Errors) != 0 || !slices.Equal(c.CoreConfig.Rules, []string{"MATCH,fi"}) {
			t.Errorf("unused %s rejected primary: %v", strategy, c.Errors)
		}
		for _, used := range []string{`"default_action":{"kind":"GROUP","target_id":"outer"}`, primary + `,"default_failover":{"kind":"FALLBACK","targets":["unused"],"final":"BLOCK"}`} {
			c = CompileV0([]byte(profile+used+`}`), nil, s)
			if len(c.Errors) == 0 || len(c.CoreConfig.Rules) > 0 {
				t.Errorf("%s in fallback was not rejected", strategy)
			}
		}
	}
}
