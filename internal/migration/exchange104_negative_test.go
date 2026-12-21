package migration

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/model"
)

func TestExchange104Refusals(t *testing.T) {
	root := temp104(t)
	live := filepath.Join(root, "wellboard")
	archive := filepath.Join(root, "snapshot")
	slot := filepath.Join(root, ".wellboard-104")
	if err := os.Mkdir(live, 0700); err != nil {
		t.Fatal(err)
	}
	original := `{"version":3,"settings":{"default_policy":{"type":"direct"}}}`
	state := filepath.Join(live, "state.json")
	put := func(path, value string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put(state, original)
	put(filepath.Join(live, "hwid"), "synthetic-hwid-104\n"+strings.Repeat("ba", 32)+"\n")
	if _, err := Backup104(live, archive, restore104Pass); err != nil {
		t.Fatal(err)
	}
	off := func() error { return nil }
	blocked := func() error { return errors.New("test: active") }
	prepare := func(stage string, p model.Profile) error {
		raw, err := json.Marshal(p)
		if err != nil {
			return err
		}
		put(filepath.Join(stage, "baseline.json"), string(raw))
		put(filepath.Join(stage, "network.json"), `{"demo":true}`)
		put(filepath.Join(stage, "network-site.json"), `{"demo":true}`)
		return nil
	}
	refuse := func(callback func(string, model.Profile) error, verify func() error) {
		t.Helper()
		inv, err := Switch104(archive, live, restore104Pass, callback, verify)
		if err != ErrSnapshot || inv != (Inventory104{}) {
			t.Fatal("wrong failure", err)
		}
		if _, err = os.Lstat(slot); !os.IsNotExist(err) {
			t.Fatal("residual slot")
		}
		if _, err = os.Lstat(state); err != nil {
			t.Fatal("legacy missing")
		}
	}
	refuse(prepare, blocked)
	lock, _, err := lock104(live)
	if err != nil {
		t.Fatal(err)
	}
	refuse(prepare, off)
	lock.Close()
	put(state, original+" ")
	refuse(prepare, off)
	put(state, original)
	refuse(func(string, model.Profile) error { return nil }, off)
	refuse(func(stage string, p model.Profile) error { put(state, original+"\n"); return prepare(stage, p) }, off)
	if b, err := os.ReadFile(state); err != nil || string(b) != original+"\n" {
		t.Fatal("concurrent edit lost")
	}
	put(state, original)
	checks := 0
	refuse(prepare, func() error {
		checks++
		if checks == 2 {
			return blocked()
		}
		return nil
	})
	if checks != 2 {
		t.Fatal("no final off check")
	}
	if _, err := Switch104(archive, live, restore104Pass, prepare, off); err != nil {
		t.Fatal(err)
	}
	if Revert104(live, blocked) != ErrSnapshot {
		t.Fatal("revert while enabled")
	}
	prior := filepath.Join(slot, "data", "state.json")
	put(prior, original+" ")
	if Revert104(live, off) != ErrSnapshot {
		t.Fatal("foreign rollback")
	}
	put(prior, original)
	if _, err := os.Stat(filepath.Join(live, "baseline.json")); err != nil {
		t.Fatal("lost candidate")
	}
	if err := Revert104(live, off); err != nil {
		t.Fatal(err)
	}
	if _, err := Switch104(archive, live, restore104Pass, prepare, off); err != ErrRollbackExists {
		t.Fatal("retained candidate not detected")
	}
	if _, err := os.Stat(filepath.Join(slot, "data", "baseline.json")); err != nil {
		t.Fatal("retained candidate lost")
	}
	if paths, err := filepath.Glob(filepath.Join(root, ".wellboard-stage-*")); err != nil || len(paths) != 0 {
		t.Fatal("staging residue")
	}
}
