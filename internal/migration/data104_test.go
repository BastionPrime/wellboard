package migration

import (
	"encoding/json"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDataState104(t *testing.T) {
	for _, kind := range []string{"empty", "missing", "mode", "link", "overwrite", "extra", "switched", "normal"} {
		t.Run(kind, func(t *testing.T) {
			etc := t.TempDir()
			dir := filepath.Join(etc, "wellboard")
			slot := filepath.Join(etc, ".wellboard-uci104")
			for _, p := range []string{dir, slot} {
				if err := os.Mkdir(p, 0700); err != nil {
					t.Fatal(err)
				}
			}
			state := filepath.Join(dir, "state.json")
			if kind != "empty" {
				if err := os.WriteFile(state, []byte("original"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := saveDataState104(etc, slot); err != nil {
				t.Fatal(err)
			}
			var err error
			switch kind {
			case "empty":
				err = os.Remove(dir)
			case "missing":
				err = os.Rename(dir, dir+"-old")
			case "mode":
				err = os.Chmod(dir, 0755)
			case "link":
				err = os.Symlink(state, filepath.Join(dir, "alias"))
			case "overwrite":
				err = os.WriteFile(state, []byte("modified"), 0600)
			case "extra":
				err = os.WriteFile(filepath.Join(dir, "other"), []byte("x"), 0600)
			case "switched":
				err = os.WriteFile(filepath.Join(dir, receipt104), []byte("x"), 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			if kind == "empty" && checkDataState104(etc, false) == nil {
				t.Fatal("created outside install")
			}
			err = checkDataState104(etc, true)
			if kind == "empty" || kind == "normal" {
				if err != nil || !privateDir(dir) || checkDataState104(etc, false) != nil {
					t.Fatal("trusted data", err)
				}
			} else if err == nil {
				t.Fatal("unsafe data accepted")
			}
			if kind == "missing" {
				if _, err := os.Lstat(dir); !os.IsNotExist(err) {
					t.Fatal("invented replacement")
				}
			}
		})
	}
}

func initSwitchFixture104(t *testing.T, live string) {
	t.Helper()
	state, err := json.Marshal(model.State{Version: store.CurrentVersion, Settings: model.Settings{DefaultPolicy: model.Target{Type: model.TargetDirect}}, Sources: []model.Source{
		{ID: "sub_a", Kind: string(model.SourceSubscription), Name: "A", URL: "https://a.example.invalid/feedA", Enabled: true, UpdateIntervalSec: 3600},
		{ID: "sub_b", Kind: string(model.SourceSubscription), Name: "B", URL: "https://b.example.invalid/feedB", Enabled: true, UpdateIntervalSec: 3600},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"state.json": state, "hwid": []byte("synthetic-hwid-switch104\n" + strings.Repeat("ca", 32) + "\n"), "extra.txt": []byte("original extra")} {
		if err := write104(filepath.Join(live, name), data); err != nil {
			t.Fatal(err)
		}
	}
}

func switchFixture104(t *testing.T, live string) {
	t.Helper()
	backup := filepath.Join(filepath.Dir(live), "backup-test")
	if err := os.Mkdir(backup, 0700); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(backup, "bundle")
	pass := []byte("synthetic test backup 104")
	inv, err := Backup104(live, archive, pass)
	if err != nil || inv.Subscriptions != 2 {
		t.Fatal("backup", err)
	}
	out, err := Switch104(archive, live, pass, func(stage string, p model.Profile) error {
		if len(p.Subscriptions) != 2 {
			return ErrSnapshot
		}
		baseline, err := json.Marshal(p)
		if err != nil {
			return err
		}
		for name, data := range map[string][]byte{"baseline.json": baseline, "network.json": []byte(`{}`), "network-site.json": []byte(`{}`)} {
			if err := write104(filepath.Join(stage, name), data); err != nil {
				return err
			}
		}
		return nil
	}, func() error { return nil })
	if err != nil || inv != out {
		t.Fatal("switch", err)
	}
}

func TestCandidateData104(t *testing.T) {
	etc := legacyBootFixture104(t)
	live := filepath.Join(etc, "wellboard")
	saved := filepath.Join(etc, ".wellboard-104", "data")
	initSwitchFixture104(t, live)
	off := func() error { return nil }
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(SaveWithBoot104(etc, off))
	factory, err := os.ReadFile("../../openwrt/files/etc/config/wellboard")
	must(err)
	must(write104(filepath.Join(etc, "config", "wellboard"), factory))
	switchFixture104(t, live)
	must(candidateData104(etc, nil))
	before, err := os.Stat(live)
	must(err)
	guard := func(f func() error) {
		t.Helper()
		if candidateData104(etc, f) == nil {
			t.Fatal("accepted unsafe exchange")
		}
		after, err := os.Stat(live)
		must(err)
		if !os.SameFile(before, after) {
			t.Fatal("moved live data")
		}
	}
	guard(func() error { return ErrSnapshot })
	marker := filepath.Join(live, ".startup-pending")
	must(write104(marker, []byte("unconfirmed")))
	guard(off)
	must(os.Remove(marker))
	receipt := filepath.Join(live, receipt104)
	must(os.Rename(receipt, receipt+".good"))
	must(write104(receipt, []byte(strings.Repeat("0", 64))))
	guard(off)
	must(os.Rename(receipt+".good", receipt))
	extra := filepath.Join(saved, "extra.txt")
	guard(func() error { return os.WriteFile(extra, []byte("changed after preflight"), 0600) })
	guard(off)
	must(os.WriteFile(extra, []byte("original extra"), 0600))
	must(candidateData104(etc, off))
	must(checkDataState104(etc, false))
	must(candidateData104(etc, off))
	kept, err := os.Stat(saved)
	must(err)
	if !os.SameFile(before, kept) {
		t.Fatal("lost trial directory")
	}
}
