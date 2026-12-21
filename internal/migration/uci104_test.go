package migration

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/wellboard/wellboard/internal/store"
)

func TestUCI104Recovery(t *testing.T) {
	for _, scenario := range []string{"interrupted", "stopped", "collision", "changed", "corrupt", "link", "fresh"} {
		t.Run(scenario, func(t *testing.T) {
			etc := t.TempDir()
			dir := filepath.Join(etc, "config")
			if err := os.Mkdir(dir, 0755); err != nil {
				t.Fatal(err)
			}
			slot := filepath.Join(etc, ".wellboard-uci104")
			stopped := func() error { return nil }
			blocked := func() error { return errors.New("busy") }
			write := func(path, s string) {
				t.Helper()
				if err := os.WriteFile(path, []byte(s), 0600); err != nil {
					t.Fatal(err)
				}
			}
			move := func(a, b string) {
				t.Helper()
				if err := os.Rename(a, b); err != nil {
					t.Fatal(err)
				}
			}
			check := func(folder, name string) {
				t.Helper()
				path := filepath.Join(folder, name)
				b, err := os.ReadFile(path)
				if err != nil || string(b) != "old-"+name {
					t.Fatal("wrong contents", name)
				}
				st, err := os.Stat(path)
				if err != nil || st.Mode().Perm() != 0600 {
					t.Fatal("wrong permissions", name)
				}
			}
			for _, n := range uciNames104 {
				write(filepath.Join(dir, n), "old-"+n)
			}
			if scenario == "stopped" || scenario == "collision" {
				guard := blocked
				if scenario == "collision" {
					guard = stopped
					write(filepath.Join(dir, "nikki.apk-new"), "unrelated")
				}
				if SaveUCI104(etc, guard) == nil {
					t.Fatal("unsafe save")
				}
				for _, n := range uciNames104 {
					check(dir, n)
				}
				return
			}
			if err := SaveUCI104(etc, stopped); err != nil {
				t.Fatal(err)
			}
			for _, n := range uciNames104 {
				check(slot, n)
			}
			if RestoreUCI104(etc, blocked) == nil {
				t.Fatal("restored while running")
			}
			file := filepath.Join(dir, "nikki")
			switch scenario {
			case "interrupted":
				move(filepath.Join(slot, "wellboard"), filepath.Join(dir, "wellboard"))
			case "changed":
				write(file, "local-change")
			case "corrupt":
				write(filepath.Join(slot, "nikki"), "tampered")
			case "link":
				if err := os.Symlink("missing", file); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "changed" || scenario == "corrupt" || scenario == "link" {
				if RestoreUCI104(etc, stopped) == nil {
					t.Fatal("unexpected restore")
				}
				check(slot, "wellboard")
				if _, err := os.Stat(filepath.Join(dir, "wellboard")); !os.IsNotExist(err) {
					t.Fatal("partial write")
				}
				return
			}
			for i := 0; i < 2; i++ {
				if err := RestoreUCI104(etc, stopped); err != nil {
					t.Fatal(err)
				}
			}
			for _, n := range uciNames104 {
				check(dir, n)
			}
			if SaveUCI104(etc, stopped) != ErrRollbackExists {
				t.Fatal("reused rollback")
			}
		})
	}
}

func TestUCI104Factory(t *testing.T) {
	b, err := os.ReadFile("../../openwrt/files/etc/config/wellboard")
	if err != nil || store.Digest(b) != factoryClient104 {
		t.Fatal("review new default before migrating")
	}
}

// Driven only by the disposable APK root in openwrt/tests/rollback-apk.sh.
func TestUCI104PackagePhase(t *testing.T) {
	phase := os.Getenv("WB_TEST_APK_PHASE")
	if phase == "" {
		t.Skip("requires apk fixture")
	}
	const etc = "/tmp/root/etc"
	if os.Geteuid() != 65534 || os.Getenv("WB_TEST_APK_ROOT") != etc {
		t.Fatal("test root")
	}
	off := func() error { return nil }
	var err error
	switch phase {
	case "data-fixture":
		initSwitchFixture104(t, etc+"/wellboard")
	case "data-switch":
		switchFixture104(t, etc+"/wellboard")
	case "data-interrupt":
		if err := candidateData104(etc, off); err != nil {
			t.Fatal(err)
		}
		os.Exit(73)
	case "save":
		var record recoveryRecord104
		record.Installed, err = inventoryDigest104("/tmp/root")
		if err != nil {
			t.Fatal(err)
		}
		for name, target := range map[string]*string{"world": &record.World, "arch": &record.Arch} {
			b, err := os.ReadFile(etc + "/apk/" + name)
			if err != nil {
				t.Fatal(err)
			}
			*target = store.Digest(b)
			if name == "world" {
				for _, pkg := range legacyPackages104[5:] {
					if bytes.Contains(b, []byte(pkg.name+"><")) {
						record.Engine = pkg.name
					}
				}
			}
		}
		if err := captureRetained104("/tmp/root", &record); err != nil {
			t.Fatal(err)
		}
		data, err2 := json.Marshal(record)
		if err2 != nil || write104("/tmp/record", data) != nil {
			t.Fatal("record")
		}
		err = SaveWithBoot104(etc, off)
	case "install", "refuse-install", "rollback", "refuse-rollback", "from-candidate", "refuse-candidate", "stop-refused", "stop-fails", "stop-running", "stop-edited", "stop-stale", "stop-success":
		var record recoveryRecord104
		raw, err2 := os.ReadFile("/tmp/record")
		if err2 != nil || json.Unmarshal(raw, &record) != nil {
			t.Fatal("receipt")
		}
		if len(phase) > 5 && phase[:5] == "stop-" {
			calls, resumes := 0, 0
			stopped := false
			check := func() error {
				if !stopped {
					return ErrAPKConfigConflict
				}
				return nil
			}
			stop := func() error {
				calls++
				if phase == "stop-fails" {
					return ErrAPKConfigConflict
				}
				stopped = phase != "stop-running"
				if phase == "stop-stale" {
					return nil
				}
				cfg := etc + "/config/wellboard"
				data, e := os.ReadFile(cfg)
				if e != nil {
					t.Fatal(e)
				}
				data = bytes.Replace(data, []byte("enabled '1'"), []byte("enabled '0'"), 1)
				if store.Digest(data) != committedClient104 {
					t.Fatal("wrong disabled config")
				}
				if e = os.WriteFile(cfg, data, 0644); e != nil {
					t.Fatal(e)
				}
				if phase == "stop-edited" {
					return os.WriteFile("/tmp/root/www/wellboard/index.html", []byte("changed during stop"), 0644)
				}
				return nil
			}
			err = rollbackWithStop104("/tmp/root", "/tmp/candidate-kit", "/tmp/kit", record, check, func() error { resumes++; return checkRestored104(etc) }, stop)
			if phase == "stop-success" {
				if err != nil || resumes != 1 || calls != 1 {
					t.Fatal(phase, err, resumes, calls)
				}
			} else if err == nil || resumes != 0 || calls > 1 || (calls == 0) != (phase == "stop-refused") {
				t.Fatal(phase, err, resumes, calls)
			}
			return
		}
		if phase == "from-candidate" || phase == "refuse-candidate" {
			resumed := false
			err = rollbackCandidate104("/tmp/root", "/tmp/candidate-kit", "/tmp/kit", record, off, func() error { resumed = true; return checkRestored104(etc) })
			if phase == "refuse-candidate" {
				if err == nil || resumed {
					t.Fatal("unsafe candidate removal")
				}
				return
			}
			if !resumed {
				t.Fatal("did not reach service recovery", err)
			}
			break
		}
		install := func() error { return installLegacy104("/tmp/root", "/tmp/kit", record, off) }
		if phase == "rollback" || phase == "refuse-rollback" {
			started := false
			baseline := func() error {
				ok, err := restoreState104("/tmp/root", record)
				if err != nil || !ok {
					return ErrAPKInventory
				}
				return nil
			}
			err = rollback104(etc, install, baseline, off, func() error { started = true; return checkRestored104(etc) })
			if phase == "refuse-rollback" {
				if err == nil || started {
					t.Fatal("unsafe rollback")
				}
				return
			}
			if !started {
				t.Fatal("resume not reached", err)
			}
			break
		}
		err = install()
		if phase == "refuse-install" {
			if err == nil {
				t.Fatal("install should have been refused")
			}
			return
		}
	case "service-ready", "refuse-service":
		err = checkRestored104(etc)
		if phase == "refuse-service" {
			if err == nil {
				t.Fatal("accepted incomplete service state")
			}
			return
		}
	case "upgrade-plan", "refuse-upgrade":
		var report APKReport104
		report, err = checkAPKSet104("/tmp/root", "/tmp/kit", "/tmp/candidate-kit")
		if err == nil {
			if report.footprint.installed <= report.Bytes || report.footprint.entries < 8 {
				t.Fatal("incomplete APK footprint", report.footprint)
			}
			t.Logf("unpacked=%d entries=%d", report.footprint.installed, report.footprint.entries)
		}
		if phase == "refuse-upgrade" {
			if !errors.Is(err, ErrAPKSolver) {
				t.Fatal("expected offline solver refusal", err)
			}
			return
		}
	case "swap", "swap-refuse", "swap-interrupt":
		var record recoveryRecord104
		raw, e := os.ReadFile("/tmp/record")
		if e != nil || json.Unmarshal(raw, &record) != nil {
			t.Fatal("swap record")
		}
		checks := 0
		guard := func() error {
			checks++
			if phase == "swap-refuse" && checks == 3 {
				return ErrSnapshot
			}
			if phase == "swap-interrupt" {
				if done, e := restoreState104("/tmp/root", record); e == nil && !done {
					return ErrSnapshot
				}
			}
			return nil
		}
		err = swapPackages104("/tmp/root", "/tmp/candidate-kit", "/tmp/kit", record, guard)
		if phase != "swap" {
			done, e := restoreState104("/tmp/root", record)
			if err == nil || e != nil || done != (phase == "swap-refuse") || checks < 3 {
				t.Fatal(phase, err, e, done, checks)
			}
			return
		}
	case "candidate-plan", "refuse-plan", "active-check", "refuse-active":
		var record recoveryRecord104
		raw, readErr := os.ReadFile("/tmp/record")
		if readErr != nil || json.Unmarshal(raw, &record) != nil {
			t.Fatal("receipt")
		}
		if phase == "active-check" || phase == "refuse-active" {
			err = checkActiveCandidate104("/tmp/root", "/tmp/candidate-kit", record)
			if phase == "refuse-active" {
				if err == nil {
					t.Fatal("accepted unsafe installed candidate")
				}
				return
			}
			break
		}
		err = checkCandidatePlan104("/tmp/root", "/tmp/candidate-kit", record, off)
		if phase == "refuse-plan" {
			if err == nil {
				t.Fatal("unsafe candidate accepted")
			}
			return
		}
	case "candidate":
		err = CheckCandidateUCI104(etc)
	case "restore":
		err = RestoreWithBoot104(etc, off)
	default:
		t.Fatal("unexpected phase")
	}
	if err != nil {
		t.Fatal(phase, err)
	}
}

func TestUCI104Modes(t *testing.T) {
	factory := []byte("synthetic factory")
	old := factoryOld104["wellboard"]
	factoryOld104["wellboard"] = store.Digest(factory)
	t.Cleanup(func() { factoryOld104["wellboard"] = old })
	etc := t.TempDir()
	dir := filepath.Join(etc, "config")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	wb := filepath.Join(dir, "wellboard")
	nk := filepath.Join(dir, "nikki")
	if os.WriteFile(wb, factory, 0600) != nil || os.WriteFile(nk, []byte("old-nikki"), 0600) != nil {
		t.Fatal("fixture")
	}
	off := func() error { return nil }
	if err := SaveUCI104(etc, off); err != nil {
		t.Fatal(err)
	}
	if os.WriteFile(wb, factory, 0644) != nil || os.Chmod(wb, 0644) != nil {
		t.Fatal("factory reinstall")
	}
	for i := 0; i < 2; i++ {
		if err := RestoreUCI104(etc, off); err != nil {
			t.Fatal(err)
		}
		st, err := os.Stat(wb)
		if err != nil || st.Mode().Perm() != 0600 {
			t.Fatal("restore lost private mode on unchanged content")
		}
	}
}

func TestUCI104Interruption(t *testing.T) {
	for _, phase := range []string{"save", "restore"} {
		t.Run(phase, func(t *testing.T) {
			etc := t.TempDir()
			dir := filepath.Join(etc, "config")
			slot := filepath.Join(etc, ".wellboard-uci104")
			if err := os.Mkdir(dir, 0755); err != nil {
				t.Fatal(err)
			}
			for _, name := range uciNames104 {
				if err := os.WriteFile(filepath.Join(dir, name), []byte("old-"+name), 0600); err != nil {
					t.Fatal(err)
				}
			}
			off := func() error { return nil }
			calls := 0
			interrupt := func() error {
				calls++
				if calls == 3 {
					return errors.New("service resumed")
				}
				return nil
			}
			first, second := slot, dir
			if phase == "save" {
				if SaveUCI104(etc, interrupt) != ErrSnapshot {
					t.Fatal("save was not interrupted")
				}
			} else {
				if err := SaveUCI104(etc, off); err != nil {
					t.Fatal(err)
				}
				if RestoreUCI104(etc, interrupt) != ErrSnapshot {
					t.Fatal("restore was not interrupted")
				}
				first, second = dir, slot
			}
			if _, err := os.Stat(filepath.Join(first, "wellboard")); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(second, "nikki")); err != nil {
				t.Fatal(err)
			}
			if err := RestoreUCI104(etc, off); err != nil {
				t.Fatal(err)
			}
			for _, name := range uciNames104 {
				data, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil || string(data) != "old-"+name {
					t.Fatal("lost", name)
				}
			}
		})
	}
}
