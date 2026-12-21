package migration

import (
	"encoding/json"
	"errors"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/rules"
	"github.com/metacubex/mihomo/rules/common"
	"github.com/wellboard/wellboard/internal/catalog"
	"github.com/wellboard/wellboard/internal/routing"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/nikki"
	"github.com/wellboard/wellboard/internal/store"
)

func TestLocalNikkiList104(t *testing.T) {
	const config = `mode: rule
rule-providers:
  sites: {type: file, behavior: domain, format: yaml, path: ./rules/sites.yaml}
rules:
  - DOMAIN,except.zone.invalid,DIRECT
  - RULE-SET,sites,REJECT
  - RULE-SET,sites,DIRECT
  - MATCH,DIRECT
`
	root := t.TempDir()
	dir := filepath.Join(root, "rules")
	if os.Mkdir(dir, 0700) != nil {
		t.Fatal("fixture")
	}
	path := filepath.Join(dir, "sites.yaml")
	orig := nikki.RunConfigPath
	nikki.RunConfigPath = filepath.Join(root, "config.yaml")
	t.Cleanup(func() { nikki.RunConfigPath = orig })
	if os.WriteFile(nikki.RunConfigPath, []byte(config), 0600) != nil || os.WriteFile(path, []byte("payload: [exact.invalid, '+.zone.invalid']"), 0600) != nil {
		t.Fatal("fixture")
	}
	files := map[string][]byte{"state.json": []byte(nestedState104), "hwid": []byte("synthetic-hwid-104\n" + strings.Repeat("ba", 32) + "\n")}
	for _, tc := range []struct{ name, from, to string }{
		{"local", "", ""}, {"traversal", "./rules/sites.yaml", "./rules/../rules/sites.yaml"}, {"outside", "./rules/sites.yaml", "/tmp/sites.yaml"}, {"unknown", "RULE-SET,sites", "RULE-SET,unknown"}, {"binary", "format: yaml", "format: mrs"}, {"network", "type: file", "type: http"}, {"other behavior", "behavior: domain", "behavior: classical"}, {"modifier", "sites,REJECT", "sites,REJECT,no-resolve"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy, err := parsePolicy104([]byte(strings.Replace(config, tc.from, tc.to, 1)))
			stage := t.TempDir()
			if os.Chmod(stage, 0700) != nil {
				t.Fatal("mode")
			}
			if err == nil {
				_, err = writeProfile104(stage, files, withRoutes104, nil, &NikkiSources104{policy: policy})
			}
			if tc.name != "local" {
				if !errors.Is(err, ErrNikkiRules104) {
					t.Fatal("unsafe provider accepted", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(filepath.Join(stage, "routes.json"))
			var profile model.Profile
			if err != nil || json.Unmarshal(raw, &profile) != nil || len(profile.RuleSources) != 1 || len(profile.Rules) != 3 || profile.Validate() != nil {
				t.Fatal("missing list")
			}
			src := profile.RuleSources[0]
			if profile.Rules[0].Condition.Op != "domain" || profile.Rules[1].Condition.Op != "list" || profile.Rules[1].Condition.Value != src.ID || profile.Rules[2].Condition.Value != src.ID {
				t.Fatal("wrong priority or binding")
			}
			data, err := os.ReadFile(filepath.Join(stage, "sources", src.URLRef))
			if err != nil || string(data) != "domain,exact.invalid\nsuffix,zone.invalid\n" {
				t.Fatal("list conversion")
			}
		})
	}

	policy, err := parsePolicy104([]byte(config))
	if err != nil {
		t.Fatal(err)
	}
	n := NikkiSources104{policy: policy}
	if n.CheckRules104() != nil {
		t.Fatal("snapshot changed before mutation")
	}
	if os.WriteFile(path, []byte("payload: [other.invalid]"), 0600) != nil || n.CheckRules104() == nil {
		t.Fatal("provider drift not detected")
	}
	if os.Remove(path) != nil || n.CheckRules104() == nil {
		t.Fatal("missing file not detected")
	}
	if _, err := parsePolicy104([]byte(config)); !errors.Is(err, ErrNikkiRules104) {
		t.Fatal("missing provider accepted")
	}
	target := filepath.Join(root, "target.yaml")
	if os.WriteFile(target, []byte("payload: [exact.invalid]"), 0600) != nil || os.Symlink(target, path) != nil {
		t.Fatal("fixture")
	}
	if _, err := parsePolicy104([]byte(config)); !errors.Is(err, ErrNikkiRules104) {
		t.Fatal("symlink accepted")
	}
}

func TestLocalIPList104(t *testing.T) {
	const config = `mode: rule
rule-providers:
  nets: {type: file, behavior: ipcidr, format: yaml, path: ./nets.yaml}
rules:
  - RULE-SET,nets,DIRECT,no-resolve
  - MATCH,REJECT
`
	root := t.TempDir()
	orig := nikki.RunConfigPath
	nikki.RunConfigPath = filepath.Join(root, "config.yaml")
	t.Cleanup(func() { nikki.RunConfigPath = orig })
	path := filepath.Join(root, "nets.yaml")
	files := map[string][]byte{"state.json": []byte(nestedState104), "hwid": []byte("synthetic-hwid-104\n" + strings.Repeat("ba", 32) + "\n")}
	for _, bad := range []string{"192.0.2.1/24", "bad.invalid", "::ffff:192.0.2.0/120", "2001:db8::/129", "192.0.2.1", "0.0.0.0/33"} {
		if os.WriteFile(path, []byte("payload: ['192.0.2.0/24', '"+bad+"']"), 0600) != nil {
			t.Fatal("fixture")
		}
		if _, err := parsePolicy104([]byte(config)); !errors.Is(err, ErrNikkiRules104) {
			t.Fatal("partial list accepted", bad)
		}
	}
	if os.WriteFile(path, []byte("payload: ['192.0.2.0/24', '2001:db8::/32', '192.0.2.0/24']"), 0600) != nil {
		t.Fatal("fixture")
	}
	for _, mode := range []string{"no-resolve", "normal", "mixed"} {
		t.Run(mode, func(t *testing.T) {
			input := config
			if mode == "normal" {
				input = strings.Replace(input, ",no-resolve", "", 1)
			}
			if mode == "mixed" {
				input = strings.Replace(input, "  - MATCH", "  - RULE-SET,nets,REJECT\n  - MATCH", 1)
			}
			policy, err := parsePolicy104([]byte(input))
			if err != nil {
				t.Fatal(err)
			}
			stage := t.TempDir()
			if os.Chmod(stage, 0700) != nil {
				t.Fatal("fixture")
			}
			if _, err = writeProfile104(stage, files, withRoutes104, nil, &NikkiSources104{policy: policy}); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(filepath.Join(stage, "routes.json"))
			var profile model.Profile
			if err != nil || json.Unmarshal(raw, &profile) != nil || profile.Validate() != nil || len(profile.RuleSources) != len(profile.Rules) {
				t.Fatal("invalid list profile")
			}
			sources := routing.Sources{Lists: map[string]routing.Expr{}}
			for i, src := range profile.RuleSources {
				if profile.Rules[i].Condition.Value != src.ID {
					t.Fatal("wrong source binding")
				}
				data, err := os.ReadFile(filepath.Join(stage, "sources", src.URLRef))
				if err != nil {
					t.Fatal(err)
				}
				list, err := catalog.Parse(string(data))
				if err != nil || len(list) != 2 {
					t.Fatal("catalog")
				}
				want := "ip"
				if mode != "normal" && i == 0 {
					want = "cidr_no_resolve"
				}
				if list[0].Op != want || list[1].Op != want {
					t.Fatal("lost modifier")
				}
				sources.Lists[src.ID] = list.Expression()
			}
			c := routing.CompileV0(raw, nil, sources)
			if len(c.Errors) != 0 {
				t.Fatal(c.Errors)
			}
			if mode != "no-resolve" {
				return
			}
			tp, body, target, params := common.ParseRulePayload(c.CoreConfig.Rules[0], true)
			rule, err := rules.ParseRule(tp, body, target, params, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, tc := range []struct {
				addr string
				want bool
			}{{"192.0.2.4", true}, {"2001:db8::1", true}, {"203.0.113.1", false}, {"", false}} {
				ip, _ := netip.ParseAddr(tc.addr)
				calls := 0
				match, _ := rule.Match(&C.Metadata{Host: "test.invalid", DstIP: ip}, C.RuleMatchHelper{ResolveIP: func() { calls++ }})
				result := c.Simulate(routing.Flow{Domain: "test.invalid", IP: ip, Protocol: "TCP", DstPort: 443})
				if calls != 0 || match != tc.want || (result.Action.Kind == "DIRECT") != tc.want {
					t.Fatal(tc, calls, match, result)
				}
			}
		})
	}
}

func TestRemoteRules147(t *testing.T) {
	root := t.TempDir()
	orig := nikki.RunConfigPath
	nikki.RunConfigPath = filepath.Join(root, "config.yaml")
	t.Cleanup(func() { nikki.RunConfigPath = orig })
	if os.WriteFile(filepath.Join(root, "sites.yaml"), []byte("payload: [site.invalid]"), 0600) != nil {
		t.Fatal("cache")
	}
	const config = `mode: rule
rule-providers:
  sites: {type: http, behavior: domain, format: yaml, path: ./sites.yaml, url: 'https://provider.invalid/feed?key=private-fixture', interval: 600}
rules:
  - RULE-SET,sites,REJECT
  - MATCH,DIRECT
`
	for _, tc := range []struct {
		name, from, to string
		want           int
	}{{"enabled", "", "", 600}, {"manual", "interval: 600", "interval: 0", 0}, {"plain", "https:", "http:", -1}, {"too frequent", "600", "5", -1}, {"unsupported option", "interval: 600", "interval: 600, proxy: other", -1}, {"missing cache", "sites.yaml", "missing.yaml", -1}} {
		t.Run(tc.name, func(t *testing.T) {
			policy, err := parsePolicy104([]byte(strings.Replace(config, tc.from, tc.to, 1)))
			if tc.want < 0 {
				if !errors.Is(err, ErrNikkiRules104) {
					t.Fatal("unsafe provider")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			files := map[string][]byte{"state.json": []byte(nestedState104), "hwid": []byte("synthetic-hwid-104\n" + strings.Repeat("ba", 32) + "\n")}
			stage := t.TempDir()
			if os.Chmod(stage, 0700) != nil {
				t.Fatal("mode")
			}
			if _, err = writeProfile104(stage, files, withRoutes104, nil, &NikkiSources104{policy: policy}); err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(filepath.Join(stage, "routes.json"))
			var profile model.Profile
			if err != nil || strings.Contains(string(b), "private-fixture") || json.Unmarshal(b, &profile) != nil || len(profile.RuleSources) != 1 {
				t.Fatal("public profile")
			}
			v := store.Vault{Root: filepath.Join(stage, "profiles")}
			src := profile.RuleSources[0]
			o, err := v.RuleOrigin(profile.ID, src)
			if err != nil || o.Interval != tc.want || !strings.Contains(o.URL, "private-fixture") {
				t.Fatal("lost private binding")
			}
			if _, err = v.RuleOrigin("wrong", src); err == nil {
				t.Fatal("cross-profile binding")
			}
			src.ID = "wrong"
			if _, err = v.RuleOrigin(profile.ID, src); err == nil {
				t.Fatal("cross-source binding")
			}
			if err = os.Chmod(filepath.Join(v.Root, "rule-origins", o.Ref), 0644); err != nil {
				t.Fatal(err)
			}
			if _, err = v.RuleOrigin(profile.ID, profile.RuleSources[0]); err == nil {
				t.Fatal("permissive binding")
			}
		})
	}
}
