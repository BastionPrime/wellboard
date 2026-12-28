package migration

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

var ErrManualBackupUnconfirmed = errors.New("published manual backup not confirmed")

type ManualBackupReport struct {
	ManualPairReport
	ID string `json:"backup_id"`
}

func PrepareManualBackup(read func() (ServicePIDs104, error), guard func() error) (ManualBackupReport, error) {
	return systemManualBackup("", read, guard)
}

func RefreshManualBackup(expected string, read func() (ServicePIDs104, error), guard func() error) (ManualBackupReport, error) {
	if !validManualBackupID(expected) {
		return ManualBackupReport{}, ErrSnapshot
	}
	return systemManualBackup(expected, read, guard)
}

func systemManualBackup(expected string, read func() (ServicePIDs104, error), guard func() error) (ManualBackupReport, error) {
	var empty ManualBackupReport
	if os.Getuid() != 0 || os.Geteuid() != 0 || os.Getgid() != os.Getegid() || guard == nil || read == nil {
		return empty, ErrSnapshot
	}
	if _, _, err := manualBuildPins(); err != nil {
		return empty, err
	}
	var fs unix.Statfs_t
	if unix.Statfs("/tmp", &fs) != nil || fs.Type != unix.TMPFS_MAGIC {
		return empty, ErrSnapshot
	}
	first, err := readManualState("/")
	if err != nil {
		return empty, err
	}
	if flock, err := manualInventory(first.db, first.world); err != nil || flock {
		return empty, ErrAPKInventory
	}
	if expected != "" {
		services := read
		var owner *selectorProcess
		read = func() (ServicePIDs104, error) {
			pids, err := services()
			if err != nil {
				return ServicePIDs104{}, err
			}
			if owner == nil {
				owner, err = pinSelectorProcess(pids.Nikki)
			}
			if err != nil || owner.pid != pids.Nikki || !owner.valid() || !owner.ownsCache() {
				return ServicePIDs104{}, ErrSnapshot
			}
			return pids, nil
		}
	}
	return prepareManualBackupAt("/root", "/etc", expected, read, func() error {
		if err := guard(); err != nil {
			return err
		}
		now, err := readManualState("/")
		if err != nil || now.nikki != first.nikki || now.wellboard != first.wellboard || !bytes.Equal(now.db, first.db) || !bytes.Equal(now.arch, first.arch) || !bytes.Equal(now.world, first.world) {
			return ErrAPKInventory
		}
		return nil
	})
}

func manualInstallDirs(control, id string) (string, string) {
	base := filepath.Dir(control)
	return filepath.Join(base, "wb-slot-"+id), filepath.Join(base, "wb-scratch-"+id)
}

func validManualBackupID(id string) bool {
	if len(id) != 32 || strings.ToLower(id) != id {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func manualBackupID(control string) (string, error) {
	marker := filepath.Join(control, "prepared")
	info, err := os.Lstat(marker)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil || info.Mode() != 0600 {
		return "", ErrSnapshot
	}
	raw, err := readLegacy(marker, 32, true)
	if err != nil || len(raw) != 32 {
		return "", ErrSnapshot
	}
	id := string(raw)
	if !validManualBackupID(id) {
		return "", ErrSnapshot
	}
	return id, nil
}

func preparedManualPaths(control, expected string) (string, string, error) {
	if !privateDir(control) || !privateDir(filepath.Dir(control)) {
		return "", "", ErrSnapshot
	}
	id, err := manualBackupID(control)
	if err != nil || id == "" || id != expected {
		return "", "", ErrSnapshot
	}
	base := filepath.Dir(control)
	archive, key := filepath.Join(base, "wb-archive-"+id), filepath.Join(base, "wb-keys-"+id)
	if !privateDir(archive) || !privateDir(key) {
		return "", "", ErrSnapshot
	}
	return archive, key, nil
}

// A closed operation keeps its archive and journal. Retire only its own
// preparation under the control directory lock, before allocating a new ID.
func retireClosedPreparation(control, id string, lock *os.File, check func() error) (bool, error) {
	if !validManualBackupID(id) || lock == nil || lock.Name() != control || check == nil {
		return false, ErrSnapshot
	}
	base := filepath.Dir(control)
	key := filepath.Join(base, "wb-keys-"+id)
	closed := manualClosedPath(control, key)
	if keepMissing(closed) {
		return false, nil
	}
	marker, err := keepFile(closed)
	if err != nil {
		return false, err
	}
	defer marker.Close()
	prepared, err := keepFile(filepath.Join(control, "prepared"))
	if err != nil {
		return false, err
	}
	defer prepared.Close()
	record, err := readManualMarker(control, filepath.Base(closed))
	if err != nil || record.KeyDir != key {
		return false, ErrSnapshot
	}
	journal, err := readManualJournal(key)
	slot, scratch := manualInstallDirs(control, id)
	if err != nil || journal.Slot != slot || journal.Scratch != scratch || journal.Archive != filepath.Join(base, "wb-archive-"+id) || journal.Receipt != filepath.Join(base, "wb-receipt-"+id) {
		return false, ErrSnapshot
	}
	if err := check(); err != nil {
		return false, err
	}
	if !keepBootSameDir(lock, true) || !keepSameFile(marker, closed) || !keepSameFile(prepared, prepared.Name()) {
		return false, ErrSnapshot
	}
	for _, name := range []string{manualInstalled, "stopping.json", "active.json", "restored.json", "starting.json", "resuming.json", "checking.json"} {
		if !keepMissing(filepath.Join(control, name)) {
			return false, ErrRollbackExists
		}
	}
	for _, dir := range []string{slot, scratch} {
		if !privateDir(dir) {
			return false, ErrSnapshot
		}
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 0 {
			return false, ErrRollbackExists
		}
	}
	if got, err := manualBackupID(control); err != nil || got != id {
		return false, ErrSnapshot
	}
	if cur, err := readManualMarker(control, filepath.Base(closed)); err != nil || cur != record {
		return false, ErrSnapshot
	}
	fd := int(lock.Fd())
	retired := "retired-" + id
	if unix.Renameat2(fd, "prepared", fd, retired, unix.RENAME_NOREPLACE) != nil {
		return false, ErrRollbackExists
	}
	if lock.Sync() != nil || !keepSameFile(prepared, filepath.Join(control, retired)) || !keepSameFile(marker, closed) || !keepMissing(prepared.Name()) {
		return false, ErrSnapshotPublished
	}
	return true, nil
}

func prepareManualBackup(home, etc string, read func() (ServicePIDs104, error), guard func() error) (ManualBackupReport, error) {
	return prepareManualBackupAt(home, etc, "", read, guard)
}

func prepareManualBackupAt(home, etc, expected string, read func() (ServicePIDs104, error), guard func() error) (ManualBackupReport, error) {
	var empty ManualBackupReport
	if expected != "" && !validManualBackupID(expected) || guard == nil || read == nil || guard() != nil || !manualUCIDir(etc) {
		return empty, ErrSnapshot
	}
	before, err := read()
	if err != nil {
		return empty, err
	}
	plan, err := before.ManualPlan()
	if err != nil {
		return empty, err
	}
	control, err := manualWorkspace(home, expected == "")
	if err != nil {
		return empty, err
	}
	lock, err := os.OpenFile(control, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return empty, ErrSnapshot
	}
	defer lock.Close()
	if unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return empty, ErrRollbackExists
	}
	base := filepath.Dir(control)
	current, err := manualBackupID(control)
	if err != nil {
		return empty, err
	}
	if expected != "" && (current != expected || !plan.Nikki) {
		return empty, ErrSnapshot
	}
	stable := func() error {
		if err := guard(); err != nil {
			return err
		}
		now, err := read()
		if err != nil || now != before {
			return ErrSnapshot
		}
		return nil
	}
	pending, err := pendingManualRefresh(control)
	if err != nil {
		return empty, err
	}
	if pending != "" {
		if err := resumeManualRefresh(lock, etc, current, pending, expected != "", plan, stable); err != nil {
			return empty, errors.Join(ErrManualRefreshInterrupted, err)
		}
	}
	if expected != "" {
		current = ""
	} else if current != "" {
		retired, err := retireClosedPreparation(control, current, lock, stable)
		if err != nil {
			return empty, err
		}
		if retired {
			current = ""
		}
	}
	id := current
	if id == "" {
		var token [16]byte
		if _, err := rand.Read(token[:]); err != nil {
			return empty, err
		}
		id = hex.EncodeToString(token[:])
	}
	archive, key := filepath.Join(base, "wb-archive-"+id), filepath.Join(base, "wb-keys-"+id)
	check := func() error {
		if err := guard(); err != nil {
			return err
		}
		dir, e := manualWorkspace(home, false)
		if e != nil || dir != control {
			return ErrSnapshot
		}
		a, e := lock.Stat()
		if e != nil {
			return ErrSnapshot
		}
		b, e := os.Lstat(control)
		if e != nil || !os.SameFile(a, b) {
			return ErrSnapshot
		}
		for _, path := range []string{filepath.Join(control, manualInstalled), filepath.Join(control, "stopping.json"), filepath.Join(control, "active.json"), filepath.Join(control, "restored.json"), filepath.Join(control, "starting.json"), filepath.Join(control, "resuming.json"), filepath.Join(control, "checking.json"), manualClosedPath(control, key), filepath.Join(key, "journal.wbk")} {
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				return ErrRollbackExists
			}
		}
		after, e := read()
		if e != nil || before != after {
			return ErrSnapshot
		}
		return nil
	}
	if err := check(); err != nil {
		return empty, err
	}
	stamps, err := manualUCIStamps(filepath.Join(etc, "config"))
	if err != nil {
		return empty, err
	}
	var refresh *manualRefresh
	if expected != "" {
		refresh, err = beginManualRefresh(lock, etc, expected, plan, stamps)
		if err != nil {
			return empty, err
		}
		defer refresh.prepared.Close()
		if err := check(); err != nil {
			return empty, err
		}
	}
	create := current == ""
	if create {
		if _, err := inspectManualData(etc); err != nil {
			return empty, err
		}
		for _, dir := range []string{archive, key} {
			if err := os.Mkdir(dir, 0700); err != nil {
				return empty, ErrSnapshot
			}
			held, err := keepBootOpen(dir, true)
			if err != nil {
				return empty, err
			}
			defer held.Close()
			defer func() {
				if create && keepBootSameDir(held, true) {
					names := []string{"uci.wbk", "data.wbk"}
					if held.Name() == key {
						names = []string{"uci.key", "services.wbk"}
					}
					for _, name := range names {
						unix.Unlinkat(int(held.Fd()), name, 0)
					}
					os.Remove(held.Name())
				}
			}()
		}
		if _, err := runManualUCI(etc, archive, key, true); err != nil {
			return empty, err
		}
		if _, err := captureManualServices(key, read, check); err != nil {
			return empty, err
		}
	}
	if !privateDir(archive) || !privateDir(key) {
		return empty, ErrSnapshot
	}
	saved, err := savedManualServices(key)
	if err != nil || saved != plan {
		return empty, ErrSnapshot
	}
	report, err := runManualPair(etc, archive, key, create)
	if err != nil {
		return empty, err
	}
	if now, err := manualUCIStamps(filepath.Join(etc, "config")); err != nil || now != stamps {
		return empty, ErrManualUCIChanged
	}
	if !report.RestoreVerified || report.InstallAuthorized {
		return empty, ErrSnapshot
	}
	if refresh != nil {
		if err := refresh.pinPair(id); err != nil {
			return empty, err
		}
	}
	if err := check(); err != nil {
		return empty, err
	}
	slot, scratch := manualInstallDirs(control, id)
	for _, dir := range []string{slot, scratch} {
		if err := os.Mkdir(dir, 0700); err != nil {
			if create || !errors.Is(err, os.ErrExist) {
				return empty, ErrSnapshot
			}
		} else if create {
			defer func() {
				if create {
					os.Remove(dir)
				}
			}()
		}
		if !privateDir(dir) {
			return empty, ErrSnapshot
		}
		entries, e := os.ReadDir(dir)
		if e != nil || len(entries) != 0 || sync104(dir) != nil {
			return empty, ErrSnapshot
		}
	}
	if sync104(base) != nil || check() != nil {
		return empty, ErrSnapshot
	}
	if refresh != nil {
		if err := refresh.publish(id, check, &create); err != nil {
			if !create {
				return ManualBackupReport{ID: id}, ErrManualBackupUnconfirmed
			}
			return empty, err
		}
		return ManualBackupReport{ManualPairReport: report, ID: id}, nil
	}
	if create {
		tmp, err := os.MkdirTemp(control, ".prepare-*")
		if err != nil {
			return empty, ErrSnapshot
		}
		defer os.RemoveAll(tmp)
		staged := filepath.Join(tmp, "prepared")
		if write104(staged, []byte(id)) != nil || sync104(archive) != nil || sync104(key) != nil || sync104(base) != nil {
			return empty, ErrSnapshot
		}
		if err := check(); err != nil {
			return empty, err
		}
		if unix.Renameat2(unix.AT_FDCWD, staged, unix.AT_FDCWD, filepath.Join(control, "prepared"), unix.RENAME_NOREPLACE) != nil {
			return empty, ErrSnapshot
		}
		create = false
		if sync104(tmp) != nil {
			return ManualBackupReport{ID: id}, ErrManualBackupUnconfirmed
		}
	}
	if sync104(control) != nil {
		return ManualBackupReport{ID: id}, ErrManualBackupUnconfirmed
	}
	if got, err := manualBackupID(control); err != nil || got != id || check() != nil {
		return ManualBackupReport{ID: id}, ErrManualBackupUnconfirmed
	}
	return ManualBackupReport{ManualPairReport: report, ID: id}, nil
}
