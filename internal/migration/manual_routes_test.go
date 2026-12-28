package migration

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/nikki"
)

func TestStageManualRoutes(t *testing.T) {
	for _, tc := range []struct {
		name string
		port int
		ok   bool
	}{
		{"second feed exact match", 18444, true},
		{"runtime port mismatch", 18445, false},
		{"unsupported fallback probe", 18444, false},
		{"sensitive rule operand", 18444, false},
		{"ambiguous identical servers", 18444, false},
		{"long domain", 18444, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent := t.TempDir()
			manualUCIMust(t, os.Chmod(parent, 0700))
			root := filepath.Join(parent, "restored")
			sourceDir, dest := filepath.Join(parent, "sources-stage"), filepath.Join(parent, "routes-stage")
			for _, dir := range []string{"config", "wellboard", "nikki/run", "nikki/subscriptions"} {
				manualUCIMust(t, os.MkdirAll(filepath.Join(root, dir), 0700))
			}
			write := func(rel, data string) {
				t.Helper()
				manualUCIMust(t, os.WriteFile(filepath.Join(root, rel), []byte(data), 0600))
			}
			write("config/nikki", "config subscription 'fixture'\n")
			write("wellboard/state.json", `{"version":3,"sources":[],"servers":[]}`)
			const server = "203.0.113.2"
			const firstPassword, secondPassword = "synthetic-private-north", "synthetic-private-south"
			proxy := func(port int, password string) string {
				return fmt.Sprintf("proxies:\n  - {name: One, type: ss, server: %s, port: %d, cipher: aes-128-gcm, password: %s}\n", server, port, password)
			}
			write("nikki/subscriptions/zulu.yaml", proxy(18443, firstPassword))
			write("nikki/subscriptions/alpha.yaml", proxy(18444, secondPassword))
			domain := "example.org"
			if tc.name == "long domain" {
				domain = strings.Repeat("xyz.", 34) + domain
			}
			runtime := "mode: rule\n" + proxy(tc.port, secondPassword) + `rules:
  - DOMAIN,example.org,One
  - DOMAIN-SUFFIX,example.org,REJECT
  - MATCH,DIRECT
`
			switch tc.name {
			case "ambiguous identical servers":
				write("nikki/subscriptions/zulu.yaml", proxy(18444, secondPassword))
			case "sensitive rule operand":
				domain = "syntheticprivatetoken.example.org"
			case "unsupported fallback probe":
				runtime = strings.Replace(runtime, "rules:", "proxy-groups:\n  - {name: Choose, type: fallback, proxies: [One], interval: 60}\nrules:", 1)
				runtime = strings.Replace(runtime, ",One\n", ",Choose\n", 1)
			}
			write("nikki/run/config.yaml", strings.ReplaceAll(runtime, "example.org", domain))
			feeds, err := readNikkiSources104(filepath.Join(root, "config", "nikki"), func(context.Context) ([]nikki.SubscriptionEntry, error) {
				return []nikki.SubscriptionEntry{
					{URL: "https://north.example.invalid/feed?token=syntheticprivatetoken", Name: "First fixture", Sections: []string{"zulu"}},
					{URL: "https://south.example.invalid/feed", Name: "Second fixture", Sections: []string{"alpha"}},
				}, nil
			})
			if err != nil {
				t.Fatal("could not read synthetic feeds")
			}
			compiled := false
			denied := fmt.Errorf("fixture: compiler declined profile")
			checkErr := compileManualRoutes(root, feeds, func(stage, geo string, profile model.Profile) error {
				compiled = true
				if stage != filepath.Join(parent, "candidate-routes") || geo != filepath.Join(root, "nikki/run") || len(profile.Subscriptions) != 2 || len(profile.Servers) != 2 || len(profile.Rules) != 2 || profile.Rules[0].Action.TargetID != profile.Servers[1].ID || profile.Servers[1].SubscriptionID != profile.Subscriptions[1].ID {
					t.Fatal("wrong compiler input")
				}
				return denied
			}, func() error { return nil })
			if compiled != tc.ok || checkErr == nil || tc.ok && checkErr != denied {
				t.Fatal("profile verification gate did not fail closed", checkErr)
			}
			if report, err := stageManualSources(root, sourceDir, feeds); err != nil || report.Subscriptions != 2 {
				t.Fatal("could not prepare sources candidate")
			}
			sourceRaw, err := os.ReadFile(filepath.Join(sourceDir, "sources.json"))
			var source model.Profile
			if err != nil || !model.StrictJSON(sourceRaw, &source) || len(source.Subscriptions) != 2 {
				t.Fatal("invalid sources candidate")
			}
			report, err := stageManualRoutes(root, sourceDir, dest, feeds)
			if !tc.ok {
				if err == nil {
					t.Fatal("accepted a runtime proxy that does not match the cache")
				}
				want := map[string]string{
					"runtime port mismatch":       "server_mismatch",
					"unsupported fallback probe":  "fallback_options",
					"sensitive rule operand":      "private_operand",
					"ambiguous identical servers": "server_ambiguous",
				}[tc.name]
				if reason, pos, total := NikkiRouteDiagnostic(err); reason != want || pos != 1 || total != 3 {
					t.Fatalf("diagnostic: got %q at %d/%d, want %q at 1/3", reason, pos, total, want)
				}
				manualUCINotCreated(t, dest)
				return
			}
			if err != nil || report.Subscriptions != 2 || report.Servers != 2 {
				t.Fatal("expected two subscriptions and two staged servers")
			}
			raw, err := os.ReadFile(filepath.Join(dest, "routes.json"))
			var got model.Profile
			if err != nil || !model.StrictJSON(raw, &got) || got.Validate() != nil ||
				!reflect.DeepEqual(got.Subscriptions, source.Subscriptions) || len(got.Servers) != 2 || len(got.Rules) != 2 {
				t.Fatal("invalid routes candidate or changed inventory")
			}
			for _, marker := range []string{"https://", "example.invalid", firstPassword, secondPassword, server, `"password"`, `"raw"`} {
				if bytes.Contains(raw, []byte(marker)) {
					t.Fatal("public routes contain private data")
				}
			}
			bySubscription := make(map[string]string)
			for _, s := range got.Servers {
				if s.Name != "One" || s.Type != "ss" || s.ID == "" || bySubscription[s.SubscriptionID] != "" {
					t.Fatal("expected one SS server per subscription with the same public name")
				}
				bySubscription[s.SubscriptionID] = s.ID
			}
			first, second := bySubscription[source.Subscriptions[0].ID], bySubscription[source.Subscriptions[1].ID]
			if first == "" || second == "" || first == second {
				t.Fatal("incorrect server identities or subscription bindings")
			}
			for i, want := range []struct {
				op     string
				action model.RouteAction
			}{
				{"domain", model.RouteAction{Kind: "SERVER", TargetID: second}},
				{"suffix", model.RouteAction{Kind: "BLOCK"}},
			} {
				rule := got.Rules[i]
				if !rule.Enabled || rule.Priority != i+1 || rule.Condition == nil || rule.Condition.Op != want.op ||
					rule.Condition.Value != domain || rule.Action != want.action {
					t.Fatalf("incorrect staged route at position %d", i+1)
				}
			}
			if got.DefaultAction != (model.RouteAction{Kind: "DIRECT"}) {
				t.Fatal("MATCH did not become the direct default action")
			}
		})
	}
}

func TestManualListIsolation(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "nikki/run/rules")
	manualUCIMust(t, os.MkdirAll(dir, 0700))
	file := filepath.Join(dir, "sites.yaml")
	manualUCIMust(t, os.WriteFile(file, []byte("payload: [site.invalid]"), 0600))
	read := manualListReader(root)
	for _, path := range []string{"./rules/sites.yaml", "/etc/nikki/run/rules/sites.yaml"} {
		raw, err := read(path)
		if err != nil || string(raw) != "payload: [site.invalid]" {
			t.Fatal("wrong offline rule provider")
		}
	}
	for _, path := range []string{"../outside.yaml", "/etc/config/nikki", "/etc/nikki/run/../rules/sites.yaml", file} {
		if _, err := read(path); err == nil {
			t.Fatal("outside path accepted")
		}
	}
	manualUCIMust(t, os.Symlink(file, filepath.Join(dir, "link.yaml")))
	if _, err := read("rules/link.yaml"); err == nil {
		t.Fatal("symlink accepted")
	}
}
