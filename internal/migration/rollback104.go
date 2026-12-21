package migration

import (
	"errors"
	"path/filepath"

	"github.com/wellboard/wellboard/internal/model"
)

var (
	ErrReverted104       = errors.New("migration failed, legacy state restored")
	ErrRollbackFailed104 = errors.New("legacy state restoration incomplete")
)

func SaveOrRollback104(guard, rollback, startWatch func() error) error {
	if startWatch == nil || guard == nil || CheckWatch104() != nil {
		return ErrSnapshot
	}
	trial := systemTrial104()
	return saveOrRollback104("/etc", guard, rollback, trial.stage, startWatch)
}

func saveOrRollback104(etc string, guard, rollback func() error, stage func(string) error, startWatch func() error) error {
	if rollback == nil {
		return ErrSnapshot
	}
	published := false
	guarded := func() error {
		if published && startWatch != nil {
			if err := startWatch(); err != nil {
				return err
			}
			startWatch = nil
		}
		return guard()
	}
	err := saveUCI104(etc, guarded, true, stage, func() { published = true })
	if err == nil || !published {
		return err
	}
	if failure := rollback(); failure != nil {
		return errors.Join(ErrRollbackFailed104, err, failure)
	}
	return errors.Join(ErrReverted104, err)
}

func rollback104(etc string, install, baseline, off, resume func() error) error {
	if install == nil || baseline == nil || off == nil || resume == nil {
		return ErrRollbackFailed104
	}
	u, err := uciPaths104(etc)
	if err != nil {
		return err
	}
	if _, err := u.manifest(); err != nil {
		return err
	}
	if _, _, err := bootPair104(etc, u.slot); err != nil {
		return err
	}
	if baseline() != nil || checkRestored104(etc) != nil {
		if off() != nil {
			return ErrRollbackFailed104
		}
		if err := install(); err != nil {
			return err
		}
		guard := func() error {
			if err := off(); err != nil {
				return err
			}
			return baseline()
		}
		if err := RestoreWithBoot104(etc, guard); err != nil {
			return err
		}
	}
	if err := baseline(); err != nil {
		return err
	}
	if err := checkRestored104(etc); err != nil {
		return err
	}
	return resume()
}

func Rollback104(off, resume func() error) error {
	if VerifyRecovery104() != nil {
		return ErrAPKKit
	}
	return rollback104("/etc", func() error { return InstallLegacy104(off) }, CheckRecoveryBaseline104, off, resume)
}

func rollbackCandidate104(root, dir, kit string, r recoveryRecord104, off, resume func() error) error {
	return rollbackWithStop104(root, dir, kit, r, off, resume, nil)
}

func rollbackWithStop104(root, dir, kit string, r recoveryRecord104, off, resume, stop func() error) error {
	baseline := func() error {
		done, err := restoreState104(root, r)
		if err != nil || !done {
			return ErrAPKInventory
		}
		return nil
	}
	if off == nil || resume == nil || kit == "" {
		return ErrRollbackFailed104
	}
	if _, err := restoreState104(root, r); err != nil {
		if err := transitionWithStop104(root, dir, r, off, kit, stop); err != nil {
			return err
		}
	}
	if err := ensureParkedConfig104(root, r); err != nil {
		return err
	}
	install := func() error {
		done, err := restoreState104(root, r)
		if err != nil {
			return err
		}
		if !done {
			if err := parkCommitted104(filepath.Join(root, "etc"), off); err != nil {
				return err
			}
		}
		return installLegacy104(root, kit, r, off)
	}
	return rollback104(filepath.Join(root, "etc"), install, baseline, off, resume)
}

func RollbackCandidate104(off, resume, stop func() error) error {
	if VerifyRecovery104() != nil {
		return ErrAPKKit
	}
	raw, err := readLegacy(filepath.Join(Recovery104, "receipt.json"), 1024, true)
	var r recoveryRecord104
	if err != nil || !model.StrictJSON(raw, &r) {
		return ErrAPKKit
	}
	return rollbackWithStop104("/", candidateDir104, filepath.Join(Recovery104, "kit"), r, off, resume, stop)
}
