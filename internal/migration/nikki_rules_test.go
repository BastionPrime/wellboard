package migration

import (
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/nikki"
	"github.com/wellboard/wellboard/internal/routing"
)

func TestStageNikkiRules(t *testing.T) {
	old := nikki.RunConfigPath
	nikki.RunConfigPath = filepath.Join(t.TempDir(), "config.yaml")
	t.Cleanup(func() { nikki.RunConfigPath = old })
	load := func(body string) []nikki.ExternalRule {
		t.Helper()
		if err := os.WriteFile(nikki.RunConfigPath, []byte("rules:\n"+body), 0600); err != nil {
			t.Fatal(err)
		}
		rows, _, err := nikki.LoadExternalRules()
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	var base model.Profile
	if err := json.Unmarshal([]byte(`{"schema_version":1,"id":"lab","revision":1,"subscriptions":[],"servers":[{"id":"edge","name":"Lab","type":"vless","disabled":false}],"server_groups":[],"wan_bindings":[],"devices":[],"device_groups":[],"services":[],"rule_sources":[],"rules":[],"default_action":{"kind":"BLOCK"}}`), &base); err != nil {
		t.Fatal(err)
	}
	targets := map[string]model.RouteAction{"Lab": {Kind: "SERVER", TargetID: "edge"}}
	t.Run("private without DNS", func(t *testing.T) {
		candidate, err := StageNikkiRules(base, load("  - GEOIP,private,DIRECT,no-resolve\n  - MATCH,REJECT"), targets)
		if err != nil || len(candidate.Rules) != 1 || candidate.Rules[0].Condition.Op != "geoip_no_resolve" || candidate.Rules[0].Condition.Value != "PRIVATE" {
			t.Fatal(candidate, err)
		}
	})
	t.Run("destination prefixes without DNS", func(t *testing.T) {
		rows := load("  - IP-CIDR,192.0.2.0/24,DIRECT,no-resolve\n  - IP-CIDR6,2001:db8::/32,DIRECT,no-resolve\n  - MATCH,REJECT")
		p, err := StageNikkiRules(base, rows, targets)
		if err != nil || len(p.Rules) != 2 || p.Rules[0].Condition.Op != "cidr_no_resolve" || p.Rules[1].Condition.Op != "cidr_no_resolve" {
			t.Fatal(err)
		}
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		c := routing.CompileV0(raw, nil, routing.Sources{})
		if len(c.Errors) != 0 {
			t.Fatal(c.Errors)
		}
		for _, tc := range []struct{ addr, id string }{{"192.0.2.12", "nikki_1"}, {"2001:db8::12", "nikki_2"}, {"203.0.113.1", "default"}, {"", "default"}} {
			ip, _ := netip.ParseAddr(tc.addr)
			got := c.Simulate(routing.Flow{Domain: "example.org", IP: ip, Protocol: "TCP", DstPort: 443})
			if got.RuleID != tc.id {
				t.Fatal(tc, got)
			}
		}
	})
	t.Run("process name", func(t *testing.T) {
		candidate, err := StageNikkiRules(base, load("  - PROCESS-NAME,bittorrent,DIRECT\n  - MATCH,REJECT"), targets)
		if err != nil || len(candidate.Rules) != 1 || candidate.Rules[0].Condition.Op != "process_name" || candidate.Rules[0].Condition.Value != "bittorrent" {
			t.Fatal(candidate, err)
		}
		raw, err := json.Marshal(candidate)
		if err != nil {
			t.Fatal(err)
		}
		c := routing.CompileV0(raw, nil, routing.Sources{})
		if len(c.Errors) > 0 || c.CoreConfig.Rules[0] != "PROCESS-NAME,bittorrent,DIRECT" {
			t.Fatal(c.Errors, c.CoreConfig.Rules)
		}
	})
	t.Run("geo categories", func(t *testing.T) {
		rows := load(`  - GEOSITE,category-ru,DIRECT
  - GEOIP,ru,REJECT
  - GEOIP,re-filter,Lab
  - GEOSITE,google-gemini,Lab
  - MATCH,REJECT
`)
		candidate, err := StageNikkiRules(base, rows, targets)
		if err != nil {
			t.Fatal(err)
		}
		if len(candidate.Rules) != 4 || candidate.DefaultAction.Kind != "BLOCK" {
			t.Fatal(candidate)
		}
		for i, want := range []struct{ op, value, action, target string }{{"geosite", "category-ru", "DIRECT", ""}, {"geoip", "RU", "BLOCK", ""}, {"geoip", "RE-FILTER", "SERVER", "edge"}, {"geosite", "google-gemini", "SERVER", "edge"}} {
			r := candidate.Rules[i]
			if r.Priority != i+1 || r.Condition.Op != want.op || r.Condition.Value != want.value || r.Action.Kind != want.action || r.Action.TargetID != want.target {
				t.Fatal(i, r)
			}
		}
	})
	t.Run("IPv6 destination and exception order", func(t *testing.T) {
		rows := load(`  - IP-CIDR6,2001:db8:1::/48,DIRECT
  - IP-CIDR6,2001:db8::/32,REJECT
  - MATCH,DIRECT
`)
		candidate, err := StageNikkiRules(base, rows, targets)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(candidate)
		if err != nil {
			t.Fatal(err)
		}
		compiled := routing.CompileV0(raw, nil, routing.Sources{})
		if len(compiled.Errors) != 0 {
			t.Fatal(compiled.Errors)
		}
		for _, tc := range []struct{ ip, id, action string }{
			{"2001:db8:1::1", "nikki_1", "DIRECT"},
			{"2001:db8:2::1", "nikki_2", "BLOCK"},
			{"2001:db9::1", "default", "DIRECT"},
			{"192.0.2.1", "default", "DIRECT"},
		} {
			got := compiled.Simulate(routing.Flow{IP: netip.MustParseAddr(tc.ip), Protocol: "TCP", DstPort: 443})
			if got.RuleID != tc.id || got.Action.Kind != tc.action {
				t.Errorf("%s: %+v", tc.ip, got)
			}
		}
	})
	rows := load(`  - DOMAIN,local.example.org,DIRECT
  - DOMAIN-SUFFIX,example.org,Lab
  - DOMAIN-SUFFIX,example.org,REJECT
  - DST-PORT,443,DIRECT
  - MATCH,REJECT
`)
	p, err := StageNikkiRules(base, rows, targets)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	c := routing.CompileV0(b, nil, routing.Sources{Servers: map[string]routing.Endpoint{"edge": {Adapter: "edge", Available: true}}})
	if len(c.Errors) != 0 {
		t.Fatal(c.Errors)
	}
	// The compiler inserts host-evidence guards. Check the effective first match, not its encoding.
	for _, tc := range []struct {
		host             string
		port             uint16
		id, kind, target string
	}{
		{"local.example.org", 443, "nikki_1", "DIRECT", ""},
		{"www.example.org", 443, "nikki_2", "SERVER", "edge"},
		{"unrelated.invalid", 443, "nikki_4", "DIRECT", ""},
		{"unrelated.invalid", 80, "default", "BLOCK", ""},
	} {
		got := c.Simulate(routing.Flow{Domain: tc.host, DstPort: tc.port, Protocol: "TCP"})
		if got.RuleID != tc.id || got.Action.Kind != tc.kind || got.Action.Target != tc.target {
			t.Errorf("%s:%d: %+v", tc.host, tc.port, got)
		}
	}
	rules := c.CoreConfig.Rules
	if len(p.Rules) != 4 || p.Rules[2].Action.Kind != "BLOCK" || len(rules) < 5 || rules[len(rules)-1] != "MATCH,REJECT" || !strings.Contains(strings.Join(rules, "\n"), "DOMAIN-SUFFIX,example.org)),edge") {
		t.Fatalf("unexpected compiled rules %v", rules)
	}
	if len(base.Rules) != 0 {
		t.Fatal("source profile changed")
	}
	if _, err := StageNikkiRules(p, rows, targets); err == nil {
		t.Fatal("replaced existing policy")
	}
	for name, body := range map[string]string{
		"geo-modifier":     "  - GEOSITE,google,DIRECT\n  - GEOSITE,private,DIRECT,no-resolve\n  - MATCH,REJECT",
		"geo-inverse":      "  - GEOIP,!RU,DIRECT\n  - MATCH,REJECT",
		"geo-attribute":    "  - GEOSITE,google@cn,DIRECT\n  - MATCH,REJECT",
		"geo-special":      "  - GEOIP,lan,DIRECT\n  - MATCH,REJECT",
		"unmapped":         "  - DOMAIN,example.org,Unknown\n  - MATCH,DIRECT",
		"bad-modifier":     "  - IP-CIDR,192.0.2.0/24,DIRECT,invalid\n  - MATCH,DIRECT",
		"wrong-family":     "  - IP-CIDR6,192.0.2.0/24,DIRECT\n  - MATCH,REJECT",
		"invalid-v6":       "  - DOMAIN,example.org,DIRECT\n  - IP-CIDR6,2001:db8::/129,REJECT\n  - MATCH,DIRECT",
		"mapped-v6":        "  - IP-CIDR6,::ffff:192.0.2.0/120,REJECT\n  - MATCH,DIRECT",
		"missing-final":    "  - DOMAIN,example.org,DIRECT",
		"early-match":      "  - MATCH,DIRECT\n  - MATCH,REJECT",
		"invalid-entry":    "  - false\n  - MATCH,DIRECT",
		"trailing-invalid": "  - MATCH,DIRECT\n  - false",
		"unsupported":      "  - RULE-SET,private,Lab\n  - MATCH,DIRECT",
	} {
		t.Run(name, func(t *testing.T) {
			got, err := StageNikkiRules(base, load(body), targets)
			if err == nil || got.ID != "" {
				t.Fatal("accepted incomplete policy")
			}
		})
	}
}
