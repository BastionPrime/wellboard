package migration

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/routing"
)

func TestManualTerminalPair(t *testing.T) {
	const data = `mode: rule
proxies: [{name: North, type: ss, udp: true}, {name: South, type: vless, udp: true}, {name: Other, type: ss, udp: true}]
proxy-groups:
  - {name: Pool, type: fallback, proxies: [North, South], ` + healthOptions + `}
  - {name: Menu, type: select, proxies: [Pool, DIRECT, Manual, ByDelay]}
  - {name: Manual, type: select, proxies: [Other, North]}
  - {name: ByDelay, type: url-test, include-all: true}
rules: ["DOMAIN,test.invalid,REJECT", "MATCH,Menu", "MATCH,Manual"]
`
	for _, tc := range []struct{ name, want string }{
		{"both", "tcp_udp"}, {"tcp_only", "tcp"}, {"mixed", "terminal_pair_udp_mismatch"},
		{"invalid_udp", "terminal_pair_udp_options"}, {"smux", "terminal_pair_udp_options"},
		{"absent_evidence", "terminal_pair_udp_evidence"}, {"disagree", "terminal_pair_udp_evidence"},
		{"unconfirmed_default", "terminal_pair_selection"}, {"unusable_default", "terminal_pair_udp_default"},
		{"invalid_last", "terminal_pair_shape"}, {"first_extra", "terminal_pair_shape"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := parsePolicyWithLists([]byte(data), nil, true)
			if err != nil {
				t.Fatal(err)
			}
			withUDP := tc.name != "tcp_only" && tc.name != "unusable_default"
			p.servers["North"]["udp"], p.servers["South"]["udp"] = withUDP, withUDP
			entries := []nikkiSelector104{
				{name: "Menu", kind: "Selector", now: "Pool", all: p.groups["Menu"].members, udpKnown: true, udp: withUDP},
				{name: "Pool", kind: "Fallback", now: "North", all: p.groups["Pool"].members, automatic: true, udpKnown: true, udp: withUDP},
				{name: "Manual", kind: "Selector", now: "Other", all: p.groups["Manual"].members, udpKnown: true, udp: true},
			}
			sel := &manualSelection{read: func() ([]nikkiSelector104, string) { return entries, "" }}
			if err := sel.record(p, entries, map[string]string{"Menu": "Pool", "Manual": "Other"}); err != nil || sel.verify() != nil {
				t.Fatal("invalid fixture")
			}
			p.projection = ManualProjection{SelectedBranches: 1, InactiveChoices: 3}
			switch tc.name {
			case "mixed":
				p.servers["South"]["udp"] = false
			case "invalid_udp":
				p.servers["South"]["udp"] = "true"
			case "smux":
				p.servers["South"]["smux"] = map[string]any{"enabled": true}
			case "absent_evidence":
				p.selection.selectors[1].udpKnown = false
			case "disagree":
				p.selection.selectors[1].udp = false
			case "unconfirmed_default":
				p.selection.selectors[2].explicit = ""
			case "unusable_default":
				p.selection.selectors[2].udp = false
			case "invalid_last":
				p.rows[2].Type = "DOMAIN"
			case "first_extra":
				p.rows[1].Raw += ",extra"
			}
			targets := map[string]model.RouteAction{"Pool": {Kind: "GROUP", TargetID: "pool"}, "Menu": {Kind: "GROUP", TargetID: "pool"}, "Manual": {Kind: "GROUP", TargetID: "last"}}
			cond, err := p.terminalPair(targets)
			if strings.HasPrefix(tc.want, "terminal_pair_") {
				if reason, pos, count := NikkiRouteDiagnostic(err); reason != tc.want || pos != 2 || count != 3 || cond != nil {
					t.Fatal("unexpected refusal", reason)
				}
				return
			}
			if err != nil || cond == nil || p.projection.FirstMatch != tc.want {
				t.Fatal("lost terminal pair", err)
			}
			entries[1].udp = !entries[1].udp
			if !errors.Is(sel.verify(), ErrNikkiRules104) {
				t.Fatal("accepted changed UDP support")
			}
			base := model.Profile{ID: "lab", SchemaVersion: 1, Revision: 1, DefaultAction: model.RouteAction{Kind: "BLOCK"},
				Servers: []model.ProfileServer{{ID: "n", Name: "North", Type: "ss"}, {ID: "s", Name: "South", Type: "vless"}, {ID: "x", Name: "Other", Type: "ss"}},
				ServerGroups: []model.ServerGroup{
					{ID: "pool", Name: "Pool", ServerIDs: []string{"n", "s"}, Strategy: "fallback", HealthCheck: model.HealthCheckHTTPS204},
					{ID: "last", Name: "Manual", ServerIDs: []string{"x", "n"}, Strategy: "select", SelectedID: "x"},
				},
			}
			b, err := json.Marshal(base)
			if err != nil || !model.StrictJSON(b, &base) || !base.Standalone() {
				t.Fatal("invalid base profile")
			}
			if _, err := StageNikkiRules(base, p.rows, targets); err == nil {
				t.Fatal("early match without confirmed policy")
			}
			got, err := stageNikkiPolicy104(base, p.rows, targets, nil, cond)
			if err != nil || !got.Standalone() || len(got.Rules) != 2 || got.DefaultAction != targets["Manual"] || got.Rules[1].Action != targets["Pool"] {
				t.Fatal("lost rule or order", err)
			}
			wire, err := json.Marshal(got)
			c := routing.CompileV0(wire, nil, routing.Sources{Servers: map[string]routing.Endpoint{"n": {Available: true}, "s": {Available: true}, "x": {Available: true}}})
			if err != nil || len(c.Errors) != 0 || len(c.CoreConfig.HealthCheck) != 1 || c.CoreConfig.Rules[len(c.CoreConfig.Rules)-1] != "MATCH,x" {
				t.Fatal("pair compilation", c.Errors)
			}
			for _, network := range []string{"tcp", "udp"} {
				d := c.Simulate(routing.Flow{Domain: "other.invalid", Protocol: network, DstPort: 443})
				if network == "udp" && !withUDP {
					if d.RuleID != "default" || d.Action.Target != "x" {
						t.Fatal("UDP lost the second match")
					}
				} else if d.RuleID != "nikki_2" || d.Action.Target != "n" || d.Next.Target != "s" {
					t.Fatal("lost the first match")
				}
			}
		})
	}
}
