package migration_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/migration"
)

var sources104Pass = []byte("wb104 sources negative passphrase")

// privateSourcesDir returns a fresh 0700 directory owned by the process.
func privateSourcesDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

// sealSources104 writes a 0700 state dir holding 0600 state.json and hwid,
// replaces the second source with the given JSON, seals the snapshot through
// Backup104 and returns the archive path plus a fresh unpublished dest.
func sealSources104(t *testing.T, second string) (archive, dest string) {
	t.Helper()
	root := privateSourcesDir(t)
	stateDir := filepath.Join(root, "state")
	archiveDir := filepath.Join(root, "archive")
	destDir := filepath.Join(root, "dest")
	for _, dir := range []string{stateDir, archiveDir, destDir} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	hwidBody := []byte("1234567890 " + strings.Repeat("ba", 32))
	if err := os.WriteFile(filepath.Join(stateDir, "hwid"), hwidBody, 0600); err != nil {
		t.Fatal(err)
	}
	stateBody := []byte(`{"version":3,"sources":[` +
		`{"id":"sub_a","kind":"subscription","name":"A","enabled":true,"url":"https://a.example.invalid/feed"},` +
		second + `]}`)
	if err := os.WriteFile(filepath.Join(stateDir, "state.json"), stateBody, 0600); err != nil {
		t.Fatal(err)
	}
	archive = filepath.Join(archiveDir, "wb104.bin")
	inv, err := migration.Backup104(stateDir, archive, sources104Pass)
	if err != nil {
		t.Fatalf("Backup104 fixture: %s", err)
	}
	if inv.Subscriptions != 2 {
		t.Fatalf("fixture inventory without two subscriptions: %+v", inv)
	}
	return archive, filepath.Join(destDir, "out")
}

// refuseSources104 requires an error, no publication at dest and no staging
// leftovers beside dest or the archive.
func refuseSources104(t *testing.T, archive, dest string) {
	t.Helper()
	if _, err := migration.StageSources104(archive, dest, sources104Pass); err == nil {
		t.Fatal("StageSources104 accepted a broken second source")
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("destination published after refusal: %v", err)
	}
	assertOnlyEntry(t, filepath.Dir(dest), "")
	assertOnlyEntry(t, filepath.Dir(archive), filepath.Base(archive))
}

// assertOnlyEntry fails when dir holds an entry other than allowed.
func assertOnlyEntry(t *testing.T, dir, allowed string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() != allowed {
			t.Fatalf("unexpected leftover %s in %s", entry.Name(), dir)
		}
	}
}

func TestStageSources104Refusals(t *testing.T) {
	cases := []struct {
		name   string
		second string
	}{
		{"duplicate id", `{"id":"sub_a","kind":"subscription","name":"B","enabled":true,"url":"https://b.example.invalid/feed"}`},
		{"duplicate url", `{"id":"sub_b","kind":"subscription","name":"B","enabled":true,"url":"https://a.example.invalid/feed"}`},
		{"unsafe url", `{"id":"sub_b","kind":"subscription","name":"B","enabled":true,"url":"http://b.example.invalid/feed"}`},
		{"negative interval", `{"id":"sub_b","kind":"subscription","name":"B","enabled":true,"url":"https://b.example.invalid/feed","update_interval_sec":-1}`},
		{"interval over week", `{"id":"sub_b","kind":"subscription","name":"B","enabled":true,"url":"https://b.example.invalid/feed","update_interval_sec":604801}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			archive, dest := sealSources104(t, tc.second)
			refuseSources104(t, archive, dest)
		})
	}
}
