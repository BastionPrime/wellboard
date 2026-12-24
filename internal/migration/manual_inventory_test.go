package migration

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/nikki"
	"github.com/wellboard/wellboard/internal/store"
	"github.com/wellboard/wellboard/internal/subscription"
)

func TestStageManualInventory(t *testing.T) {
	parent := t.TempDir()
	manualUCIMust(t, os.Chmod(parent, 0700))
	root, sourceDir, dest := filepath.Join(parent, "restored"), filepath.Join(parent, "sources-stage"), filepath.Join(parent, "inventory-stage")
	cache := filepath.Join(root, "nikki", "subscriptions")
	for _, dir := range []string{root, filepath.Join(root, "config"), filepath.Join(root, "wellboard"), filepath.Join(root, "nikki"), cache} {
		manualUCIMust(t, os.Mkdir(dir, 0700))
		manualUCIMust(t, os.Chmod(dir, 0700))
	}
	config := filepath.Join(root, "config", "nikki")
	manualUCIMust(t, os.WriteFile(config, []byte("config subscription 'fixture'\n"), 0644))
	manualUCIMust(t, os.WriteFile(filepath.Join(root, "wellboard", "state.json"), []byte(`{"version":3,"sources":[],"servers":[]}`), 0644))
	fixtures := []struct {
		section, url, name, password string
		port                         int
	}{
		{"zulu", "https://north.example.invalid/feed", "First fixture", "synthetic-private-north", 18443},
		{"alpha", "https://south.example.invalid/feed", "Second fixture", "synthetic-private-south", 18444},
	}
	var entries []nikki.SubscriptionEntry
	for _, f := range fixtures {
		data := fmt.Sprintf("proxies:\n  - {name: One, type: ss, server: 203.0.113.2, port: %d, cipher: aes-128-gcm, password: %s}\n", f.port, f.password)
		manualUCIMust(t, os.WriteFile(filepath.Join(cache, f.section+".yaml"), []byte(data), 0600))
		entries = append(entries, nikki.SubscriptionEntry{URL: f.url, Name: f.name, Sections: []string{f.section}})
	}
	feeds, err := readNikkiSources104(config, func(context.Context) ([]nikki.SubscriptionEntry, error) { return entries, nil })
	if err != nil {
		t.Fatal("could not read synthetic sources")
	}
	if report, err := stageManualSources(root, sourceDir, feeds); err != nil || report.Subscriptions != 2 {
		t.Fatal("could not prepare sources candidate")
	}
	inputPath := filepath.Join(sourceDir, "sources.json")
	input, err := os.ReadFile(inputPath)
	var source model.Profile
	if err != nil || !model.StrictJSON(input, &source) || len(source.Subscriptions) != 2 {
		t.Fatal("invalid sources candidate")
	}
	report, err := stageManualInventory(root, sourceDir, dest, feeds)
	if err != nil || report.Subscriptions != 2 || report.Servers != 2 {
		t.Fatal("expected two subscriptions and two staged servers")
	}
	path := filepath.Join(dest, "inventory.json")
	raw, err := os.ReadFile(path)
	var inventory model.Profile
	if err != nil || !model.StrictJSON(raw, &inventory) || len(inventory.Servers) != 2 || !reflect.DeepEqual(inventory.Subscriptions, source.Subscriptions) {
		t.Fatal("invalid inventory or changed subscriptions")
	}
	for _, marker := range []string{"https://", "example.invalid", "synthetic-private-", "203.0.113.2", `"password"`, `"raw"`} {
		if bytes.Contains(raw, []byte(marker)) {
			t.Fatal("public inventory contains private data")
		}
	}
	for _, dir := range []string{"profiles", "sources"} {
		st, err := os.Lstat(filepath.Join(dest, dir))
		if err != nil || !st.IsDir() {
			t.Fatalf("expected staged directory %s", dir)
		}
	}
	manualUCIMust(t, filepath.WalkDir(dest, func(_ string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name := e.Name(); strings.HasPrefix(name, "hwid") || strings.HasPrefix(name, "baseline") || name == "journal.json" {
			t.Fatal("inventory contains identity or boot state")
		}
		return nil
	}))
	bySubscription, seen := map[string]model.ProfileServer{}, map[string]bool{}
	for _, server := range inventory.Servers {
		if server.ID == "" || seen[server.ID] || bySubscription[server.SubscriptionID].ID != "" || server.Name != "One" || server.Type != "ss" {
			t.Fatal("unexpected server identity or subscription binding")
		}
		seen[server.ID] = true
		bySubscription[server.SubscriptionID] = server
	}
	vault := store.Vault{Root: filepath.Join(dest, "profiles")}
	for i, f := range fixtures {
		sub := inventory.Subscriptions[i]
		if sub.ID == "" || sub.Name != f.name || sub.AutoMinutes != 0 {
			t.Fatal("wrong subscription identity, name or schedule")
		}
		if err := vault.WithURL(inventory.ID, sub.URLRef, func(got string) error {
			if got != f.url {
				return ErrSnapshot
			}
			return nil
		}); err != nil {
			t.Fatal("incorrect inventory URL binding")
		}
		server, ok := bySubscription[sub.ID]
		if !ok {
			t.Fatal("subscription has no staged server")
		}
		want, err := subscription.ProxySource(model.Server{ID: server.ID, SourceID: sub.ID, Name: "One", Type: "ss",
			Raw: map[string]any{"name": "One", "type": "ss", "server": "203.0.113.2", "port": f.port, "cipher": "aes-128-gcm", "password": f.password}})
		if err != nil {
			t.Fatal("invalid expected proxy fixture")
		}
		if same, err := vault.SameProxySource(server.SecretRef, want); err != nil || !same {
			t.Fatal("incorrect stored proxy or source-specific port")
		}
	}
	if _, err := stageManualInventory(root, sourceDir, dest, feeds); err == nil {
		t.Fatal("accepted an existing inventory destination")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(raw, after) {
		t.Fatal("existing inventory changed")
	}
	after, err = os.ReadFile(inputPath)
	if err != nil || !bytes.Equal(input, after) {
		t.Fatal("sources candidate changed")
	}
}
