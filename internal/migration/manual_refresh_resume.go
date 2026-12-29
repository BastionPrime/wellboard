package migration

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

var ErrManualRefreshInterrupted = errors.New("manual backup refresh incomplete")

func pendingManualRefresh(control string) (string, error) {
	entries, err := os.ReadDir(control)
	if err != nil {
		return "", ErrSnapshot
	}
	var pending string
	for _, entry := range entries {
		name := entry.Name()
		if id, ok := strings.CutPrefix(name, ".refresh-"); ok {
			if pending != "" || !validManualBackupID(id) || !entry.Type().IsRegular() {
				return "", ErrManualRefreshInterrupted
			}
			pending = name
		}
	}
	return pending, nil
}

func compareRefreshPairs(base, current, other string) (result error) {
	tmp, err := os.MkdirTemp("/tmp", "wb-pair-check-*")
	if err != nil {
		return ErrSnapshot
	}
	defer func() {
		if os.RemoveAll(tmp) != nil {
			result = ErrSnapshot
		}
	}()
	offline := filepath.Join(tmp, "other")
	report, err := restoreManualPair(filepath.Join(base, "wb-archive-"+other), filepath.Join(base, "wb-keys-"+other), offline)
	if err != nil || !report.RestoreVerified || report.InstallAuthorized {
		return ErrSnapshot
	}
	if _, err := runManualPair(offline, filepath.Join(base, "wb-archive-"+current), filepath.Join(base, "wb-keys-"+current), false); err != ErrManualCacheChanged {
		return ErrSnapshot
	}
	return nil
}

// The exchange is the commit point. A retry may only archive the marker
// outside prepared, never choose which of the two backups becomes current.
func resumeManualRefresh(lock *os.File, etc, current, pending string, refresh bool, plan ManualServicePlan, guard func() error) error {
	if lock == nil || !keepBootSameDir(lock, true) || !validManualBackupID(current) || !plan.Valid() || !plan.Nikki || guard == nil {
		return ErrSnapshot
	}
	next, ok := strings.CutPrefix(pending, ".refresh-")
	if !ok || !validManualBackupID(next) {
		return ErrSnapshot
	}
	control := lock.Name()
	base := filepath.Dir(control)
	path := filepath.Join(control, pending)
	stage, err := keepFile(path)
	if err != nil {
		return err
	}
	defer stage.Close()
	data, err := readLegacy(path, 32, true)
	other := string(data)
	if err != nil || !validManualBackupID(other) || current == other || next != current && next != other {
		return ErrSnapshot
	}
	retired := "retired-" + other
	dest := filepath.Join(control, retired)
	if !keepMissing(dest) {
		return ErrRollbackExists
	}
	prepared, err := keepFile(filepath.Join(control, "prepared"))
	if err != nil {
		return err
	}
	defer prepared.Close()
	r := &manualRefresh{control: lock, prepared: prepared, old: current, files: refreshPins{}}
	if r.marker, err = refreshStamp(prepared.Name()); err != nil {
		return err
	}
	stamps, err := manualUCIStamps(filepath.Join(etc, "config"))
	if err != nil {
		return err
	}
	if err := r.pinHistory(pending); err != nil {
		return err
	}
	for _, id := range []string{current, other} {
		if err := r.pinPair(id); err != nil {
			return err
		}
		if err := r.pinEmpty(id); err != nil {
			return err
		}
	}
	if err := r.pinLive(etc, stamps); err != nil {
		return err
	}
	check := func(at string) error {
		if err := guard(); err != nil {
			return err
		}
		if err := r.check(other, true, false); err != nil {
			return err
		}
		if !keepSameFile(stage, at) || !refreshMarker(at, other) {
			return ErrSnapshot
		}
		return nil
	}
	if err := check(path); err != nil {
		return err
	}
	for _, id := range []string{current, other} {
		if saved, err := savedManualServices(filepath.Join(base, "wb-keys-"+id)); err != nil || saved != plan {
			return ErrSnapshot
		}
	}
	if err := compareRefreshPairs(base, current, other); err != nil {
		return err
	}
	_, err = runManualPair(etc, filepath.Join(base, "wb-archive-"+current), filepath.Join(base, "wb-keys-"+current), false)
	if refresh && err != ErrManualCacheChanged || !refresh && err != nil {
		if err == nil {
			return ErrSnapshot
		}
		return err
	}
	if err := check(path); err != nil {
		return err
	}
	fd := int(lock.Fd())
	if unix.Renameat2(fd, pending, fd, retired, unix.RENAME_NOREPLACE) != nil {
		return ErrRollbackExists
	}
	if lock.Sync() != nil || !keepMissing(path) || check(dest) != nil {
		return ErrSnapshotPublished
	}
	return nil
}
