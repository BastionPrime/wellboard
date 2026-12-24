package migration

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/wellboard/wellboard/internal/store"
)

// The caller holds the installation, migration and procd locks throughout.
func StartRestoredManual(check, stopped func() error, start func(ManualServicePlan, func() error, func() error) error, observe func(ManualServicePlan, func() error) error) error {
	if os.Geteuid() != 0 || os.Getuid() != 0 || os.Getgid() != os.Getegid() {
		return ErrSnapshot
	}
	control, err := manualWorkspace("/root", false)
	if err != nil {
		return err
	}
	return startRestoredManual("/", control, check, stopped, start, observe, true)
}

func startRestoredManual(root, control string, check, stopped func() error, start func(ManualServicePlan, func() error, func() error) error, observe func(ManualServicePlan, func() error) error, confirm bool) error {
	if check == nil || stopped == nil || start == nil || observe == nil || check() != nil || !privateDir(control) {
		return ErrSnapshot
	}
	if _, err := os.Lstat(filepath.Join(control, "stopping.json")); err == nil {
		if err := cancelManualStop(root, control, check); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return ErrSnapshot
	}
	stage, name := manualStarting, "starting.json"
	if _, err := os.Lstat(filepath.Join(control, "checking.json")); err == nil {
		stage, name = manualChecking, "checking.json"
	} else if !errors.Is(err, os.ErrNotExist) {
		return ErrSnapshot
	} else if _, err := os.Lstat(filepath.Join(control, "resuming.json")); err == nil {
		name = "resuming.json"
	} else if !errors.Is(err, os.ErrNotExist) {
		return ErrSnapshot
	} else if _, err := os.Lstat(filepath.Join(control, "starting.json")); errors.Is(err, os.ErrNotExist) {
		keyDir, err := verifyRestoredManual(root, control, func() error {
			if err := check(); err != nil {
				return err
			}
			return stopped()
		})
		if err != nil {
			return err
		}
		if err := advanceManualMarker(control, keyDir, manualStarting, sync104); err != nil {
			return err
		}
	} else if err != nil {
		return ErrSnapshot
	}
	marker, err := readManualMarker(control, name)
	if err != nil {
		return err
	}
	keyDir := marker.KeyDir
	j, err := readManualJournal(keyDir)
	if err != nil || j.Root != root || !manualReceiptPath(root, control, j.Receipt, j.Backup, j.Archive, j.Scratch, j.Kit, j.Slot, keyDir) {
		return ErrSnapshot
	}
	guard := func() error {
		if err := check(); err != nil {
			return err
		}
		for _, path := range []string{filepath.Join(control, "stopping.json"), filepath.Join(control, "active.json"), filepath.Join(control, "restored.json"), filepath.Join(control, "starting.json"), filepath.Join(control, "resuming.json"), filepath.Join(control, "checking.json"), manualClosedPath(control, keyDir)} {
			if path == filepath.Join(control, name) {
				continue
			}
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				return ErrSnapshot
			}
		}
		if cur, err := readManualMarker(control, name); err != nil || cur != marker {
			return ErrSnapshot
		}
		if entries, err := os.ReadDir(j.Slot); err != nil || len(entries) != 0 {
			return ErrSnapshot
		}
		return nil
	}
	if err := guard(); err != nil {
		return err
	}
	resuming := name == "resuming.json"
	if resuming {
		if sync104(control) != nil {
			return ErrSnapshotPublished
		}
		if err := verifyStoppedOrigin(j, keyDir, guard, j.Services.Nikki); err != nil {
			return err
		}
	} else if err := advanceManualMarker(control, keyDir, stage, sync104); err != nil {
		return err
	}
	binding, err := manualReceiptBinding(j.Archive, keyDir, j.ProgramSHA, j.ControllerSHA)
	if err != nil {
		return err
	}
	if _, err := readManualReceipt(j.Receipt, j.Pin, binding); err != nil {
		return err
	}
	if err := checkManualKit(j.Kit, manualKit()); err != nil {
		return err
	}
	// Active services may legitimately rewrite runtime data. Recheck immutable files on every entry.
	verify := func() error {
		if err := guard(); err != nil {
			return err
		}
		state, err := readManualState(root)
		if err != nil {
			return err
		}
		raw, err := encodeManualReceipt(state, binding)
		if err != nil || store.Digest(raw) != j.Pin {
			return ErrAPKInventory
		}
		if _, err := inspectManualProgram(root, j.Backup, j.ProgramSHA, j.ControllerSHA); err != nil {
			return err
		}
		if report, err := runManualUCI(filepath.Join(root, "etc"), j.Archive, keyDir, false); err != nil || !report.RestoreVerified {
			return ErrSnapshot
		}
		return guard()
	}
	if err := verify(); err != nil {
		return err
	}
	verifyOff := func() error {
		if err := stopped(); err != nil {
			return err
		}
		report, err := checkManualPair(filepath.Join(root, "etc"), j.Archive, keyDir, false, resuming && j.Services.Nikki)
		if err != nil || !report.RestoreVerified {
			return ErrSnapshot
		}
		if err := stopped(); err != nil {
			return err
		}
		return verify()
	}
	if stage == manualStarting {
		if err := start(j.Services, guard, verifyOff); err != nil {
			return err
		}
		if err := guard(); err != nil {
			return err
		}
		if err := advanceManualStartPath(control, keyDir, manualChecking, sync104, resuming); err != nil {
			return err
		}
		name = "checking.json"
	}
	if err := verify(); err != nil {
		return err
	}
	if err := observe(j.Services, guard); err != nil {
		return err
	}
	if err := guard(); err != nil {
		return err
	}
	if !confirm {
		return nil
	}
	if err := verify(); err != nil {
		return err
	}
	return finishManualJournal(control, keyDir)
}
