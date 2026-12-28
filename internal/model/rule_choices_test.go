package model

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func ruleChoicesProfile() Profile {
	p := Profile{
		SchemaVersion: ProfileSchema,
		ID:            "profile",
		Revision:      1,
		Subscriptions: List[Subscription]{{ID: "sub", Name: "Subscription", URLRef: "ref", Enabled: true}},
		WanBindings:   List[WanBinding]{},
		Devices:       List[Device]{},
		DeviceGroups:  List[DeviceGroup]{},
		Services:      List[Service]{},
		RuleSources:   List[RuleSource]{},
		DefaultAction: RouteAction{Kind: "BLOCK"},
	}
	var all, subscribed List[string]
	for i := 0; i < 14; i++ {
		id := fmt.Sprintf("s%d", i)
		s := ProfileServer{ID: id, Name: id, Type: "ss"}
		if i < 6 {
			s.SubscriptionID = "sub"
			subscribed = append(subscribed, id)
		}
		all = append(all, id)
		p.Servers = append(p.Servers, s)
	}
	p.ServerGroups = List[ServerGroup]{
		{ID: "pool", Name: "Auto", Strategy: "fallback", ServerIDs: all, HealthCheck: HealthCheckHTTPS204},
		{ID: "manual", Name: "Manual", Strategy: "select", ServerIDs: slices.Clone(all), SelectedID: all[9]},
		{ID: "subscription", Name: "Subscription", Strategy: "select", ServerIDs: subscribed, SelectedID: subscribed[2], SubscriptionID: "sub"},
	}
	choices := []RouteAction{
		{Kind: "GROUP", TargetID: "pool"},
		{Kind: "GROUP", TargetID: "manual"},
		{Kind: "DIRECT"},
		{Kind: "GROUP", TargetID: "subscription"},
	}
	p.Rules = List[Rule]{{
		ID:             "nikki_89",
		Name:           "Nikki 89",
		Priority:       89,
		Enabled:        true,
		Condition:      &Condition{Op: "protocol", Value: "tcp"},
		DeviceIDs:      List[string]{},
		DeviceGroupIDs: List[string]{},
		ServiceIDs:     List[string]{},
		Action:         choices[0],
		ActionChoices:  choices,
		Failure:        FailurePolicy{Kind: "BLOCK"},
	}}
	return p
}

func TestRuleActionChoicesSwitch(t *testing.T) {
	p := ruleChoicesProfile()
	choices := slices.Clone(p.Rules[0].ActionChoices)
	for _, choice := range choices {
		p.Rules[0].Action = choice
		if err := p.Validate(); err != nil {
			t.Fatalf("selecting %+v: %v", choice, err)
		}
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		var decoded Profile
		if !StrictJSON(raw, &decoded) || !decoded.Standalone() {
			t.Fatalf("round trip with active action %+v", choice)
		}
		if r := decoded.Rules[0]; r.Action != choice || !slices.Equal(r.ActionChoices, choices) {
			t.Fatalf("round trip changed the active action or choice order: %+v", r)
		}
		for i, group := range decoded.ServerGroups {
			if !slices.Equal(group.ServerIDs, p.ServerGroups[i].ServerIDs) {
				t.Fatalf("round trip changed members of %s", group.ID)
			}
		}
		p = decoded
	}
}

func TestRuleActionChoicesValidation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Profile, *Rule)
	}{
		{"empty", func(_ *Profile, r *Rule) { r.ActionChoices = []RouteAction{} }},
		{"one", func(_ *Profile, r *Rule) { r.ActionChoices = r.ActionChoices[:1] }},
		{"too many", func(p *Profile, r *Rule) { extendRuleChoices(p, r, 65) }},
		{"duplicate group", func(_ *Profile, r *Rule) { r.ActionChoices[3] = r.ActionChoices[1] }},
		{"duplicate direct", func(_ *Profile, r *Rule) { r.ActionChoices[3] = r.ActionChoices[2] }},
		{"missing inactive group on disabled rule", func(_ *Profile, r *Rule) {
			r.Enabled = false
			r.ActionChoices[3].TargetID = "absent"
		}},
		{"server as group", func(_ *Profile, r *Rule) { r.ActionChoices[3].TargetID = "s0" }},
		{"server action", func(_ *Profile, r *Rule) { r.ActionChoices[3] = RouteAction{Kind: "SERVER", TargetID: "s0"} }},
		{"target on direct", func(_ *Profile, r *Rule) { r.ActionChoices[2].TargetID = "s0" }},
		{"block choice", func(_ *Profile, r *Rule) { r.ActionChoices[3] = RouteAction{Kind: "BLOCK"} }},
		{"bypass choice", func(_ *Profile, r *Rule) { r.ActionChoices[3] = RouteAction{Kind: "BYPASS"} }},
		{"no checked fallback", func(_ *Profile, r *Rule) {
			r.ActionChoices = r.ActionChoices[1:]
			r.Action = r.ActionChoices[0]
		}},
		{"unchecked inactive fallback", func(p *Profile, _ *Rule) {
			p.ServerGroups[1].Strategy = "fallback"
			p.ServerGroups[1].SelectedID = ""
		}},
		{"unselected group", func(p *Profile, _ *Rule) { p.ServerGroups[1].SelectedID = "" }},
		{"unknown selected member", func(p *Profile, _ *Rule) { p.ServerGroups[1].SelectedID = "absent" }},
		{"nested checked group", func(p *Profile, _ *Rule) {
			g := &p.ServerGroups[1]
			g.ServerIDs, g.SelectedID = List[string]{"pool"}, "pool"
		}},
		{"duplicate leaf inside one group", func(p *Profile, _ *Rule) {
			p.ServerGroups[1].ServerIDs = append(p.ServerGroups[1].ServerIDs, "s0")
		}},
		{"active action missing from choices", func(_ *Profile, r *Rule) {
			r.Action = r.ActionChoices[3]
			r.ActionChoices = r.ActionChoices[:3]
		}},
		{"DIRECT failure with DIRECT active", func(_ *Profile, r *Rule) {
			r.Action = r.ActionChoices[2]
			r.Failure.Kind = "DIRECT"
		}},
		{"FALLBACK failure with select active", func(_ *Profile, r *Rule) {
			r.Action = r.ActionChoices[1]
			r.Failure = FailurePolicy{Kind: "FALLBACK", TargetID: "s0", Final: "BLOCK"}
		}},
		{"BLOCK failure with targets", func(_ *Profile, r *Rule) { r.Failure.Targets = []string{} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ruleChoicesProfile()
			tc.change(&p, &p.Rules[0])
			if err := p.Validate(); err != ErrProfile {
				t.Fatalf("want ErrProfile, got %v", err)
			}
		})
	}
	for _, n := range []int{2, 64} {
		p := ruleChoicesProfile()
		r := &p.Rules[0]
		r.ActionChoices = r.ActionChoices[:2]
		extendRuleChoices(&p, r, n)
		if err := p.Validate(); err != nil {
			t.Fatalf("%d choices: %v", n, err)
		}
	}
}

func extendRuleChoices(p *Profile, r *Rule, n int) {
	for len(r.ActionChoices) < n {
		g := p.ServerGroups[1]
		g.ID = fmt.Sprintf("choice%d", len(r.ActionChoices))
		p.ServerGroups = append(p.ServerGroups, g)
		r.ActionChoices = append(r.ActionChoices, RouteAction{Kind: "GROUP", TargetID: g.ID})
	}
}

func TestRuleActionChoicesWire(t *testing.T) {
	r := ruleChoicesProfile().Rules[0]
	legacy := r
	legacy.ActionChoices = nil
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "action_choices") {
		t.Fatalf("legacy rule emits action_choices: %s", raw)
	}
	if !StrictJSON(raw, &r) || r.ActionChoices != nil || r.Action != legacy.Action {
		t.Fatal("legacy rule failed to decode over a rule that had choices")
	}
	prefix := strings.TrimSuffix(string(raw), "}") + ","
	for _, extra := range []string{
		`"action_choices":null`,
		`"action_choices":[]`,
		`"action_choices":{}`,
		`"action_choices":[null,{"kind":"DIRECT"}]`,
		`"action_choices":[{"kind":"GROUP","target_id":"pool"},{"kind":"DIRECT","target_id":""}]`,
		`"action_choices":[{"kind":"GROUP","target_id":"pool"},{"kind":"DIRECT","target_id":null}]`,
		`"action_choices":[{"kind":"GROUP","target_id":"pool","extra":true},{"kind":"DIRECT"}]`,
		`"action_choices":[{"kind":"GROUP","target_id":"pool","target_id":"manual"},{"kind":"DIRECT"}]`,
		`"action_choices":[{"Kind":"GROUP","target_id":"pool"},{"kind":"DIRECT"}]`,
		`"Action_choices":[{"kind":"GROUP","target_id":"pool"},{"kind":"DIRECT"}]`,
		`"action_choices":[{"kind":"GROUP","target_id":"pool"},{"kind":"DIRECT"}],"action_choices":[{"kind":"GROUP","target_id":"pool"},{"kind":"DIRECT"}]`,
	} {
		if StrictJSON([]byte(prefix+extra+"}"), &Rule{}) {
			t.Errorf("strict JSON accepted %s", extra)
		}
	}
	for _, choices := range []string{"null", "[]"} {
		if json.Unmarshal([]byte(prefix+`"action_choices":`+choices+"}"), &Rule{}) == nil {
			t.Errorf("json.Unmarshal accepted %s", choices)
		}
	}
}
