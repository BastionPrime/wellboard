package migration

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/wellboard/wellboard/internal/store"
	"golang.org/x/sys/unix"
)

type manualBindRequest struct {
	candidate                                     string
	profileBinding, packagePin, pagePin           string
	root, control, id, backup, slot, scratch, kit string
	programSHA, controllerSHA                     string
	services                                      ManualServicePlan
	selection                                     *manualSelection
	history                                       *shutdownHistory
}

func withManualBinding(req manualBindRequest, check func() error, action func(archive, key, receipt string, guard func() error) error) error {
	if check == nil || action == nil || check() != nil || !req.services.Valid() {
		return ErrSnapshot
	}
	archive, key, err := preparedManualPaths(req.control, req.id)
	if err != nil {
		return err
	}
	receipt := filepath.Join(filepath.Dir(req.control), "wb-receipt-"+req.id)
	if !manualReceiptLayout(req.root, receipt, req.backup, req.slot, archive, key, req.scratch, req.kit) || !manualReceiptPath(req.root, req.control, receipt, req.backup, req.slot, archive, key, req.scratch, req.kit) {
		return ErrSnapshot
	}
	lock, err := os.OpenFile(req.control, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return ErrSnapshot
	}
	defer lock.Close()
	if unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return ErrRollbackExists
	}
	guard := func() error {
		if err := check(); err != nil {
			return err
		}
		held, err := lock.Stat()
		if err != nil {
			return ErrSnapshot
		}
		cur, err := os.Lstat(req.control)
		if err != nil || !os.SameFile(held, cur) {
			return ErrSnapshot
		}
		if pending, err := pendingManualRefresh(req.control); err != nil || pending != "" {
			return ErrManualRefreshInterrupted
		}
		a, k, err := preparedManualPaths(req.control, req.id)
		if err != nil || a != archive || k != key {
			return ErrSnapshot
		}
		for _, path := range []string{filepath.Join(req.control, manualInstalled), filepath.Join(req.control, "stopping.json"), filepath.Join(req.control, "active.json"), filepath.Join(req.control, "restored.json"), filepath.Join(req.control, "starting.json"), filepath.Join(req.control, "resuming.json"), filepath.Join(req.control, "checking.json"), manualClosedPath(req.control, key)} {
			if _, e := os.Lstat(path); !errors.Is(e, os.ErrNotExist) {
				return ErrRollbackExists
			}
		}
		entries, e := os.ReadDir(req.slot)
		if e != nil || len(entries) != 0 {
			return ErrSnapshot
		}
		return nil
	}
	if err := guard(); err != nil {
		return err
	}
	plan, err := savedManualServices(key)
	if err != nil || plan != req.services {
		return ErrSnapshot
	}
	return action(archive, key, receipt, guard)
}

// The caller holds all service locks. No service may stop before this returns successfully.
func stageManualStop(req manualBindRequest, stable func() error) (manualJournal, error) {
	var empty manualJournal
	if stable == nil || stable() != nil || !req.services.Valid() {
		return empty, ErrSnapshot
	}
	var result manualJournal
	err := withManualBinding(req, stable, func(archive, key, receipt string, guard func() error) error {
		state, binding, err := verifiedManualInstallation(req.root, req.backup, req.programSHA, req.controllerSHA, archive, key, req.kit, guard)
		if err != nil {
			return err
		}
		if req.root == "/" && (req.profileBinding == "" || req.profileBinding != binding) {
			return ErrManualTreeChanged
		}
		if req.root == "/" {
			raw, err := encodeManualReceipt(state, binding)
			if err != nil || store.Digest(raw) != req.packagePin {
				return ErrAPKInventory
			}
		}
		page, err := captureNikkiPage(req.root)
		if err != nil || req.root == "/" && store.Digest([]byte(page)) != req.pagePin || !keepMissing(filepath.Join(key, nikkiPageStage)) {
			return ErrAPKConfigConflict
		}
		hold, err := manualHoldFor(state)
		if err != nil {
			return err
		}
		pin, err := ensureManualReceipt(receipt, state, binding)
		if err != nil {
			return err
		}
		j := manualJournal{Candidate: req.candidate, Services: req.services, Root: req.root, Backup: req.backup, Slot: req.slot, Archive: archive, Scratch: req.scratch, Kit: req.kit, Receipt: receipt, ProgramSHA: req.programSHA, ControllerSHA: req.controllerSHA, Pin: pin, TrackShutdown: req.services.WellBoard, Hold: hold, NikkiPage: page}
		if !keepMissing(filepath.Join(key, shutdownFile)) {
			return ErrRollbackExists
		}
		if err := guard(); err != nil {
			return err
		}
		if err := writeManualJournal(key, j); err != nil {
			return err
		}
		if err := guard(); err != nil {
			return err
		}
		verify := func() error {
			current, b, err := verifiedManualInstallation(req.root, req.backup, req.programSHA, req.controllerSHA, archive, key, req.kit, guard)
			if err != nil {
				return err
			}
			if b != binding {
				return ErrSnapshot
			}
			if err := j.checkNikkiPage(); err != nil {
				return err
			}
			got, err := ensureManualReceipt(receipt, current, b)
			if err != nil || got != pin {
				return ErrSnapshot
			}
			return guard()
		}
		if err := publishManualMarker(req.control, key, "stopping.json", verify); err != nil {
			return err
		}
		if stable() != nil {
			return ErrSnapshotPublished
		}
		result = j
		return nil
	})
	return result, err
}
