package migration

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func manualTreeFixture(t *testing.T) (string, manualTree) {
	t.Helper()
	etc := t.TempDir()
	manualUCIMust(t, os.Chmod(etc, 0700))
	want := make(manualTree)
	for _, name := range []string{"wellboard", "wellboard/profiles", "wellboard/subscriptions", "wellboard/empty", "nikki", "nikki/run", "nikki/scripts", "config"} {
		path := filepath.Join(etc, name)
		manualUCIMust(t, os.Mkdir(path, 0700))
		if name != "config" {
			want[name] = manualTreeEntry{Mode: 0700}
		}
	}
	for _, f := range []struct {
		name, data string
		mode       os.FileMode
	}{
		{"nikki/run/config.yaml", "mode: rule\n", 0600},
		{"nikki/scripts/fixture.sh", "#!/bin/sh\nexit 0\n", 0755},
		{"wellboard/state.json", "{\"fixture\":1}\n", 0644},
		{"wellboard/profiles/fixture.json", "{}\n", 0600},
		{"wellboard/subscriptions/fixture.txt", "https://feeds.example.invalid/fixture\n", 0600},
		{"config/nikki", "# excluded fixture\n", 0644},
	} {
		path := filepath.Join(etc, f.name)
		manualUCIMust(t, os.WriteFile(path, []byte(f.data), f.mode))
		manualUCIMust(t, os.Chmod(path, f.mode))
		if f.name != "config/nikki" {
			want[f.name] = manualTreeEntry{Mode: f.mode, Size: int64(len(f.data)), Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(f.data)))}
		}
	}
	return etc, want
}

func TestScanManualTree(t *testing.T) {
	etc, want := manualTreeFixture(t)
	check := func() {
		t.Helper()
		got, err := scanManualTree(etc)
		if err != nil {
			t.Fatal("scan rejected synthetic tree")
		}
		if len(got) != len(want) {
			t.Errorf("got %d entries, want %d", len(got), len(want))
		}
		for name, entry := range want {
			actual, ok := got[name]
			if !ok || actual.Mode.Perm() != entry.Mode || actual.Digest != entry.Digest ||
				(entry.Digest != "" && actual.Size != entry.Size) {
				t.Errorf("missing entry or incorrect metadata: %s", name)
			}
		}
		manualUCINotCreated(t, filepath.Join(etc, "wellboard", "hwid"))
	}
	check()

	const name = "wellboard/state.json"
	changed := []byte("{\"fixture\":2}\n")
	entry := want[name]
	if int64(len(changed)) != entry.Size {
		t.Fatal("fixture must mutate bytes without changing size")
	}
	manualUCIMust(t, os.WriteFile(filepath.Join(etc, name), changed, 0644))
	entry.Digest = fmt.Sprintf("%x", sha256.Sum256(changed))
	want[name] = entry
	check()
}

func TestScanManualTreeRejectsUnsafeEntries(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(string) error
	}{
		{"symlink file", func(etc string) error {
			return os.Symlink("state.json", filepath.Join(etc, "wellboard", "linked.json"))
		}},
		{"symlink directory", func(etc string) error {
			return os.Symlink("run", filepath.Join(etc, "nikki", "linked"))
		}},
		{"hardlink outside scanned roots", func(etc string) error {
			return os.Link(filepath.Join(etc, "wellboard", "state.json"), filepath.Join(etc, "config", "hardlink"))
		}},
		{"group-writable file", func(etc string) error {
			return os.Chmod(filepath.Join(etc, "wellboard", "state.json"), 0664)
		}},
		{"group-writable directory", func(etc string) error {
			return os.Chmod(filepath.Join(etc, "nikki", "run"), 0770)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			etc, _ := manualTreeFixture(t)
			manualUCIMust(t, tc.mutate(etc))
			if _, err := scanManualTree(etc); err == nil {
				t.Fatal("scan accepted unsafe entry")
			}
		})
	}
}

func TestManualDataReport(t *testing.T) {
	etc, want := manualTreeFixture(t)
	var bytes int64
	for _, entry := range want {
		bytes += entry.Size
	}
	for _, dir := range []string{"profiles", "subscriptions"} {
		folder := filepath.Join(etc, "nikki", dir)
		manualUCIMust(t, os.Mkdir(folder, 0755))
		manualUCIMust(t, os.WriteFile(filepath.Join(folder, "fixture"), []byte("abc"), 0600))
	}
	got, err := inspectManualData(etc)
	expected := ManualTreeReport{Files: 7, Directories: 9, Bytes: bytes + 6, ProfileFiles: 1, SubscriptionFiles: 1, InventoryOnly: true}
	if err != nil || got != expected {
		t.Fatalf("unexpected aggregate: %+v, %v", got, err)
	}
	manualUCIMust(t, os.Remove(filepath.Join(etc, "nikki/run/config.yaml")))
	if report, err := inspectManualData(etc); err != ErrSnapshot || report != (ManualTreeReport{}) {
		t.Fatal("missing runtime accepted")
	}
}

func TestScanManualTreeRejectsOversize(t *testing.T) {
	etc, _ := manualTreeFixture(t)
	manualUCIMust(t, os.Truncate(filepath.Join(etc, "wellboard/state.json"), manualTreeBytes+1))
	if _, err := scanManualTree(etc); err != ErrSnapshot {
		t.Fatal("oversized file accepted")
	}
}
