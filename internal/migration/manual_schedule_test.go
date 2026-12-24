package migration

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/nikki"
)

func TestStageManualSourcesSchedule(t *testing.T) {
	const prior = "https://prior.example.invalid/feed"
	const local = "https://local.example.invalid/feed"
	const remote = "https://remote.example.invalid/feed"
	const state = `{"version":3,"sources":[{"id":"prior","kind":"subscription","name":"Original","enabled":false,"update_interval_sec":7200,"url":"` + prior + `"}],"servers":[]}`
	parent := t.TempDir()
	manualUCIMust(t, os.Chmod(parent, 0700))
	root, dest := filepath.Join(parent, "restored"), filepath.Join(parent, "stage")
	for _, dir := range []string{root, filepath.Join(root, "config"), filepath.Join(root, "wellboard")} {
		manualUCIMust(t, os.Mkdir(dir, 0700))
		manualUCIMust(t, os.Chmod(dir, 0700))
	}
	config := filepath.Join(root, "config", "nikki")
	for path, data := range map[string]string{config: "config subscription 'fixture'\n", filepath.Join(root, "wellboard", "state.json"): state} {
		manualUCIMust(t, os.WriteFile(path, []byte(data), 0644))
		manualUCIMust(t, os.Chmod(path, 0644))
	}
	feeds, err := readNikkiSources104(config, func(context.Context) ([]nikki.SubscriptionEntry, error) {
		return []nikki.SubscriptionEntry{
			{URL: prior, Name: "Do not replace"},
			{URL: local, Name: "Local fixture", Prefer: "local"},
			{URL: remote, Name: "Remote fixture", Prefer: "remote"},
		}, nil
	})
	if err != nil {
		t.Fatal("could not read synthetic sources")
	}
	report, err := stageManualSources(root, dest, feeds)
	if err != nil || report.Subscriptions != 3 {
		t.Fatal("expected three staged subscriptions")
	}
	raw, err := os.ReadFile(filepath.Join(dest, "sources.json"))
	var profile model.Profile
	if err != nil || !model.StrictJSON(raw, &profile) || len(profile.Subscriptions) != 3 {
		t.Fatal("invalid staged sources.json")
	}
	old, a, b := profile.Subscriptions[0], profile.Subscriptions[1], profile.Subscriptions[2]
	if old.ID != "prior" || old.Name != "Original" || old.Enabled || old.AutoMinutes != 120 {
		t.Fatal("existing subscription settings changed")
	}
	if a.Name != "Local fixture" || b.Name != "Remote fixture" || !a.Enabled || !b.Enabled {
		t.Fatal("new subscriptions must remain enabled in input order")
	}
	if a.AutoMinutes != 0 || b.AutoMinutes != 0 {
		t.Fatal("Nikki prefer setting must not enable periodic updates")
	}
}
