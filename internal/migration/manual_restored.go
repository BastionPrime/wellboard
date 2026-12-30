package migration

import (
	"errors"
	"github.com/wellboard/wellboard/internal/store"
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
)

// Only valid before the first service start: running daemons may change their data.
func verifyRestoredManual(root, control string, stopped func() error) (string, error) {
	if stopped == nil || stopped() != nil {
		return "", ErrSnapshot
	}
	marker, err := readManualMarker(control, "restored.json")
	if err != nil {
		return "", err
	}
	keyDir := marker.KeyDir
	lock, err := os.OpenFile(keyDir, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return "", ErrSnapshot
	}
	defer lock.Close()
	if unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return "", ErrSnapshot
	}
	j, err := readManualJournal(keyDir)
	if err != nil || j.Root != root || !manualReceiptPath(root, control, j.Receipt, j.Backup, j.Archive, j.Scratch, j.Kit, j.Slot, keyDir) {
		return "", ErrSnapshot
	}
	check := func() error {
		if err := stopped(); err != nil {
			return err
		}
		for _, path := range []string{filepath.Join(control, manualInstalled), filepath.Join(control, "stopping.json"), filepath.Join(control, "active.json"), filepath.Join(control, "starting.json"), filepath.Join(control, "resuming.json"), filepath.Join(control, "checking.json"), manualClosedPath(control, keyDir)} {
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				return ErrSnapshot
			}
		}
		if cur, err := readManualMarker(control, "restored.json"); err != nil || cur != marker {
			return ErrSnapshot
		}
		if entries, err := os.ReadDir(j.Slot); err != nil || len(entries) != 0 {
			return ErrSnapshot
		}
		return nil
	}
	if err := check(); err != nil {
		return "", err
	}
	if err := advanceManualMarker(control, keyDir, manualRestored, sync104); err != nil {
		return "", err
	}
	change, err := readShutdown(j, keyDir)
	if err != nil {
		return "", err
	}
	state, binding, err := verifyManualOrigin(root, j.Backup, j.ProgramSHA, j.ControllerSHA, j.Archive, keyDir, j.Kit, check, manualPairRules{change: change})
	if err != nil {
		return "", err
	}
	if _, err := readManualReceipt(j.Receipt, j.Pin, binding); err != nil {
		return "", err
	}
	raw, err := encodeManualReceipt(state, binding)
	if err != nil || store.Digest(raw) != j.Pin {
		return "", ErrAPKInventory
	}
	if err := check(); err != nil {
		return "", err
	}
	if err := j.checkNikkiPage(); err != nil {
		return "", err
	}
	if _, err := inspectManualProgram(root, j.Backup, j.ProgramSHA, j.ControllerSHA); err != nil {
		return "", err
	}
	if err := check(); err != nil {
		return "", err
	}
	return keyDir, nil
}
