package migration

import (
	"encoding/json"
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
		"unmapped":         "  - DOMAIN,example.org,Unknown\n  - MATCH,DIRECT",
		"no-resolve":       "  - IP-CIDR,192.0.2.0/24,DIRECT,no-resolve\n  - MATCH,DIRECT",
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
