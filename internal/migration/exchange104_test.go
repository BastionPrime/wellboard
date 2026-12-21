package migration_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/migration"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
)

// Positive round trip for Switch104 and Revert104 on a synthetic legacy
// directory: the archive is sealed outside live through Backup104, the staged
// baseline is prepared like StageInitial104, and revert must bring back every
// old byte and permission, including a stray file outside the snapshot. A
// repeated switch and a repeated revert must be refused; the test never
// relies on internal staging or receipt directory names.

var switch104Pass = []byte("wb104 switch roundtrip passphrase")

func TestSwitch104RoundTrip(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	live := filepath.Join(root, "wellboard")
	backupDir := filepath.Join(root, "backup")
	for _, dir := range []string{live, backupDir} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}

	state, err := json.Marshal(model.State{
		Version: store.CurrentVersion,
		Settings: model.Settings{
			DefaultPolicy: model.Target{Type: model.TargetDirect},
		},
		Sources: []model.Source{
			{ID: "sub_a", Kind: string(model.SourceSubscription), Name: "A", URL: "https://a.example.invalid/feedA", Enabled: true, UpdateIntervalSec: 3600},
			{ID: "sub_b", Kind: string(model.SourceSubscription), Name: "B", URL: "https://b.example.invalid/feedB", Enabled: true, UpdateIntervalSec: 3600},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	legacy := map[string][]byte{
		"state.json": state,
		"hwid":       []byte("synthetic-hwid-switch104\n" + strings.Repeat("ca", 32) + "\n"),
		"extra.txt":  []byte("legacy stray file\n"),
	}
	for name, body := range legacy {
		if err := os.WriteFile(filepath.Join(live, name), body, 0600); err != nil {
			t.Fatal(err)
		}
	}

	archive := filepath.Join(backupDir, "wb104.bin")
	base, err := migration.Backup104(live, archive, switch104Pass)
	if err != nil || base != (migration.Inventory104{Subscriptions: 2}) {
		t.Fatalf("Backup104 fixture: inventory %+v err %v", base, err)
	}

	var staged model.Profile
	prepare := func(stage string, p model.Profile) error {
		baseline, err := json.Marshal(p)
		if err != nil {
			return err
		}
		staged = p
		files := map[string][]byte{
			"baseline.json":     baseline,
			"network.json":      []byte(`{"plan":"synthetic-switch104"}`),
			"network-site.json": []byte(`{"site":"lab"}`),
		}
		for name, body := range files {
			if err := os.WriteFile(filepath.Join(stage, name), body, 0600); err != nil {
				return err
			}
		}
		return nil
	}
	off := func() error { return nil }

	inv, err := migration.Switch104(archive, live, switch104Pass, prepare, off)
	if err != nil {
		t.Fatalf("switch: %v", err)
	}
	if inv != base {
		t.Fatalf("switch inventory %+v, want %+v", inv, base)
	}
	if len(staged.Subscriptions) != 2 || staged.DefaultAction.Kind != "DIRECT" {
		t.Fatal("unexpected staged profile")
	}
	if _, err := migration.Switch104(archive, live, switch104Pass, prepare, off); err == nil {
		t.Fatal("repeated switch must be refused")
	}

	if err := migration.Revert104(live, off); err != nil {
		t.Fatalf("revert: %v", err)
	}
	if err := migration.Revert104(live, off); err == nil {
		t.Fatal("repeated revert must be refused")
	}

	for name, want := range legacy {
		path := filepath.Join(live, name)
		got, err := os.ReadFile(path)
		if err != nil || string(got) != string(want) {
			t.Fatalf("%s damaged after revert: %v", name, err)
		}
		st, err := os.Stat(path)
		if err != nil || st.Mode().Perm() != 0600 {
			t.Fatalf("%s mode after revert: %v err %v", name, st, err)
		}
	}
	entries, err := os.ReadDir(live)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(legacy) {
		t.Fatalf("live not restored, %d entries on disk", len(entries))
	}
	for _, entry := range entries {
		if _, ok := legacy[entry.Name()]; !ok {
			t.Fatalf("switch leftover after revert: %s", entry.Name())
		}
	}
	if st, err := os.Stat(live); err != nil || st.Mode().Perm() != 0700 {
		t.Fatalf("live mode after revert: %v err %v", st, err)
	}
}
