package migration

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestManualStopping(t *testing.T) {
	for _, tc := range []struct {
		name               string
		abort, syncFailure bool
	}{
		{"activate", false, false}, {"abort", true, false}, {"activate sync failure", false, true}, {"abort sync failure", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			control, first, second := manualActiveFixture(t)
			ok := func() error { return nil }
			refusal := errors.New("synthetic verification refusal")
			reject := func(err error) {
				t.Helper()
				if err == nil {
					t.Fatal("unsafe marker operation accepted")
				}
			}
			check := func(want string) {
				t.Helper()
				for _, name := range []string{"stopping.json", "active.json", "restored.json", "starting.json", "resuming.json", "checking.json"} {
					path := filepath.Join(control, name)
					if name != want {
						manualUCINotCreated(t, path)
						continue
					}
					got, err := readManualMarker(control, name)
					if err != nil || got.KeyDir != first {
						t.Fatal("incorrect current marker")
					}
				}
				manualUCINotCreated(t, manualClosedPath(control, first))
				manualUCINotCreated(t, manualClosedPath(control, second))
			}
			reject(publishManualMarker(control, first, "starting.json", ok))
			reject(publishManualMarker(control, first, "../foreign", ok))
			manualUCINotCreated(t, filepath.Join(filepath.Dir(control), "foreign"))
			reject(publishManualMarker(control, second, "stopping.json", ok))
			reject(publishManualMarker(control, first, "stopping.json", func() error { return refusal }))
			check("")
			verified := 0
			manualUCIMust(t, publishManualMarker(control, first, "stopping.json", func() error { verified++; return nil }))
			if verified == 0 {
				t.Fatal("publication skipped verification")
			}
			check("stopping.json")
			reject(armManualJournal(control, first))
			reject(armManualJournal(control, second))
			reject(publishManualMarker(control, first, "active.json", ok))
			reject(advanceManualMarker(control, first, manualRestored, sync104))
			reject(advanceStoppingManual(control, second, tc.abort, ok, sync104))
			reject(advanceStoppingManual(control, first, tc.abort, func() error { return refusal }, sync104))
			check("stopping.json")
			// A replayed marker must not permit either transition.
			data, err := os.ReadFile(filepath.Join(control, "stopping.json"))
			manualUCIMust(t, err)
			conflict := filepath.Join(control, "active.json")
			manualUCIMust(t, os.WriteFile(conflict, data, 0600))
			reject(advanceStoppingManual(control, first, tc.abort, ok, sync104))
			for _, name := range []string{"stopping.json", "active.json"} {
				got, err := os.ReadFile(filepath.Join(control, name))
				if err != nil || string(got) != string(data) {
					t.Fatal("conflicting marker changed")
				}
			}
			manualUCIMust(t, os.Remove(conflict))
			check("stopping.json")
			syncDir := sync104
			if tc.syncFailure {
				syncDir = func(dir string) error {
					if dir != control {
						t.Fatal("wrong sync directory")
					}
					return os.ErrPermission
				}
			}
			verified = 0
			err = advanceStoppingManual(control, first, tc.abort, func() error { verified++; return nil }, syncDir)
			if verified == 0 {
				t.Fatal("transition skipped verification")
			}
			if tc.syncFailure {
				if !errors.Is(err, ErrSnapshotPublished) {
					t.Fatal("missing published sync failure")
				}
			} else {
				manualUCIMust(t, err)
			}
			target := "active.json"
			if tc.abort {
				target = "resuming.json"
			}
			check(target)
			if tc.abort {
				reject(advanceManualMarker(control, first, manualChecking, sync104))
				reject(advanceManualMarker(control, first, manualStarting, sync104))
				reject(armManualJournal(control, first))
				check(target)
			}
			reject(advanceStoppingManual(control, first, tc.abort, ok, sync104))
			check(target)
		})
	}
}

func TestManualStoppingRejectsCompetingActive(t *testing.T) {
	control, first, _ := manualActiveFixture(t)
	ok := func() error { return nil }
	manualUCIMust(t, publishManualMarker(control, first, "active.json", ok))
	if publishManualMarker(control, first, "stopping.json", ok) == nil {
		t.Fatal("published stopping over an active transaction")
	}
	manualUCINotCreated(t, filepath.Join(control, "stopping.json"))
	if got, err := activeManualJournal(control); err != nil || got != first {
		t.Fatal("active transaction changed")
	}
}

func TestManualStopWatchBinding(t *testing.T) {
	control, key, other := manualActiveFixture(t)
	first, err := manualRecordIdentity(control, key)
	manualUCIMust(t, err)
	second, err := manualRecordIdentity(control, other)
	manualUCIMust(t, err)
	var watch ManualStopWatch
	manualUCIMust(t, watch.bind(first))
	if watch.bind(second) == nil {
		t.Fatal("accepted replacement key")
	}
	second.KeyDir = key
	if watch.bind(second) == nil {
		t.Fatal("accepted changed journal under same key")
	}
	manualUCIMust(t, watch.bind(first))
}

func TestWatchStageTransition(t *testing.T) {
	control, key, other := manualActiveFixture(t)
	id, err := manualBackupID(control)
	manualUCIMust(t, err)
	j, err := readManualJournal(key)
	manualUCIMust(t, err)
	w := new(ManualStopWatch)
	verify := func(stage string) {
		t.Helper()
		got, err := w.watchStage(j.Root, control, id)
		if stage == "" {
			if err == nil {
				t.Fatal("accepted ambiguous or terminal stage")
			}
		} else if err != nil || got != stage {
			t.Fatalf("want %s, got %s: %v", stage, got, err)
		}
	}
	verify("")
	manualUCIMust(t, watchCanRegister(control, key))
	manualUCIMust(t, armManualJournal(control, key))
	verify("active.json")
	if w.observeStage(control, id) == nil || w.active || w.observedStopping {
		t.Fatal("late binding authorized a running trial")
	}

	if watchCanRegister(control, key) == nil {
		t.Fatal("registered over an existing transaction")
	}
	if _, err := w.watchStage(j.Root, control, filepath.Base(other)[len("wb-keys-"):]); err == nil {
		t.Fatal("accepted different ID")
	}
	if _, err := w.watchStage(control, control, id); err == nil {
		t.Fatal("accepted wrong root")
	}
	manualUCIMust(t, os.WriteFile(filepath.Join(control, "starting.json"), []byte("{}"), 0600))
	verify("")
	manualUCIMust(t, os.Remove(filepath.Join(control, "starting.json")))
	manualUCIMust(t, advanceManualMarker(control, key, manualRestored, sync104))
	verify("restored.json")
	manualUCIMust(t, advanceManualMarker(control, key, manualStarting, sync104))
	verify("starting.json")
	manualUCIMust(t, advanceManualMarker(control, key, manualChecking, sync104))
	verify("")
	manualUCIMust(t, finishManualJournal(control, key))
	verify("")
}

func TestManualStopWatchObserveStage(t *testing.T) {
	control, key, other := manualActiveFixture(t)
	id, err := manualBackupID(control)
	manualUCIMust(t, err)
	wrongID := filepath.Base(other)[len("wb-keys-"):]
	ok := func() error { return nil }
	stopping := filepath.Join(control, "stopping.json")
	active := filepath.Join(control, "active.json")
	var w ManualStopWatch
	manualUCIMust(t, w.observeStage(control, id))
	if w.Armed() {
		t.Fatal("watch armed before stopping publication")
	}
	if w.observeStage(control, wrongID) == nil || w.Armed() {
		t.Fatal("watch accepted another prepared ID")
	}
	manualUCIMust(t, publishManualMarker(control, key, "stopping.json", ok))
	record, err := readManualMarker(control, "stopping.json")
	manualUCIMust(t, err)
	manualUCIMust(t, w.observeStage(control, id))
	if !w.Armed() || w.pinned != record || record.KeyDir != key {
		t.Fatal("watch did not pin the stopping journal")
	}
	manualUCIMust(t, w.observeStage(control, id))
	if w.observeStage(control, wrongID) == nil || w.pinned != record {
		t.Fatal("watch accepted another ID during stopping")
	}
	data, err := os.ReadFile(stopping)
	manualUCIMust(t, err)
	manualUCIMust(t, os.WriteFile(active, data, 0600))
	if w.observeStage(control, id) == nil {
		t.Fatal("watch accepted competing stopping and active markers")
	}
	manualUCIMust(t, os.Remove(active))
	manualUCIMust(t, advanceStoppingManual(control, key, false, ok, sync104))
	manualUCIMust(t, w.observeStage(control, id))
	manualUCIMust(t, w.observeStage(control, id))
	if !w.Armed() || w.pinned != record {
		t.Fatal("watch lost the pinned journal after activation")
	}
	var late ManualStopWatch
	if late.observeStage(control, id) == nil || late.Armed() {
		t.Fatal("new watch accepted an already active transaction")
	}
	if w.observeStage(control, wrongID) == nil {
		t.Fatal("watch accepted another ID after activation")
	}
	if w.verifyRunningTrial("/", control, id, nil) == nil {
		t.Fatal("authorized unrelated root")
	}
	if late.verifyRunningTrial("/", control, id, nil) == nil {
		t.Fatal("authorized late watch")
	}
	manualUCIMust(t, os.Rename(active, stopping))
	if w.observeStage(control, id) == nil {
		t.Fatal("watch accepted regression from active to stopping")
	}
}
