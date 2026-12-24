package migration

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWatchResumeToCheckingRefuses(t *testing.T) {
	for _, kind := range []string{"nil watch", "unarmed", "invalid ID", "other ID", "wrong key", "wrong journal", "active", "checking", "competing", "closed", "nil observe", "replaced inode"} {
		t.Run(kind, func(t *testing.T) {
			root, control, id, key, _ := manualConfirmFixture(t, "")
			marker, err := readManualMarker(control, "checking.json")
			manualUCIMust(t, err)
			w := &ManualStopWatch{pinned: marker, observedStopping: true}
			name := "starting.json"
			if kind == "checking" {
				name = "checking.json"
			} else if kind == "active" {
				name = "active.json"
			} else if kind == "closed" {
				name = filepath.Base(manualClosedPath(control, key))
			}
			path := filepath.Join(control, name)
			if name != "checking.json" {
				manualUCIMust(t, os.Rename(filepath.Join(control, "checking.json"), path))
			}
			before, err := os.Lstat(path)
			manualUCIMust(t, err)
			checkCalled := false
			check := func() error {
				checkCalled = true
				if kind != "replaced inode" {
					t.Fatal("unexpected guard call")
				}
				data, err := os.ReadFile(path)
				manualUCIMust(t, err)
				replacement := filepath.Join(control, "replacement")
				manualUCIMust(t, os.WriteFile(replacement, data, 0600))
				manualUCIMust(t, os.Rename(replacement, path))
				return nil
			}
			stopped := func() error { t.Fatal("unexpected stopped check"); return nil }
			start := func(ManualServicePlan, func() error, func() error) error { t.Fatal("unexpected start"); return nil }
			observe := func(ManualServicePlan, func() error) error { t.Fatal("unexpected observation"); return nil }
			switch kind {
			case "nil watch":
				w = nil
			case "unarmed":
				w = new(ManualStopWatch)
			case "invalid ID":
				id = "../foreign"
			case "other ID":
				id = strings.Repeat("b", 32)
			case "wrong key":
				w.pinned.KeyDir = filepath.Join(filepath.Dir(control), "wb-keys-"+strings.Repeat("b", 32))
			case "wrong journal":
				w.pinned.Journal = strings.Repeat("e", 64)
			case "competing":
				data, err := os.ReadFile(path)
				manualUCIMust(t, err)
				manualUCIMust(t, os.WriteFile(filepath.Join(control, "active.json"), data, 0600))
			case "nil observe":
				observe = nil
			}
			if err := w.resumeToChecking(root, control, id, check, stopped, start, observe); !errors.Is(err, ErrSnapshot) {
				t.Fatalf("got %v, want ErrSnapshot", err)
			}
			if checkCalled != (kind == "replaced inode") {
				t.Fatal("unexpected guard invocation")
			}
			after, err := os.Lstat(path)
			manualUCIMust(t, err)
			if os.SameFile(before, after) == (kind == "replaced inode") {
				t.Fatal("unexpected marker identity")
			}
			if kind != "closed" {
				manualUCINotCreated(t, manualClosedPath(control, key))
			}
			if kind != "checking" {
				manualUCINotCreated(t, filepath.Join(control, "checking.json"))
			}
			if kind == "unarmed" && w.Armed() {
				t.Fatal("unarmed watcher acquired a pin")
			}
		})
	}
}

func TestWatchResumeToCheckingPredecessors(t *testing.T) {
	for _, name := range []string{"stopping.json", "resuming.json", "restored.json", "starting.json"} {
		t.Run(name, func(t *testing.T) {
			root, control, id, key, _ := manualConfirmFixture(t, "")
			marker, err := readManualMarker(control, "checking.json")
			manualUCIMust(t, err)
			w := &ManualStopWatch{pinned: marker, observedStopping: true}
			path := filepath.Join(control, name)
			manualUCIMust(t, os.Rename(filepath.Join(control, "checking.json"), path))
			called := false
			check := func() error { called = true; return ErrSnapshot }
			stopped := func() error { t.Fatal("unexpected stopped check"); return nil }
			start := func(ManualServicePlan, func() error, func() error) error { t.Fatal("unexpected start"); return nil }
			observe := func(ManualServicePlan, func() error) error { t.Fatal("unexpected observation"); return nil }
			if err := w.resumeToChecking(root, control, id, check, stopped, start, observe); !errors.Is(err, ErrSnapshot) || !called {
				t.Fatalf("predecessor did not reach caller guard: %v", err)
			}
			got, err := readManualMarker(control, name)
			manualUCIMust(t, err)
			if got != marker || w.pinned != marker {
				t.Fatal("pin changed")
			}
			manualUCINotCreated(t, filepath.Join(control, "checking.json"))
			manualUCINotCreated(t, manualClosedPath(control, key))
		})
	}
}

func TestWatchResumeObserveChecking(t *testing.T) {
	for _, kind := range []string{"wrong pin", "wrong phase", "observe failure", "marker replaced", "journal changed", "guard failure", "success"} {
		t.Run(kind, func(t *testing.T) {
			_, control, _, key, j := manualConfirmFixture(t, "")
			marker, err := readManualMarker(control, "checking.json")
			manualUCIMust(t, err)
			pinned := marker
			name := "checking.json"
			if kind == "wrong phase" {
				name = "starting.json"
				manualUCIMust(t, os.Rename(filepath.Join(control, "checking.json"), filepath.Join(control, name)))
			}
			path := filepath.Join(control, name)
			file, err := os.Open(path)
			manualUCIMust(t, err)
			defer file.Close()
			info, err := file.Stat()
			manualUCIMust(t, err)
			probeErr := errors.New("observation failed")
			guardErr := errors.New("guard failed")
			observed := false
			guard := manualStartGuard(control, &name, marker, info, j.Slot, func() error {
				if kind == "guard failure" && observed {
					return guardErr
				}
				return nil
			})
			var want error
			switch kind {
			case "wrong pin":
				pinned.Journal = strings.Repeat("e", 64)
				want = ErrSnapshot
			case "wrong phase", "marker replaced", "journal changed":
				want = ErrSnapshot
			case "observe failure":
				want = probeErr
			case "guard failure":
				want = guardErr
			}
			observe := func(plan ManualServicePlan, check func() error) error {
				if plan != j.Services || name != "checking.json" {
					t.Fatal("unexpected service plan or phase")
				}
				manualUCIMust(t, check())
				observed = true
				manualUCINotCreated(t, manualClosedPath(control, key))
				switch kind {
				case "observe failure":
					return probeErr
				case "marker replaced":
					data, err := os.ReadFile(path)
					manualUCIMust(t, err)
					replacement := filepath.Join(control, "replacement")
					manualUCIMust(t, os.WriteFile(replacement, data, 0600))
					manualUCIMust(t, os.Rename(replacement, path))
					got, err := readManualMarker(control, name)
					if err != nil || got != marker {
						t.Fatal("replacement must pass content check")
					}
				case "journal changed":
					manualUCIMust(t, os.Remove(filepath.Join(key, "journal.wbk")))
					manualUCIMust(t, writeManualJournal(key, j))
				}
				return nil
			}
			// Use the same non-confirming observation path as startRestoredManual.
			err = observeRestoredManual(control, key, j.Services, guard, func() error {
				t.Fatal("unexpected closing verification")
				return nil
			}, func(plan ManualServicePlan, authorized func() error) error {
				return observeWatchChecking(control, pinned, plan, authorized, observe)
			}, false)
			if !errors.Is(err, want) {
				t.Fatalf("got %v, want %v", err, want)
			}
			if observed != (kind != "wrong pin" && kind != "wrong phase") {
				t.Fatal("unexpected observation invocation")
			}
			manualUCINotCreated(t, manualClosedPath(control, key))
			if kind == "success" {
				got, err := readManualMarker(control, "checking.json")
				manualUCIMust(t, err)
				after, err := os.Lstat(path)
				manualUCIMust(t, err)
				if got != pinned || !os.SameFile(info, after) {
					t.Fatal("checked marker changed")
				}
				manualUCIMust(t, guard())
			}
		})
	}
}
