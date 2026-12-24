package migration

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func manualActiveFixture(t *testing.T) (control, first, second string) {
	t.Helper()
	home := t.TempDir()
	manualUCIMust(t, os.Chmod(home, 0750))
	var err error
	control, err = manualWorkspace(home, true)
	manualUCIMust(t, err)
	parent := filepath.Dir(control)
	private := func(name string) string {
		t.Helper()
		path := filepath.Join(parent, name)
		manualUCIMust(t, os.Mkdir(path, 0700))
		return path
	}

	makeJournal := func(suffix, id, key string) string {
		t.Helper()
		keyDir := private("wb-keys-" + id)
		manualUCIMust(t, os.WriteFile(filepath.Join(keyDir, "uci.key"), []byte(strings.Repeat(key, 64)), 0600))
		manualUCIMust(t, writeManualJournal(keyDir, manualJournal{Services: fixtureServicePlan(t, keyDir),
			Root: private("live-" + suffix), Backup: private("backup-" + suffix), Slot: private("slot-" + suffix),
			Archive: private("wb-archive-" + id), Scratch: private("scratch-" + suffix), Kit: private("kit-" + suffix),
			Receipt: private("receipt-" + suffix), ProgramSHA: strings.Repeat("a", 64),
			ControllerSHA: strings.Repeat("b", 64), Pin: strings.Repeat("c", 64),
		}))
		return keyDir
	}
	firstID, secondID := strings.Repeat("a", 32), strings.Repeat("b", 32)
	first = makeJournal("first", firstID, "d")
	second = makeJournal("second", secondID, "e")
	manualUCIMust(t, os.WriteFile(filepath.Join(control, "prepared"), []byte(firstID), 0600))
	return control, first, second
}

func TestManualActiveJournal(t *testing.T) {
	control, first, second := manualActiveFixture(t)
	active := filepath.Join(control, "active.json")
	check := func(want string) {
		t.Helper()
		got, err := activeManualJournal(control)
		if want == "" {
			if err == nil || got != "" {
				t.Fatal("resolved a journal when none should be active")
			}
		} else if err != nil || got != want {
			t.Fatal("did not resolve the expected key directory")
		}
	}
	check("")
	manualUCIMust(t, armManualJournal(control, first))
	check(first)
	st, err := os.Lstat(active)
	manualUCIMust(t, err)
	if !st.Mode().IsRegular() || st.Mode().Perm() != 0600 {
		t.Fatal("expected a regular private active record")
	}
	manualUCIMust(t, armManualJournal(control, first))
	if armManualJournal(control, second) == nil || finishManualJournal(control, second) == nil {
		t.Fatal("a different journal could replace or finish the active one")
	}
	check(first)
	prepared := filepath.Join(control, "prepared")
	manualUCIMust(t, os.Remove(prepared))
	check(first)
	manualUCIMust(t, os.WriteFile(prepared, []byte(strings.Repeat("b", 32)), 0600))
	check(first)
	old, err := os.ReadFile(active)
	manualUCIMust(t, err)
	if finishManualJournal(control, first) == nil {
		t.Fatal("finished before file restore")
	}
	manualUCIMust(t, advanceManualMarker(control, first, manualRestored, sync104))
	check("")
	if armManualJournal(control, second) == nil {
		t.Fatal("replaced pending service recovery")
	}
	if finishManualJournal(control, first) == nil {
		t.Fatal("finished before service start was recorded")
	}
	manualUCIMust(t, advanceManualMarker(control, first, manualStarting, sync104))
	check("")
	if armManualJournal(control, first) == nil || armManualJournal(control, second) == nil {
		t.Fatal("armed a journal while service start was pending")
	}
	if finishManualJournal(control, first) == nil {
		t.Fatal("finished before service checking was recorded")
	}
	manualUCIMust(t, advanceManualMarker(control, first, manualChecking, sync104))
	check("")
	if armManualJournal(control, first) == nil || armManualJournal(control, second) == nil {
		t.Fatal("armed a journal while service checking was pending")
	}
	manualUCIMust(t, finishManualJournal(control, first))
	check("")
	manualUCIMust(t, os.WriteFile(prepared, []byte(strings.Repeat("a", 32)), 0600))
	if armManualJournal(control, first) == nil {
		t.Fatal("rearmed a finished journal")
	}
	check("")
	manualUCINotCreated(t, active)
	manualUCIMust(t, os.WriteFile(active, old, 0600))
	check("")
	manualUCIMust(t, os.Remove(active))
	manualUCIMust(t, os.WriteFile(prepared, []byte(strings.Repeat("b", 32)), 0600))
	manualUCIMust(t, armManualJournal(control, second))
	check(second)
}

func TestManualActiveJournalRequiresPrepared(t *testing.T) {
	for _, scenario := range []string{"missing", "mismatched ID"} {
		t.Run(scenario, func(t *testing.T) {
			control, first, _ := manualActiveFixture(t)
			prepared := filepath.Join(control, "prepared")
			if scenario == "missing" {
				manualUCIMust(t, os.Remove(prepared))
			} else {
				manualUCIMust(t, os.WriteFile(prepared, []byte(strings.Repeat("b", 32)), 0600))
			}
			if armManualJournal(control, first) == nil {
				t.Fatal("armed journal without its prepared marker")
			}
			manualUCINotCreated(t, filepath.Join(control, "active.json"))
		})
	}
}

func TestManualActiveJournalRejectsUnsafeState(t *testing.T) {
	for _, scenario := range []string{"damaged journal", "public active record", "public control", "public journal", "active symlink"} {
		t.Run(scenario, func(t *testing.T) {
			control, first, _ := manualActiveFixture(t)
			manualUCIMust(t, armManualJournal(control, first))
			active := filepath.Join(control, "active.json")
			journal := filepath.Join(first, "journal.wbk")
			switch scenario {
			case "damaged journal":
				data, err := os.ReadFile(journal)
				manualUCIMust(t, err)
				if len(data) == 0 {
					t.Fatal("empty journal fixture")
				}
				data[len(data)-1] ^= 1
				manualUCIMust(t, os.WriteFile(journal, data, 0600))
			case "public active record":
				manualUCIMust(t, os.Chmod(active, 0644))
			case "public control":
				manualUCIMust(t, os.Chmod(control, 0755))
			case "public journal":
				manualUCIMust(t, os.Chmod(journal, 0644))
			case "active symlink":
				manualUCIMust(t, os.Rename(active, active+".fixture"))
				manualUCIMust(t, os.Symlink("active.json.fixture", active))
			}
			if got, err := activeManualJournal(control); err == nil || got != "" {
				t.Fatal("resolved a journal from unsafe state")
			}
		})
	}
}

func TestManualActiveSyncRetry(t *testing.T) {
	control, first, second := manualActiveFixture(t)
	manualUCIMust(t, armManualJournal(control, first))
	for _, phase := range []struct {
		stage        manualStage
		source, dest string
	}{
		{manualRestored, "active.json", filepath.Join(control, "restored.json")},
		{manualStarting, "restored.json", filepath.Join(control, "starting.json")},
		{manualChecking, "starting.json", filepath.Join(control, "checking.json")},
		{manualClosed, "checking.json", manualClosedPath(control, first)},
	} {
		dest := phase.dest
		refuse := func(dir string) error {
			if dir != control {
				t.Fatal("wrong sync target")
			}
			return os.ErrPermission
		}
		if !errors.Is(advanceManualMarker(control, first, phase.stage, refuse), ErrSnapshotPublished) {
			t.Fatal("lost sync failure")
		}
		manualUCINotCreated(t, filepath.Join(control, phase.source))
		st, e := os.Lstat(dest)
		manualUCIMust(t, e)
		if _, e := activeManualJournal(control); e == nil {
			t.Fatal("active after rename")
		}
		if advanceManualMarker(control, second, phase.stage, sync104) == nil {
			t.Fatal("retried different journal")
		}
		calls := 0
		manualUCIMust(t, advanceManualMarker(control, first, phase.stage, func(dir string) error { calls++; return sync104(dir) }))
		after, e := os.Lstat(dest)
		manualUCIMust(t, e)
		if calls != 1 || !os.SameFile(st, after) {
			t.Fatal("retry replaced record or missed sync")
		}
	}
}

func TestManualActiveStageConflict(t *testing.T) {
	for _, tc := range []struct {
		name            string
		replay, current string
		stage           manualStage
	}{
		{"active and restored", "active.json", "restored.json", manualStarting},
		{"replayed active before close", "active.json", "checking.json", manualClosed},
		{"restored and starting", "restored.json", "starting.json", manualChecking},
		{"starting and checking", "starting.json", "checking.json", manualClosed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			control, first, second := manualActiveFixture(t)
			replay := filepath.Join(control, tc.replay)
			current := filepath.Join(control, tc.current)
			manualUCIMust(t, armManualJournal(control, first))
			var old []byte
			for _, phase := range []struct {
				stage        manualStage
				source, dest string
			}{
				{manualRestored, "active.json", "restored.json"},
				{manualStarting, "restored.json", "starting.json"},
				{manualChecking, "starting.json", "checking.json"},
			} {
				if tc.replay == phase.source {
					var err error
					old, err = os.ReadFile(replay)
					manualUCIMust(t, err)
				}
				manualUCIMust(t, advanceManualMarker(control, first, phase.stage, sync104))
				if tc.current == phase.dest {
					break
				}
			}
			if len(old) == 0 {
				t.Fatal("missing replay fixture")
			}
			manualUCINotCreated(t, replay)
			manualUCIMust(t, os.WriteFile(replay, old, 0600))
			if got, err := activeManualJournal(control); err == nil || got != "" {
				t.Fatal("resolved a journal from conflicting stages")
			}
			if armManualJournal(control, first) == nil || armManualJournal(control, second) == nil {
				t.Fatal("armed a journal with conflicting stages")
			}
			if advanceManualMarker(control, first, tc.stage, sync104) == nil {
				t.Fatal("advanced a journal with conflicting stages")
			}
			for _, path := range []string{replay, current} {
				_, err := os.Lstat(path)
				manualUCIMust(t, err)
			}
			manualUCIMust(t, os.Remove(replay))
			manualUCIMust(t, advanceManualMarker(control, first, tc.stage, sync104))
		})
	}
}

func armManualJournal(control, keyDir string) error {
	return publishManualMarker(control, keyDir, "active.json", func() error { return nil })
}
