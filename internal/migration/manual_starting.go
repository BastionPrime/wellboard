package migration

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/wellboard/wellboard/internal/store"
	"golang.org/x/sys/unix"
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

// The watcher holds the installation, migration and procd locks throughout.
// Resume the pinned journal to checking; only a separate confirmation may close it.
func (w *ManualStopWatch) ResumeToChecking(id string, check, stopped func() error, start func(ManualServicePlan, func() error, func() error) error, observe func(ManualServicePlan, func() error) error) error {
	if os.Geteuid() != 0 || os.Getuid() != 0 || os.Getgid() != os.Getegid() || !w.Armed() || !validManualBackupID(id) {
		return ErrSnapshot
	}
	if _, _, err := manualBuildPins(); err != nil {
		return err
	}
	control, err := manualWorkspace("/root", false)
	if err != nil {
		return err
	}
	return w.resumeToChecking("/", control, id, check, stopped, start, observe)
}

func (w *ManualStopWatch) resumeToChecking(root, control, id string, check, stopped func() error, start func(ManualServicePlan, func() error, func() error) error, observe func(ManualServicePlan, func() error) error) error {
	if !w.Armed() || !validManualBackupID(id) || check == nil || stopped == nil || start == nil || observe == nil {
		return ErrSnapshot
	}
	pinned := w.pinned
	next := *w
	stage, err := next.watchStage(root, control, id)
	if err != nil {
		return err
	}
	switch stage {
	case "stopping.json", "resuming.json", "restored.json", "starting.json":
	default:
		return ErrSnapshot
	}
	file, err := os.OpenFile(filepath.Join(control, stage), os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return ErrSnapshot
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Mode() != 0600 {
		return ErrSnapshot
	}
	j, err := readManualJournal(pinned.KeyDir)
	if err != nil {
		return err
	}
	// The same pinned marker must survive each rename, including the final
	// transition to checking which watchStage deliberately rejects on entry.
	guard := func() error {
		if w.pinned != pinned {
			return ErrSnapshot
		}
		for _, name := range []string{"stopping.json", "resuming.json", "restored.json", "starting.json", "checking.json"} {
			if current, err := os.Lstat(filepath.Join(control, name)); err == nil && os.SameFile(info, current) {
				return manualStartGuard(control, &name, pinned, info, j.Slot, check)()
			}
		}
		return ErrSnapshot
	}
	return startRestoredManual(root, control, guard, stopped, start, func(plan ManualServicePlan, authorized func() error) error {
		return observeWatchChecking(control, pinned, plan, authorized, observe)
	}, false)
}

func observeWatchChecking(control string, pinned manualActive, services ManualServicePlan, guard func() error, observe func(ManualServicePlan, func() error) error) error {
	checking := func() error {
		if err := guard(); err != nil {
			return err
		}
		if rec, err := readManualMarker(control, "checking.json"); err != nil || rec != pinned {
			return ErrSnapshot
		}
		return nil
	}
	if err := checking(); err != nil {
		return err
	}
	if err := observe(services, checking); err != nil {
		return err
	}
	return checking()
}

// The caller holds the installation, migration and procd locks throughout.
// Observe must verify both network paths before returning success.
func ConfirmRestoredManual(expectedID string, check func() error, observe func(ManualServicePlan, func() error) error) error {
	if os.Geteuid() != 0 || os.Getuid() != 0 || os.Getgid() != os.Getegid() {
		return ErrSnapshot
	}
	control, err := manualWorkspace("/root", false)
	if err != nil {
		return err
	}
	return confirmRestoredManual("/", control, expectedID, check, observe)
}

func confirmRestoredManual(root, control, expectedID string, check func() error, observe func(ManualServicePlan, func() error) error) error {
	if !validManualBackupID(expectedID) || check == nil || observe == nil || !privateDir(control) {
		return ErrSnapshot
	}
	return completeRestoredManual(root, control, "checking.json", expectedID, check, nil, nil, observe, true)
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
	name := "starting.json"
	if _, err := os.Lstat(filepath.Join(control, "checking.json")); err == nil {
		name = "checking.json"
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
	return completeRestoredManual(root, control, name, "", check, stopped, start, observe, confirm)
}

func completeRestoredManual(root, control, name, expectedID string, check, stopped func() error, start func(ManualServicePlan, func() error, func() error) error, observe func(ManualServicePlan, func() error) error, confirm bool) error {
	// Keep the inode pinned throughout, including across our own starting -> checking rename.
	file, err := os.OpenFile(filepath.Join(control, name), os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return ErrSnapshot
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Mode() != 0600 {
		return ErrSnapshot
	}
	marker, err := readManualMarker(control, name)
	if err != nil {
		return err
	}
	keyDir := marker.KeyDir
	base := filepath.Dir(control)
	checkingOnly := expectedID != ""
	if checkingOnly && (name != "checking.json" || keyDir != filepath.Join(base, "wb-keys-"+expectedID)) {
		return ErrSnapshot
	}
	j, err := readManualJournal(keyDir)
	if err != nil || j.Root != root || !manualReceiptPath(root, control, j.Receipt, j.Backup, j.Archive, j.Scratch, j.Kit, j.Slot, keyDir) {
		return ErrSnapshot
	}
	if checkingOnly {
		slot, scratch := manualInstallDirs(control, expectedID)
		if j.Archive != filepath.Join(base, "wb-archive-"+expectedID) || j.Receipt != filepath.Join(base, "wb-receipt-"+expectedID) || j.Slot != slot || j.Scratch != scratch {
			return ErrSnapshot
		}
	}
	guard := manualStartGuard(control, &name, marker, info, j.Slot, check)
	if err := guard(); err != nil {
		return err
	}
	stage := manualStarting
	if name == "checking.json" {
		stage = manualChecking
	}
	resuming := name == "resuming.json"
	if checkingOnly || resuming {
		if sync104(control) != nil {
			return ErrSnapshotPublished
		}
		if resuming {
			if err := verifyStoppedOrigin(j, keyDir, guard, true); err != nil {
				return err
			}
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
		if err := j.checkNikkiPage(); err != nil {
			return err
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
	if stage == manualStarting {
		verifyOff := func() error {
			if err := stopped(); err != nil {
				return err
			}
			rules, err := restartPairRules(j, keyDir, resuming)
			if err != nil {
				return err
			}
			report, err := checkManualPairWith(filepath.Join(root, "etc"), j.Archive, keyDir, false, rules)
			if err != nil || !report.RestoreVerified {
				return ErrSnapshot
			}
			if err := stopped(); err != nil {
				return err
			}
			return verify()
		}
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
	return observeRestoredManual(control, keyDir, j.Services, guard, verify, observe, confirm)
}

func manualStartGuard(control string, name *string, marker manualActive, info os.FileInfo, slot string, check func() error) func() error {
	return func() error {
		if err := check(); err != nil {
			return err
		}
		for _, path := range []string{filepath.Join(control, manualInstalled), filepath.Join(control, "stopping.json"), filepath.Join(control, "active.json"), filepath.Join(control, "restored.json"), filepath.Join(control, "starting.json"), filepath.Join(control, "resuming.json"), filepath.Join(control, "checking.json"), manualClosedPath(control, marker.KeyDir)} {
			if path == filepath.Join(control, *name) {
				continue
			}
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				return ErrSnapshot
			}
		}
		if cur, err := readManualMarker(control, *name); err != nil || cur != marker {
			return ErrSnapshot
		}
		if current, err := os.Lstat(filepath.Join(control, *name)); err != nil || !os.SameFile(info, current) {
			return ErrSnapshot
		}
		if entries, err := os.ReadDir(slot); err != nil || len(entries) != 0 {
			return ErrSnapshot
		}
		return nil
	}
}

func observeRestoredManual(control, keyDir string, services ManualServicePlan, guard, verify func() error, observe func(ManualServicePlan, func() error) error, confirm bool) error {
	if err := observe(services, guard); err != nil {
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
