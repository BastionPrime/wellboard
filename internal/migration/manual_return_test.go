package migration

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/store"
)

func TestReturnManualUCI(t *testing.T) {
	stopped := func() error { return nil }
	busy := errors.New("synthetic stop guard refusal")
	for _, name := range []string{"nil guard", "guard error", "resume and no-op", "foreign last file", "symlink last file", "wrong password"} {
		t.Run(name, func(t *testing.T) {
			etc, archive, _, password := manualUCIFixture(t, 4)
			manualUCIMust(t, backupManualUCI(etc, archive, password))
			dir := filepath.Join(etc, "config")
			for _, f := range manualUCIFiles {
				manualUCIMust(t, os.Remove(filepath.Join(dir, f.name)))
			}
			last := filepath.Join(dir, "wellboard.apk-new")
			const foreign = "synthetic foreign file"
			checkFiles := func(all bool) map[string]os.FileInfo {
				t.Helper()
				files := make(map[string]os.FileInfo)
				for _, f := range manualUCIFiles {
					path := filepath.Join(dir, f.name)
					st, err := os.Lstat(path)
					if !all && os.IsNotExist(err) {
						continue
					}
					if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != f.mode {
						t.Fatalf("wrong restored mode or type: %s", f.name)
					}
					data, err := os.ReadFile(path)
					if err != nil || string(data) != f.data {
						t.Fatalf("wrong restored bytes: %s", f.name)
					}
					files[f.name] = st
				}
				return files
			}
			guard := stopped
			switch name {
			case "nil guard":
				guard = nil
			case "guard error":
				guard = func() error { return busy }
			case "wrong password":
				password = []byte("synthetic incorrect UCI password")
			case "foreign last file":
				manualUCIMust(t, os.WriteFile(last, []byte(foreign), 0600))
			case "symlink last file":
				manualUCIMust(t, os.Symlink("synthetic-missing-target", last))
			case "resume and no-op":
				guard = func() error {
					for _, f := range manualUCIFiles {
						if _, err := os.Lstat(filepath.Join(dir, f.name)); !os.IsNotExist(err) {
							return busy
						}
					}
					return nil
				}
				if returnManualUCI(etc, archive, password, guard) == nil {
					t.Fatal("return did not stop after the first file")
				}
				partial := checkFiles(false)
				if len(partial) != 1 {
					t.Fatalf("expected one file before guard refused, got %d", len(partial))
				}
				manualUCIMust(t, returnManualUCI(etc, archive, password, stopped))
				complete := checkFiles(true)
				for path, st := range partial {
					if !os.SameFile(st, complete[path]) {
						t.Fatal("resume replaced a previously restored file")
					}
				}
				manualUCIMust(t, returnManualUCI(etc, archive, password, stopped))
				for path, st := range checkFiles(true) {
					if !os.SameFile(st, complete[path]) {
						t.Fatalf("idempotent return replaced %s", path)
					}
				}
				return
			}
			if returnManualUCI(etc, archive, password, guard) == nil {
				t.Fatal("unsafe return succeeded")
			}
			entries, err := os.ReadDir(dir)
			manualUCIMust(t, err)
			switch name {
			case "foreign last file", "symlink last file":
				if len(entries) != 1 || entries[0].Name() != filepath.Base(last) {
					t.Fatal("return wrote files before detecting the last-path conflict")
				}
				if name == "symlink last file" {
					target, err := os.Readlink(last)
					if err != nil || target != "synthetic-missing-target" {
						t.Fatal("existing symlink changed")
					}
					manualUCINotCreated(t, filepath.Join(dir, target))
				} else {
					data, err := os.ReadFile(last)
					if err != nil || string(data) != foreign {
						t.Fatal("existing foreign file changed")
					}
				}
			default:
				if len(entries) != 0 {
					t.Fatal("return changed the config directory on rejection")
				}
			}
		})
	}
}

func TestManualReturnFactorySuccessiveBackups(t *testing.T) {
	factory := []byte("synthetic factory config\n")
	pin := factoryOld104["nikki"]
	factoryOld104["nikki"] = store.Digest(factory)
	t.Cleanup(func() { factoryOld104["nikki"] = pin })
	etc, archive, _, password := manualUCIFixture(t, 3)
	path := filepath.Join(etc, "config", "nikki")
	stopped := func() error { return nil }
	var prior string
	var held os.FileInfo
	for _, name := range []string{"trial", "installed"} {
		t.Run(name, func(t *testing.T) {
			backup := filepath.Join(filepath.Dir(archive), name)
			manualUCIMust(t, os.Mkdir(backup, 0700))
			file := filepath.Join(backup, "uci.wbk")
			manualUCIMust(t, backupManualUCI(etc, file, password))
			manualUCIMust(t, os.WriteFile(path, factory, 0600))
			if err := manualUCIPhase(etc, file, password, stopped, sync104, true); err != nil {
				t.Fatalf("factory preflight for %s: %v", name, err)
			}
			manualUCIMust(t, returnManualUCI(etc, file, password, stopped))
			slot, _ := manualFactorySlots(etc, backup)
			if !privateDir(slot) || manualFactorySlotsFree(etc, backup) {
				t.Fatal("missing private factory slot")
			}
			if prior != "" {
				info, err := os.Lstat(prior)
				if err != nil || !os.SameFile(info, held) || filepath.Dir(prior) == slot {
					t.Fatal("previous factory changed or reused")
				}
			}
			prior = filepath.Join(slot, "nikki")
			var err error
			held, err = os.Lstat(prior)
			manualUCIMust(t, err)
			if err := manualUCIPhase(etc, file, password, stopped, sync104, true); err != nil {
				t.Fatal("same return did not resume", err)
			}
			got, err := os.ReadFile(path)
			if err != nil || string(got) != manualUCIFiles[0].data {
				t.Fatal("original config missing")
			}
		})
	}
}

func TestManualReturnFactory(t *testing.T) {
	factory := []byte("synthetic factory config\n")
	pin := factoryOld104["nikki"]
	factoryOld104["nikki"] = store.Digest(factory)
	t.Cleanup(func() { factoryOld104["nikki"] = pin })
	for _, scenario := range []string{"mode changed", "resume after parking", "concurrent edit", "edit and sync failure", "two edits and sync failure", "retained conflict", "sync error"} {
		t.Run(scenario, func(t *testing.T) {
			etc, archive, _, password := manualUCIFixture(t, 3)
			manualUCIMust(t, backupManualUCI(etc, archive, password))
			dir := filepath.Join(etc, "config")
			path := filepath.Join(dir, "nikki")
			slot, _ := manualFactorySlots(etc, filepath.Dir(archive))
			held := filepath.Join(slot, "nikki")
			manualUCIMust(t, os.WriteFile(path, factory, 0600))
			manualUCIMust(t, os.Remove(filepath.Join(dir, "wellboard")))
			guard := func() error { return nil }
			retry := func() error { return returnManualUCI(etc, archive, password, guard) }
			foreign := []byte("synthetic user edit\n")
			switch scenario {
			case "mode changed":
				manualUCIMust(t, os.Chmod(path, 0644))
				if retry() == nil {
					t.Fatal("wrong mode accepted")
				}
				manualUCINotCreated(t, filepath.Join(dir, "wellboard"))
				manualUCINotCreated(t, slot)
				return
			case "resume after parking":
				if returnManualUCI(etc, archive, password, func() error {
					if _, e := os.Lstat(held); e == nil {
						return ErrSnapshot
					}
					return nil
				}) == nil {
					t.Fatal("ignored interruption")
				}
				manualUCINotCreated(t, path)
			case "concurrent edit", "edit and sync failure", "two edits and sync failure":
				newer := []byte("newer synthetic change\n")
				err := returnManualUCIWithSync(etc, archive, password, guard, func(d string) error {
					if d == etc {
						manualUCIMust(t, os.WriteFile(path, foreign, 0600))
					}
					if d == slot && scenario != "concurrent edit" {
						if scenario == "two edits and sync failure" {
							manualUCIMust(t, write104(path, newer))
						}
						return ErrSnapshot
					}
					return sync104(d)
				})
				if scenario != "concurrent edit" && !errors.Is(err, ErrSnapshotPublished) {
					t.Fatal("sync failure not reported")
				}
				if !errors.Is(err, ErrAPKConfigConflict) || !errors.Is(retry(), ErrAPKConfigConflict) {
					t.Fatal("lost concurrent edit")
				}
				want := foreign
				if scenario == "two edits and sync failure" {
					want = newer
					saved, e := os.ReadFile(held)
					if e != nil || string(saved) != string(foreign) {
						t.Fatal("earlier edit not retained")
					}
				} else {
					manualUCINotCreated(t, held)
				}
				got, e := os.ReadFile(path)
				if e != nil || string(got) != string(want) {
					t.Fatal("edit not preserved at original path")
				}
				manualUCINotCreated(t, filepath.Join(dir, "wellboard"))
				return
			case "retained conflict":
				manualUCIMust(t, os.Mkdir(slot, 0700))
				manualUCIMust(t, os.WriteFile(held, foreign, 0600))
				if retry() == nil || retry() == nil {
					t.Fatal("forgot conflict")
				}
				manualUCINotCreated(t, filepath.Join(dir, "wellboard"))
				return
			case "sync error":
				failSlotSync := func(d string) error {
					if d == slot {
						return ErrSnapshot
					}
					return sync104(d)
				}
				for attempt := 1; attempt <= 2; attempt++ {
					err := returnManualUCIWithSync(etc, archive, password, guard, failSlotSync)
					if !errors.Is(err, ErrSnapshotPublished) {
						t.Fatalf("attempt %d: unconfirmed move not reported: %v", attempt, err)
					}
					manualUCINotCreated(t, path)
					manualUCINotCreated(t, filepath.Join(dir, "wellboard"))
				}

			}
			manualUCIMust(t, retry())
			manualUCIMust(t, retry())
			for _, f := range manualUCIFiles[:3] {
				got, e := os.ReadFile(filepath.Join(dir, f.name))
				if e != nil || string(got) != f.data {
					t.Fatal("incomplete restore")
				}
			}
			got, e := os.ReadFile(held)
			if e != nil || string(got) != string(factory) {
				t.Fatal("missing displaced factory")
			}
		})
	}
}

const disabledTrialFixture = "\nconfig wellboard 'main'\n\toption enabled '0'\n\toption plan '/etc/wellboard/network.json'\n\toption baseline '/etc/wellboard/baseline.json'\n\nconfig core 'core'\n\toption enabled '1'\n\toption log_level 'warning'\n\toption nameserver '1.1.1.1'\n\toption respawn_delay '5'\n\toption respawn_retry '5'\n\n"

func TestParkTrialUCI(t *testing.T) {
	for _, mode := range []string{"normal", "missing", "edited", "active", "wrong-mode", "duplicate", "lost-guard", "no-slot", "symlink", "interrupted"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			key := filepath.Join(root, "keys")
			pin := store.Digest([]byte("trial"))
			slot := filepath.Join(key, "trial-"+pin)
			cfg := filepath.Join(root, "etc/config")
			live := filepath.Join(cfg, "wellboard")
			held := filepath.Join(slot, parkedClient104)
			for _, dir := range []string{key, cfg, slot} {
				manualUCIMust(t, os.MkdirAll(dir, 0700))
			}
			if mode != "missing" {
				manualUCIMust(t, os.WriteFile(live, []byte(disabledTrialFixture), 0644))
				manualUCIMust(t, os.Chmod(live, 0644))
			}
			switch mode {
			case "edited":
				manualUCIMust(t, os.WriteFile(live, []byte(disabledTrialFixture+"# edit"), 0644))
			case "active":
				manualUCIMust(t, os.WriteFile(live, []byte(strings.Replace(disabledTrialFixture, "enabled '0'", "enabled '1'", 1)), 0644))
			case "wrong-mode":
				manualUCIMust(t, os.Chmod(live, 0600))
			case "duplicate":
				manualUCIMust(t, os.WriteFile(held, []byte("foreign"), 0644))
			case "no-slot":
				manualUCIMust(t, os.Remove(slot))
			case "symlink":
				manualUCIMust(t, os.Symlink(live, held))
			}
			calls := 0
			stop := func() error {
				calls++
				if mode == "lost-guard" && calls == 2 || mode == "interrupted" && calls == 3 {
					return ErrSnapshot
				}
				return nil
			}
			before, _ := os.ReadFile(live)
			err := parkTrialUCI(root, key, pin, stop)
			if mode != "normal" && err == nil {
				t.Fatal("accepted conflict")
			}
			if mode != "normal" && mode != "interrupted" {
				after, _ := os.ReadFile(live)
				if string(after) != string(before) {
					t.Fatal("changed original")
				}
				return
			}
			if mode == "normal" {
				manualUCIMust(t, err)
			}
			manualUCINotCreated(t, live)
			manualUCIMust(t, parkTrialUCI(root, key, pin, stop))
			got, e := os.ReadFile(held)
			if e != nil || string(got) != disabledTrialFixture {
				t.Fatal("lost disabled UCI")
			}
		})
	}
}

func TestTrialUCIConcurrentEdit(t *testing.T) {
	for _, mode := range []string{"edit", "new-live", "replaced-slot"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			key := filepath.Join(root, "keys")
			pin := store.Digest([]byte("race"))
			slot := filepath.Join(key, "trial-"+pin)
			cfg := filepath.Join(root, "etc/config")
			live := filepath.Join(cfg, "wellboard")
			held := filepath.Join(slot, parkedClient104)
			for _, dir := range []string{key, cfg, slot} {
				manualUCIMust(t, os.MkdirAll(dir, 0700))
			}
			manualUCIMust(t, os.WriteFile(live, []byte(disabledTrialFixture), 0644))
			manualUCIMust(t, os.Chmod(live, 0644))
			ok := func() error { return nil }
			manualUCIMust(t, trialUCIPhase(root, key, pin, ok, true))
			manualUCINotCreated(t, held)
			check := func(path, want string) {
				t.Helper()
				data, e := os.ReadFile(path)
				if e != nil || string(data) != want {
					t.Fatal("wrong contents", path, e)
				}
			}
			check(live, disabledTrialFixture)
			calls := 0
			err := parkTrialUCI(root, key, pin, func() error {
				calls++
				if calls == 3 {
					if mode == "replaced-slot" {
						manualUCIMust(t, os.Rename(held, held+".old"))
					}
					manualUCIMust(t, os.WriteFile(held, []byte("edit"), 0644))
					if mode == "new-live" {
						manualUCIMust(t, os.WriteFile(live, []byte("new"), 0644))
					}
				}
				return nil
			})
			if !errors.Is(err, ErrAPKConfigConflict) {
				t.Fatal("missed race", err)
			}
			switch mode {
			case "edit":
				check(live, "edit")
				manualUCINotCreated(t, held)
			case "new-live":
				check(live, "new")
				check(held, "edit")
			case "replaced-slot":
				manualUCINotCreated(t, live)
				check(held, "edit")
				check(held+".old", disabledTrialFixture)
			}
			if trialUCIPhase(root, key, pin, ok, true) == nil {
				t.Fatal("conflicting retry accepted")
			}
		})
	}
}
