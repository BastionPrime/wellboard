package migration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/generator"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/nikki"
)

const healthOptions = "url: '" + generator.HealthCheckURL + "', interval: 60, timeout: 5000, lazy: false"

func TestManualHealthStrictInputs(t *testing.T) {
	const config = `mode: rule
proxies: [{name: North}, {name: South}]
proxy-groups:
  - {name: Transit, type: fallback, proxies: [North, South], ` + healthOptions + `}
rules: ["MATCH,Transit"]
`
	for _, tc := range []struct{ name, from, to string }{
		{"nonstandard_url", generator.HealthCheckURL, "https://example.invalid/anything"},
		{"same_url_with_query", generator.HealthCheckURL, generator.HealthCheckURL + "?a=b"},
		{"interval", "interval: 60", "interval: 120"},
		{"timeout", "timeout: 5000", "timeout: 3000"},
		{"lazy", "lazy: false", "lazy: true"},
		{"expected_status", "lazy: false", "lazy: false, expected-status: 200"},
		{"unknown", "lazy: false", "lazy: false, extra: true"},
		{"single", "[North, South]", "[North]"},
		{"duplicate", "[North, South]", "[North, North]"},
		{"direct", "[North, South]", "[North, DIRECT]"},
		{"reject", "[North, South]", "[North, REJECT]"},
		{"foreign", "[North, South]", "[North, Unknown]"},
		{"lazy_missing", ", lazy: false", ""},
		{"dynamic", "lazy: false", "lazy: false, include-all: true"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := parsePolicyWithLists([]byte(strings.Replace(config, tc.from, tc.to, 1)), nil, true)
			if err == nil && (p.skipped["Transit"] == "" || p.groups["Transit"].strategy != "") {
				t.Fatal("unsupported group was imported")
			}
		})
	}
	p, err := parsePolicyWithLists([]byte(config), nil, true)
	if err != nil || p.groups["Transit"].healthCheck != model.HealthCheckHTTPS204 {
		t.Fatal("standard group rejected", err)
	}
	if _, _, err := p.resolveChecked(Staged{}, model.Profile{}, nil, func(string) bool { return true }); !errors.Is(err, ErrNikkiRules104) {
		t.Fatal("offline policy guessed live fallback state")
	}
	const body = `{"proxies":[{"name":"Transit","all":["North","South"],"type":"Fallback","now":"North","fixed":"","testUrl":"` + generator.HealthCheckURL + `","expectedStatus":"*"}]}`
	for _, bad := range []string{strings.Replace(body, `"fixed":""`, `"fixed":"North"`, 1), strings.Replace(body, `"fixed":""`, `"fixed":null`, 1), strings.Replace(body, `"fixed":"",`, "", 1), strings.Replace(body, generator.HealthCheckURL, "http://example.invalid/", 1), strings.Replace(body, `"*"`, `"204"`, 1), strings.Replace(body, `"now":"North"`, `"now":"Missing"`, 1)} {
		if _, err := decodeSelectorGroups([]byte(bad), []string{"Transit"}); err == nil {
			t.Fatal("unsafe runtime group accepted")
		}
	}
	live, err := decodeSelectorGroups([]byte(body), []string{"Transit"})
	if err != nil || len(live) != 1 || !live[0].automatic {
		t.Fatal("valid automatic group rejected")
	}
	for _, mode := range []string{"reordered", "foreign", "unverified", "explicit", "kind"} {
		row := live[0]
		row.all = slices.Clone(row.all)
		switch mode {
		case "reordered":
			slices.Reverse(row.all)
		case "foreign":
			row.name = "other"
		case "unverified":
			row.automatic = false
		case "explicit":
			row.explicit = "North"
		case "kind":
			row.kind = "Selector"
		}
		if err := (&manualSelection{}).record(p, []nikkiSelector104{row}, nil); err == nil || p.selection != nil {
			t.Fatal("accepted incompatible evidence", mode)
		}
	}
	s := &manualSelection{read: func() ([]nikkiSelector104, string) { return live, "" }}
	if err := s.record(p, live, nil); err != nil || s.verify() != nil {
		t.Fatal("failed to bind live group")
	}
	live[0].now = "South"
	if !errors.Is(s.verify(), ErrNikkiRules104) {
		t.Fatal("changed active egress accepted")
	}
}

func TestManualHealthImport14Servers33Rules(t *testing.T) {
	t.Run("ordinary", func(t *testing.T) { manualHealthPolicy(t, false) })
	t.Run("mixed_selector", func(t *testing.T) { manualHealthPolicy(t, true) })
}

func manualHealthPolicy(t *testing.T, mixed bool) {
	t.Helper()
	parent := t.TempDir()
	manualUCIMust(t, os.Chmod(parent, 0700))
	root := filepath.Join(parent, "restored")
	for _, dir := range []string{"config", "wellboard", "nikki/run", "nikki/subscriptions"} {
		manualUCIMust(t, os.MkdirAll(filepath.Join(root, dir), 0700))
	}
	write := func(path, text string) {
		t.Helper()
		manualUCIMust(t, os.WriteFile(filepath.Join(root, path), []byte(text), 0600))
	}
	write("config/nikki", "config subscription 'fixture'\n")
	write("wellboard/state.json", `{"version":3,"sources":[],"servers":[]}`)
	var proxies, rules strings.Builder
	var names []string
	proxies.WriteString("proxies:\n")
	for i := 1; i <= 14; i++ {
		name := fmt.Sprintf("Edge%02d", i)
		names = append(names, name)
		fmt.Fprintf(&proxies, "  - {name: %s, type: ss, server: 203.0.113.%d, port: %d, cipher: aes-128-gcm, password: synthetic-proxy-%d}\n", name, i, 18000+i, i)
	}
	write("nikki/subscriptions/fixture.yaml", proxies.String())
	rules.WriteString("rules:\n")
	for i := 1; i <= 89; i++ {
		target := "REJECT"
		if i >= 35 && i < 68 {
			target = "Transit"
		}
		if mixed && i == 89 {
			target = "Choice"
		}
		fmt.Fprintf(&rules, "  - DOMAIN,node%d.invalid,%s\n", i, target)
	}
	rules.WriteString("  - MATCH,REJECT\n")
	config := "mode: rule\n" + proxies.String() + "proxy-groups:\n  - {name: Transit, type: fallback, proxies: [" + strings.Join(names, ", ") + "], " + healthOptions + "}\n"
	if mixed {
		config += `  - {name: Choice, type: select, proxies: [Transit, DIRECT, Manual, ByDelay]}
  - {name: Manual, type: select, proxies: [Edge01, Edge02]}
  - {name: ByDelay, type: url-test, include-all: true}
`
	}
	config += rules.String()
	write("nikki/run/config.yaml", config)
	feeds, err := readNikkiSources104(filepath.Join(root, "config/nikki"), func(context.Context) ([]nikki.SubscriptionEntry, error) {
		return []nikki.SubscriptionEntry{{URL: "https://feed.example.invalid/feed", Name: "Fixture", Sections: []string{"fixture"}}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	policy, err := parsePolicyWithLists([]byte(config), nil, true)
	if err != nil {
		t.Fatal(err)
	}
	groups, positions := policy.requiredSelectors()
	want := []string{"Transit"}
	entries := []nikkiSelector104{{name: "Transit", kind: "Fallback", now: names[3], all: names, automatic: true}}
	var summary ManualProjection
	if mixed {
		want = append(want, "Choice", "Manual")
		entries = append(entries,
			nikkiSelector104{name: "Choice", kind: "Selector", now: "Transit", all: []string{"Transit", "DIRECT", "Manual", "ByDelay"}},
			nikkiSelector104{name: "Manual", kind: "Selector", now: names[1], all: names[:2]})
		summary = ManualProjection{SelectedBranches: 1, InactiveChoices: 3}
	}
	if !slices.Equal(groups, want) || positions["Transit"] != 35 || mixed && positions["Choice"] != 89 {
		t.Fatal("did not share one verified pool across references")
	}
	selection := &manualSelection{}
	if err := selection.record(policy, entries, map[string]string{"Choice": "Transit"}); err != nil {
		t.Fatal(err)
	}
	selection.projection = summary
	selection.frozen = true
	compiled := false
	err = compileManualRoutesWithSelection(root, feeds, func(stage, geo string, profile model.Profile) error {
		compiled = true
		if !profile.Standalone() || len(profile.Subscriptions) != 1 || len(profile.Servers) != 14 || len(profile.ServerGroups) != 1 || len(profile.Rules) != 89 || profile.DefaultAction.Kind != "BLOCK" {
			t.Fatal("incomplete policy")
		}
		g := profile.ServerGroups[0]
		if g.Strategy != "fallback" || g.HealthCheck != model.HealthCheckHTTPS204 || g.SelectedID != "" || len(g.ServerIDs) != 14 {
			t.Fatal("group pinned or lost health settings")
		}
		for i, id := range g.ServerIDs {
			if profile.Servers[i].Name != names[i] || profile.Servers[i].ID != id {
				t.Fatal("lost member priority")
			}
		}
		for i, r := range profile.Rules {
			if i >= 34 && i < 67 || mixed && i == 88 {
				if r.Action.Kind != "GROUP" || r.Action.TargetID != g.ID || r.Failure.Kind != "BLOCK" {
					t.Fatal("wrong health group route")
				}
			} else if r.Action.Kind != "BLOCK" {
				t.Fatal("other route changed")
			}
		}
		raw, err := json.Marshal(profile)
		if err != nil || bytes.Contains(raw, []byte("https://")) || bytes.Contains(raw, []byte("synthetic-proxy")) {
			t.Fatal("unexpected private data in profile")
		}
		return nil
	}, func() error { return nil }, selection)
	if err != nil || !compiled {
		t.Fatal("did not reach profile compilation", err)
	}
}
