package migration

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/nikki"
	"github.com/wellboard/wellboard/internal/store"
)

func TestStageManualSources(t *testing.T) {
	const first = "https://first.example.invalid/feed?token=synthetic-alpha"
	const second = "https://second.example.invalid/feed?token=synthetic-beta"
	const state = `{"version":3,"sources":[{"id":"prior","kind":"subscription","name":"Original","enabled":false,"url":"` + first + `"}],"servers":[]}`
	for _, changed := range []bool{false, true} {
		name := "stage and reject overwrite"
		if changed {
			name = "reject modified configuration"
		}
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			manualUCIMust(t, os.Chmod(parent, 0700))
			root, dest := filepath.Join(parent, "restored"), filepath.Join(parent, "stage")
			for _, dir := range []string{root, filepath.Join(root, "config"), filepath.Join(root, "wellboard")} {
				manualUCIMust(t, os.Mkdir(dir, 0700))
				manualUCIMust(t, os.Chmod(dir, 0700))
			}
			config := filepath.Join(root, "config", "nikki")
			statePath := filepath.Join(root, "wellboard", "state.json")
			const uci = "config subscription 'fixture'\n"
			for path, data := range map[string]string{config: uci, statePath: state} {
				manualUCIMust(t, os.WriteFile(path, []byte(data), 0644))
				manualUCIMust(t, os.Chmod(path, 0644))
			}
			feeds, err := readNikkiSources104(config, func(context.Context) ([]nikki.SubscriptionEntry, error) {
				return []nikki.SubscriptionEntry{{URL: first, Name: "Do not replace"}, {URL: second, Name: "Reserve fixture"}}, nil
			})
			if err != nil {
				t.Fatal("could not read synthetic sources")
			}
			if changed {
				manualUCIMust(t, os.WriteFile(config, []byte(uci+"# modified after reading\n"), 0644))
				if _, err := stageManualSources(root, dest, feeds); err == nil {
					t.Fatal("staged sources from stale configuration")
				}
				manualUCINotCreated(t, dest)
				return
			}

			report, err := stageManualSources(root, dest, feeds)
			if err != nil || report.Subscriptions != 2 {
				t.Fatal("expected two staged subscriptions without a HWID file")
			}
			path := filepath.Join(dest, "sources.json")
			raw, err := os.ReadFile(path)
			var profile model.Profile
			if err != nil || bytes.Contains(raw, []byte("https://")) || bytes.Contains(raw, []byte("example.invalid")) ||
				bytes.Contains(raw, []byte("synthetic-")) || !model.StrictJSON(raw, &profile) || len(profile.Subscriptions) != 2 {
				t.Fatal("invalid public sources.json or exposed URL")
			}
			a, b := profile.Subscriptions[0], profile.Subscriptions[1]
			if a.ID != "prior" || a.Enabled || a.Name != "Original" || b.ID == "" || b.ID == a.ID ||
				!b.Enabled || b.Name != "Reserve fixture" || a.URLRef == "" || b.URLRef == "" || a.URLRef == b.URLRef {
				t.Fatal("subscription attributes, order, or references changed")
			}
			if _, err := stageManualSources(root, dest, feeds); err == nil {
				t.Fatal("accepted an existing destination")
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(after, raw) {
				t.Fatal("existing staged profile changed")
			}
			vault := store.Vault{Root: filepath.Join(dest, "profiles")}
			for i, want := range []string{first, second} {
				if err := vault.WithURL(profile.ID, profile.Subscriptions[i].URLRef, func(got string) error {
					if got != want {
						return ErrSnapshot
					}
					return nil
				}); err != nil {
					t.Fatal("incorrect vault URL binding")
				}
			}
			manualUCIMust(t, filepath.WalkDir(dest, func(_ string, entry fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				name := entry.Name()
				if strings.HasPrefix(name, "hwid") || strings.HasPrefix(name, "baseline") || name == "journal.json" || name == "bootable" {
					t.Fatal("sources candidate contains identity or boot state")
				}
				return nil
			}))
			manualUCINotCreated(t, filepath.Join(root, "wellboard", "hwid"))
			original, err := os.ReadFile(statePath)
			if err != nil || string(original) != state {
				t.Fatal("restored source state changed")
			}
		})
	}
}

func TestManualSourceStateRejectsAmbiguousAndPrivateLabels(t *testing.T) {
	const url = "https://test.invalid/deep/fixture-private?token=sensitive-value"
	const good = `{"version":3,"sources":[{"id":"original","kind":"subscription","url":"` + url + `","name":"Original"}],"groups":null}`
	feeds := NikkiSources104{urls: []string{"https://extra.invalid/path?token=other-secret"}}
	if state, err := manualSourceState([]byte(good), feeds); err != nil || len(state.Sources) != 1 {
		t.Fatal("valid legacy state rejected")
	}
	for _, bad := range []string{
		strings.Replace(good, `"groups":null`, `"sources":[]`, 1),
		strings.Replace(good, `"groups":null`, `"Sources":[]`, 1),
		strings.Replace(good, `"id":"original"`, `"id":"first","id":"original"`, 1),
		strings.Replace(good, "Original", "Fixture-Private", 1), strings.Replace(good, "original", "sensitive-value", 1), strings.Replace(good, "Original", "other-secret", 1),
	} {
		if _, err := manualSourceState([]byte(bad), feeds); err == nil {
			t.Fatal("accepted ambiguous source or exposed private label")
		}
	}
}
