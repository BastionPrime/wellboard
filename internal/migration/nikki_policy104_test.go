package migration

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/nikki"
	"github.com/wellboard/wellboard/internal/store"
)

func TestActivePolicy104(t *testing.T) {
	const config = `mode: rule
proxies:
  - {name: One, type: ss, server: 203.0.113.2, port: 18443, cipher: aes-128-gcm, password: sample}
proxy-groups:
  - {name: Pool, type: fallback, proxies: [One]}
rules:
  - IP-CIDR,203.0.113.5/32,DIRECT,no-resolve
  - IP-CIDR,203.0.113.3/32,Pool,no-resolve
  - IP-CIDR,203.0.113.6/32,One,no-resolve
  - MATCH,REJECT
`
	const state = `{"version":3,"settings":{"default_policy":{"type":"direct"}},"sources":[{"id":"feed","name":"Feed","kind":"subscription","url":"https://one.example.invalid/test","enabled":true}],"servers":[{"id":"s1","source_id":"feed","name":"One","type":"ss","raw":{"name":"One","type":"ss","server":"203.0.113.2","port":18443,"cipher":"aes-128-gcm","password":"sample"}}],"groups":[{"id":"pool","name":"Pool","type":"fallback","members":["s1"]}],"routes":[]}`
	files := map[string][]byte{"state.json": []byte(state), "hwid": []byte("synthetic-hwid-104\n" + strings.Repeat("ba", 32) + "\n")}
	for _, tc := range []struct{ name, from, to string }{
		{"ok", "", ""}, {"changed endpoint", "18443", "18444"}, {"unknown server", "One,no-resolve", "Other,no-resolve"}, {"wrong mode", "mode: rule", "mode: global"}, {"unsupported group", "type: fallback", "type: select"}, {"missing terminal", "  - MATCH,REJECT", ""}, {"invalid row", "  - MATCH,REJECT", "  - false\n  - MATCH,REJECT"}, {"wrong member", "[One]", "[Other]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy, err := parsePolicy104([]byte(strings.Replace(config, tc.from, tc.to, 1)))
			dir := t.TempDir()
			if os.Chmod(dir, 0700) != nil {
				t.Fatal("permissions")
			}
			if err == nil {
				_, err = writeProfile104(dir, files, withRoutes104, nil, &NikkiSources104{policy: policy})
			}
			if tc.name != "ok" {
				if !errors.Is(err, ErrNikkiRules104) {
					t.Fatal("unexpected result", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(filepath.Join(dir, "routes.json"))
			var profile model.Profile
			if err != nil || json.Unmarshal(raw, &profile) != nil || profile.DefaultAction.Kind != "BLOCK" || len(profile.Rules) != 3 || profile.Rules[0].Action.Kind != "DIRECT" || profile.Rules[1].Action.TargetID != "pool" || profile.Rules[2].Action.TargetID != "s1" {
				t.Fatal("active policy not preserved")
			}
		})
	}
	original := nikki.RunConfigPath
	nikki.RunConfigPath = filepath.Join(t.TempDir(), "config.yaml")
	t.Cleanup(func() { nikki.RunConfigPath = original })
	policy, err := parsePolicy104([]byte(config))
	if err != nil {
		t.Fatal(err)
	}
	n := NikkiSources104{policy: policy}
	if os.WriteFile(nikki.RunConfigPath, []byte(config), 0600) != nil || n.CheckRules104() != nil {
		t.Fatal("unchanged policy refused")
	}
	if os.WriteFile(nikki.RunConfigPath, []byte(config+"\n"), 0600) != nil || n.CheckRules104() == nil {
		t.Fatal("changed policy accepted")
	}
}

const nestedConfig104 = `mode: rule
proxies:
  - {name: One, type: ss, server: 203.0.113.2, port: 18443, cipher: aes-128-gcm, password: sample}
  - {name: Two, type: ss, server: 203.0.113.2, port: 18444, cipher: aes-128-gcm, password: backup}
proxy-groups:
  - {name: Pool, type: fallback, proxies: [First, Two]}
  - {name: First, type: fallback, proxies: [One]}
rules:
  - MATCH,Pool
`
const nestedState104 = `{"version":3,"sources":[{"id":"feed","kind":"subscription","name":"Feed","url":"https://one.example.invalid/test","enabled":true}],"servers":[{"id":"s1","source_id":"feed","name":"One","type":"ss","raw":{"name":"One","type":"ss","server":"203.0.113.2","port":18443,"cipher":"aes-128-gcm","password":"sample"}},{"id":"s2","source_id":"feed","name":"Two","type":"ss","raw":{"name":"Two","type":"ss","server":"203.0.113.2","port":18444,"cipher":"aes-128-gcm","password":"backup"}}],"groups":[{"id":"outer","name":"Pool","type":"fallback","members":["inner","s2"]},{"id":"inner","name":"First","type":"fallback","members":["s1"]}]}`

func TestNestedFallback104(t *testing.T) {
	const config = nestedConfig104
	const state = nestedState104
	files := map[string][]byte{"state.json": []byte(state), "hwid": []byte("synthetic-hwid-104\n" + strings.Repeat("ba", 32) + "\n")}
	for _, tc := range []struct{ name, from, to string }{
		{"forward reference", "", ""}, {"reordered", "[First, Two]", "[Two, First]"}, {"cycle", "[One]", "[Pool]"}, {"missing inner", "[One]", "[Unknown]"}, {"changed port", "18443", "18445"}, {"duplicate", "[One]", "[One, One]"}, {"dynamic proxy", "[One]", "[One], include-all-proxies: true"}, {"dynamic provider", "[One]", "[One], include-all-providers: true"}, {"filtered", "[One]", "[One], exclude-filter: One"}, {"excluded type", "[One]", "[One], exclude-type: ss"}, {"disabled udp", "[One]", "[One], disable-udp: true"}, {"dynamic use", "[One]", "[One], use: [Cloud]"}, {"unsupported child", "First, type: fallback", "First, type: select"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy, err := parsePolicy104([]byte(strings.Replace(config, tc.from, tc.to, 1)))
			dir := t.TempDir()
			if os.Chmod(dir, 0700) != nil {
				t.Fatal("permissions")
			}
			if err == nil {
				_, err = writeProfile104(dir, files, withRoutes104, nil, &NikkiSources104{policy: policy})
			}
			if tc.name != "forward reference" {
				if !errors.Is(err, ErrNikkiRules104) {
					t.Fatal("unsafe policy", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(filepath.Join(dir, "routes.json"))
			var profile model.Profile
			if err != nil || json.Unmarshal(raw, &profile) != nil || profile.DefaultAction.Kind != "GROUP" || profile.DefaultAction.TargetID != "outer" || len(profile.ServerGroups) != 2 || strings.Join(profile.ServerGroups[0].ServerIDs, ",") != "inner,s2" || strings.Join(profile.ServerGroups[1].ServerIDs, ",") != "s1" {
				t.Fatal("nested policy changed")
			}
		})
	}
}

func TestMissingFallback104(t *testing.T) {
	for _, tc := range []struct {
		name, from, to string
		keepChild, ok  bool
	}{
		{"both missing", "", "", false, true}, {"only outer missing", "", "", true, true},
		{"missing proxy", "[One]", "[Unknown]", false, false}, {"cycle", "[One]", "[Pool]", false, false},
		{"dynamic", "[One]", "[One], include-all-providers: true", false, false},
		{"same server twice", "[First, Two]", "[First, One]", false, false},
		{"changed child", "[One]", "[Two]", true, false},
		{"changed endpoint", "18443", "18445", false, false},
		{"ambiguous name", "name: First", "name: One", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var old model.State
			if err := json.Unmarshal([]byte(nestedState104), &old); err != nil {
				t.Fatal(err)
			}
			if tc.keepChild {
				old.Groups = old.Groups[1:]
			} else {
				old.Groups = nil
			}
			state, err := json.Marshal(old)
			if err != nil {
				t.Fatal(err)
			}
			files := map[string][]byte{"state.json": state, "hwid": []byte("synthetic-hwid-104\n" + strings.Repeat("ba", 32) + "\n")}
			policy, err := parsePolicy104([]byte(strings.Replace(nestedConfig104, tc.from, tc.to, 1)))
			if err != nil {
				if tc.ok {
					t.Fatal(err)
				}
				return
			}
			var previous string
			for i := 0; i < 2; i++ {
				dir := t.TempDir()
				if os.Chmod(dir, 0700) != nil {
					t.Fatal("permissions")
				}
				report, err := writeProfile104(dir, files, withRoutes104, nil, &NikkiSources104{policy: policy})
				if !tc.ok {
					if !errors.Is(err, ErrNikkiRules104) {
						t.Fatal("invalid fallback accepted", err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				raw, err := os.ReadFile(filepath.Join(dir, "routes.json"))
				var profile model.Profile
				if err != nil || json.Unmarshal(raw, &profile) != nil || profile.Validate() != nil || report.Groups != 2 || len(profile.ServerGroups) != 2 {
					t.Fatal("incomplete policy")
				}
				inner, outer := profile.ServerGroups[0], profile.ServerGroups[1]
				if outer.Name != "Pool" || inner.Name != "First" || outer.Strategy != "fallback" || inner.Strategy != "fallback" || profile.DefaultAction.TargetID != outer.ID || strings.Join(outer.ServerIDs, ",") != inner.ID+",s2" || strings.Join(inner.ServerIDs, ",") != "s1" || tc.keepChild && inner.ID != "inner" {
					t.Fatal("lost order or identity")
				}
				ids := inner.ID + ":" + outer.ID
				if i != 0 && previous != ids {
					t.Fatal("preview and activation disagree")
				}
				previous = ids
			}
		})
	}
}

func TestSelectSnapshot104(t *testing.T) {
	config := strings.ReplaceAll(nestedConfig104, "type: fallback", "type: select")
	config = strings.Replace(config, "[First, Two]", "[Two, First], default-selected: First", 1)
	state := strings.ReplaceAll(nestedState104, `"type":"fallback"`, `"type":"select"`)
	state = strings.Replace(state, `["inner","s2"]`, `["s2","inner"]`, 1)
	identity := []byte("synthetic-hwid-104\n" + strings.Repeat("ba", 32) + "\n")
	files := map[string][]byte{"state.json": []byte(state), "hwid": identity}
	old, err := Import104(files["state.json"], identity, nil)
	if err != nil {
		t.Fatal(err)
	}
	base := model.Profile{
		ID: "initial", SchemaVersion: 1, Revision: 1,
		Subscriptions: []model.Subscription{{ID: "feed", Name: "Feed", URLRef: "ref", Enabled: true}},
		DefaultAction: model.RouteAction{Kind: "BLOCK"},
	}
	if err := addInventory104(old, &base, store.Vault{Root: filepath.Join(t.TempDir(), "proxies")}); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(base)
	if err != nil || !model.StrictJSON(raw, &base) {
		t.Fatal("base profile", err)
	}
	for _, tc := range []struct {
		name   string
		change func(*string, *nikkiSelectionSnapshot104)
	}{
		{name: "nested"},
		{"wrong digest", func(_ *string, s *nikkiSelectionSnapshot104) { s.configDigest = store.Digest(nil) }},
		{"duplicate evidence", func(_ *string, s *nikkiSelectionSnapshot104) { s.selectors = append(s.selectors, s.selectors[0]) }},
		{"unknown child choice", func(_ *string, s *nikkiSelectionSnapshot104) { s.selectors = s.selectors[:1] }},
		{"first without explicit proof", func(_ *string, s *nikkiSelectionSnapshot104) { s.selectors[1].explicit = "" }},
		{"contradictory explicit proof", func(_ *string, s *nikkiSelectionSnapshot104) { s.selectors[0].explicit = "Two" }},
		{"unknown current member", func(_ *string, s *nikkiSelectionSnapshot104) { s.selectors[0].now = "Unknown" }},
		{"empty current member", func(_ *string, s *nikkiSelectionSnapshot104) { s.selectors[0].now = "" }},
		{"stale order", func(_ *string, s *nikkiSelectionSnapshot104) { slices.Reverse(s.selectors[0].all) }},
		{"wrong runtime type", func(_ *string, s *nikkiSelectionSnapshot104) { s.selectors[0].kind = "Fallback" }},
		{"dynamic", func(c *string, _ *nikkiSelectionSnapshot104) {
			*c = strings.Replace(*c, "default-selected: First", "include-all-proxies: true", 1)
		}},
		{"arbitrary URL", func(c *string, _ *nikkiSelectionSnapshot104) {
			*c = strings.Replace(*c, "default-selected: First", "url: https://example.invalid/proof", 1)
		}},
		{"config default only", func(_ *string, s *nikkiSelectionSnapshot104) { s.selectors = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config
			snapshot := nikkiSelectionSnapshot104{selectors: []nikkiSelector104{
				{name: "Pool", kind: "Selector", now: "First", all: []string{"Two", "First"}},
				{name: "First", kind: "Selector", now: "One", all: []string{"One"}, explicit: "One"},
			}}
			if tc.change != nil {
				tc.change(&cfg, &snapshot)
			}
			if snapshot.configDigest == "" {
				snapshot.configDigest = store.Digest([]byte(cfg))
			}
			policy, err := parsePolicy104([]byte(cfg))
			if err != nil {
				t.Fatal(err)
			}
			converted, targets, err := policy.resolveTargets(old, base, &snapshot)
			if tc.change != nil {
				if !errors.Is(err, ErrNikkiRules104) || targets != nil || converted.ID != "" {
					t.Fatal("accepted ambiguous or unsupported choice", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			candidate, err := stageNikkiRules104(converted, policy.rows, targets, nil)
			if err != nil || !candidate.Standalone() || candidate.DefaultAction != (model.RouteAction{Kind: "GROUP", TargetID: "outer"}) || len(candidate.ServerGroups) != 2 ||
				candidate.ServerGroups[0].SelectedID != "inner" || !slices.Equal(candidate.ServerGroups[0].ServerIDs, []string{"s2", "inner"}) || candidate.ServerGroups[1].SelectedID != "s1" {
				t.Fatal("nested select not preserved", err)
			}
			if base.ServerGroups[0].SelectedID != "" || base.ServerGroups[1].SelectedID != "" {
				t.Fatal("converter mutated input profile")
			}
			dir := t.TempDir()
			if err := os.Chmod(dir, 0700); err != nil {
				t.Fatal(err)
			}
			if _, err := writeProfile104(dir, files, withRoutes104, nil, &NikkiSources104{policy: policy}); !errors.Is(err, ErrNikkiRules104) {
				t.Fatal("production path accepted select without a reader", err)
			}
		})
	}
}
