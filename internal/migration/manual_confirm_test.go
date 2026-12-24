package migration

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func manualConfirmFixture(t *testing.T, wrongPath string) (root, control, id, key string, j manualJournal) {
	t.Helper()
	home := t.TempDir()
	manualUCIMust(t, os.Chmod(home, 0700))
	var err error
	control, err = manualWorkspace(home, true)
	manualUCIMust(t, err)
	base := filepath.Dir(control)
	id = strings.Repeat("a", 32)
	key = filepath.Join(base, "wb-keys-"+id)
	slot, scratch := manualInstallDirs(control, id)
	root = filepath.Join(base, "live")
	j = manualJournal{
		Root: root, Backup: filepath.Join(base, "backup"), Kit: filepath.Join(base, "kit"),
		Archive: filepath.Join(base, "wb-archive-"+id), Receipt: filepath.Join(base, "wb-receipt-"+id),
		Slot: slot, Scratch: scratch,
		ProgramSHA: strings.Repeat("a", 64), ControllerSHA: strings.Repeat("b", 64), Pin: strings.Repeat("c", 64),
	}
	for name, path := range map[string]*string{"archive": &j.Archive, "receipt": &j.Receipt, "slot": &j.Slot, "scratch": &j.Scratch} {
		if name == wrongPath {
			*path = filepath.Join(base, "foreign-"+name)
		}
	}
	for _, dir := range []string{root, key, j.Backup, j.Kit, j.Archive, j.Receipt, j.Slot, j.Scratch} {
		manualUCIMust(t, os.Mkdir(dir, 0700))
	}
	manualUCIMust(t, os.WriteFile(filepath.Join(key, "uci.key"), []byte(strings.Repeat("d", 64)), 0600))
	j.Services = fixtureServicePlan(t, key)
	manualUCIMust(t, writeManualJournal(key, j))
	if wrongPath == "archive" {
		// Arming also checks the archive path; construct the marker directly for this case.
		marker, err := manualRecordIdentity(control, key)
		manualUCIMust(t, err)
		raw, err := json.Marshal(marker)
		manualUCIMust(t, err)
		manualUCIMust(t, os.WriteFile(filepath.Join(control, "checking.json"), raw, 0600))
		return
	}
	prepared := filepath.Join(control, "prepared")
	manualUCIMust(t, os.WriteFile(prepared, []byte(id), 0600))
	manualUCIMust(t, armManualJournal(control, key))
	manualUCIMust(t, os.Remove(prepared))
	for _, phase := range []manualStage{manualRestored, manualStarting, manualChecking} {
		manualUCIMust(t, advanceManualMarker(control, key, phase, sync104))
	}
	return
}

func TestConfirmRestoredManualRefuses(t *testing.T) {
	for _, kind := range []string{"other ID", "empty ID", "invalid ID", "active", "restored", "starting", "stopping", "resuming", "closed", "competing", "guard", "no probe", "archive", "receipt", "slot", "scratch"} {
		t.Run(kind, func(t *testing.T) {
			root, control, id, key, _ := manualConfirmFixture(t, kind)
			checking := filepath.Join(control, "checking.json")
			closed := manualClosedPath(control, key)
			path := checking
			checkCalled := false
			denied := errors.New("guard rejected operation")
			want := ErrSnapshot
			check := func() error {
				checkCalled = true
				return denied
			}
			observe := func(ManualServicePlan, func() error) error {
				t.Fatal("unexpected probe")
				return nil
			}
			switch kind {
			case "other ID":
				id = strings.Repeat("b", 32)
			case "empty ID":
				id = ""
			case "invalid ID":
				id = strings.Repeat("A", 32)
			case "active", "restored", "starting", "stopping", "resuming":
				path = filepath.Join(control, kind+".json")
				manualUCIMust(t, os.Rename(checking, path))
			case "closed":
				path = closed
				manualUCIMust(t, finishManualJournal(control, key))
			case "competing":
				b, err := os.ReadFile(checking)
				manualUCIMust(t, err)
				manualUCIMust(t, os.WriteFile(filepath.Join(control, "stopping.json"), b, 0600))
				check = func() error { return nil }
			case "guard":
				want = denied
			case "no probe":
				observe = nil
			}
			before, err := os.Lstat(path)
			manualUCIMust(t, err)
			if err := confirmRestoredManual(root, control, id, check, observe); !errors.Is(err, want) {
				t.Fatalf("got %v, want %v", err, want)
			}
			if checkCalled != (kind == "guard") {
				t.Fatal("unexpected guard call")
			}
			after, err := os.Lstat(path)
			manualUCIMust(t, err)
			if !os.SameFile(before, after) {
				t.Fatal("refusal replaced the marker")
			}
			for _, name := range []string{"checking.json", "active.json", "restored.json", "starting.json", "stopping.json", "resuming.json", filepath.Base(closed)} {
				p := filepath.Join(control, name)
				if kind == "competing" && name == "stopping.json" {
					if _, err := readManualMarker(control, name); err != nil {
						t.Fatal("competing marker lost")
					}
				} else if p != path {
					manualUCINotCreated(t, p)
				}
			}
		})
	}
}

func TestObserveRestoredManualBeforeClose(t *testing.T) {
	for _, kind := range []string{"probe failure", "marker replaced", "success"} {
		t.Run(kind, func(t *testing.T) {
			_, control, _, key, j := manualConfirmFixture(t, "")
			name := "checking.json"
			path := filepath.Join(control, name)
			file, err := os.Open(path)
			manualUCIMust(t, err)
			defer file.Close()
			info, err := file.Stat()
			manualUCIMust(t, err)
			marker, err := readManualMarker(control, name)
			manualUCIMust(t, err)
			guard := manualStartGuard(control, &name, marker, info, j.Slot, func() error { return nil })
			probeErr := errors.New("one path failed")
			var want error
			switch kind {
			case "probe failure":
				want = probeErr
			case "marker replaced":
				want = ErrSnapshot
			}
			observed, verified := false, false
			observe := func(plan ManualServicePlan, check func() error) error {
				observed = true
				if plan != j.Services {
					t.Fatal("wrong service plan")
				}
				manualUCIMust(t, check())
				manualUCINotCreated(t, manualClosedPath(control, key))
				switch kind {
				case "probe failure":
					return probeErr
				case "marker replaced":
					b, err := os.ReadFile(path)
					manualUCIMust(t, err)
					replacement := filepath.Join(control, "replacement")
					manualUCIMust(t, os.WriteFile(replacement, b, 0600))
					manualUCIMust(t, os.Rename(replacement, path))
					got, err := readManualMarker(control, name)
					if err != nil || got != marker {
						t.Fatal("replacement fixture must pass the content check")
					}
				}
				return nil
			}
			verify := func() error {
				if !observed {
					t.Fatal("verification before probe")
				}
				verified = true
				return guard()
			}
			if err := observeRestoredManual(control, key, j.Services, guard, verify, observe, true); !errors.Is(err, want) {
				t.Fatalf("got %v, want %v", err, want)
			}
			if !observed || verified != (want == nil) {
				t.Fatal("unexpected probe or final verification")
			}
			if want != nil {
				manualUCINotCreated(t, manualClosedPath(control, key))
				_, err := readManualMarker(control, name)
				manualUCIMust(t, err)
				return
			}
			manualUCINotCreated(t, path)
			closed, err := os.Lstat(manualClosedPath(control, key))
			manualUCIMust(t, err)
			if !os.SameFile(info, closed) {
				t.Fatal("closure did not rename the checked inode")
			}
		})
	}
}
