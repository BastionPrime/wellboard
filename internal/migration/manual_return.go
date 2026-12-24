package migration

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"github.com/wellboard/wellboard/internal/store"
	"golang.org/x/sys/unix"
)

func manualReturnState(path string) (uciState104, error) {
	var empty uciState104
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return empty, nil
	}
	if err != nil || st.Mode() != 0600 && st.Mode() != 0644 {
		return empty, ErrAPKConfigConflict
	}
	data, err := readLegacy(path, 1<<20, false)
	if err != nil {
		return empty, ErrAPKConfigConflict
	}
	defer clear(data)
	after, err := os.Lstat(path)
	if err != nil || !os.SameFile(st, after) || st.Sys().(*syscall.Stat_t).Ctim != after.Sys().(*syscall.Stat_t).Ctim {
		return empty, ErrAPKConfigConflict
	}
	return uciState104{Digest: store.Digest(data), Mode: st.Mode()}, nil
}

// The journal pins a different private archive directory for every backup ID.
// Keep the displaced APK defaults on the same filesystem as the live paths.
func manualFactorySlots(etc, archiveDir string) (string, string) {
	suffix := store.Digest([]byte(archiveDir))
	return filepath.Join(etc, ".wb-return-factory-"+suffix), filepath.Join(etc, ".wb-return-data-factory-"+suffix)
}

func manualFactorySlotsFree(etc, archiveDir string) bool {
	uci, data := manualFactorySlots(etc, archiveDir)
	for _, path := range []string{uci, data, filepath.Join(etc, ".wb-return-factory"), filepath.Join(etc, ".wb-return-data-factory")} {
		if !keepMissing(path) {
			return false
		}
	}
	return true
}

// The caller must keep services stopped and hold the migration lock. A retry
// accepts only missing files, exact originals, or the pinned Nikki default.
func returnManualUCI(etc, archive string, password []byte, stopped func() error) error {
	return returnManualUCIWithSync(etc, archive, password, stopped, sync104)
}

func returnManualUCIWithSync(etc, archive string, password []byte, stopped func() error, syncDir func(string) error) error {
	return manualUCIPhase(etc, archive, password, stopped, syncDir, false)
}

func manualUCIPhase(etc, archive string, password []byte, stopped func() error, syncDir func(string) error, preflight bool) error {
	dir := filepath.Join(etc, "config")
	if stopped == nil || syncDir == nil || !manualUCIDir(etc) || !manualUCIDir(dir) || stopped() != nil {
		return ErrSnapshot
	}
	lock, err := os.Open(dir)
	if err != nil {
		return ErrSnapshot
	}
	defer lock.Close()
	if unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return ErrSnapshot
	}
	bundle, err := openManualUCI(archive, password)
	if err != nil {
		return err
	}
	defer clearBundle104(bundle)
	expected, err := manualUCIManifest(bundle)
	if err != nil {
		return err
	}
	factory := uciState104{Digest: factoryOld104["nikki"], Mode: 0600}
	slot, _ := manualFactorySlots(etc, filepath.Dir(archive))
	parked := filepath.Join(slot, "nikki")
	checkSlot := func() error {
		if _, err := os.Lstat(slot); errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if !privateDir(slot) {
			return ErrAPKConfigConflict
		}
		entries, err := os.ReadDir(slot)
		if err != nil || len(entries) > 1 || len(entries) == 1 && entries[0].Name() != "nikki" {
			return ErrAPKConfigConflict
		}
		if len(entries) == 1 {
			if state, e := manualReturnState(parked); e != nil || state != factory {
				return ErrAPKConfigConflict
			}
		}
		return nil
	}
	if err := checkSlot(); err != nil {
		return err
	}
	// An interrupted rename may be visible before either directory is durable.
	if _, err := os.Lstat(parked); err == nil {
		if errors.Join(lock.Sync(), syncDir(slot), syncDir(etc)) != nil {
			return ErrSnapshotPublished
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return ErrAPKConfigConflict
	}
	previous := map[string]uciState104{}
	for _, name := range manualUCINames() {
		current, err := manualReturnState(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		if current == expected[name] {
			continue
		}
		if current.Digest != "" && (name != "nikki" || current != factory) {
			return ErrAPKConfigConflict
		}
		previous[name] = current
	}
	sameDir := func() bool {
		held, e := lock.Stat()
		if e != nil || !manualUCIDir(dir) {
			return false
		}
		now, e := os.Lstat(dir)
		return e == nil && os.SameFile(held, now)
	}
	if preflight {
		if !sameDir() || stopped() != nil {
			return ErrSnapshot
		}
		if _, ok := previous["nikki"]; ok && previous["nikki"].Digest != "" {
			if _, err := os.Lstat(parked); !errors.Is(err, os.ErrNotExist) {
				return ErrAPKConfigConflict
			}
		}
		return nil
	}
	if len(previous) > 0 {
		if stopped() != nil || !sameDir() {
			return ErrSnapshot
		}
		tmp, err := os.MkdirTemp(etc, ".wb-return-*")
		if err != nil {
			return ErrSnapshot
		}
		defer os.RemoveAll(tmp)
		for name := range previous {
			path := filepath.Join(tmp, name)
			if write104(path, bundle.Secrets[name]) != nil || os.Chmod(path, expected[name].Mode) != nil || sync104(path) != nil {
				return ErrSnapshot
			}
		}
		if syncDir(tmp) != nil {
			return ErrSnapshot
		}
		for _, name := range manualUCINames() {
			prev, ok := previous[name]
			if !ok {
				continue
			}
			if stopped() != nil || !sameDir() {
				return ErrSnapshot
			}
			from, to := filepath.Join(tmp, name), filepath.Join(dir, name)
			if state, e := manualReturnState(from); e != nil || state != expected[name] {
				return ErrSnapshot
			}
			if state, e := manualReturnState(to); e != nil || state != prev {
				return ErrAPKConfigConflict
			}
			if prev.Digest != "" {
				if err := os.Mkdir(slot, 0700); err != nil && !errors.Is(err, os.ErrExist) {
					return ErrSnapshot
				}
				if checkSlot() != nil || syncDir(etc) != nil {
					return ErrSnapshot
				}
				dst, err := keepBootOpen(slot, true)
				if err != nil {
					return err
				}
				defer dst.Close()
				if stopped() != nil || !sameDir() || !keepBootSameDir(dst, true) || !keepBootSameFS(lock, dst) {
					return ErrSnapshot
				}
				if unix.Renameat2(int(lock.Fd()), name, int(dst.Fd()), name, unix.RENAME_NOREPLACE) != nil {
					return ErrAPKConfigConflict
				}
				syncErr := errors.Join(lock.Sync(), dst.Sync(), syncDir(slot))
				if !keepBootSameDir(dst, true) || !sameDir() {
					return ErrSnapshotPublished
				}
				// A failed sync does not undo the rename. Return an unexpected
				// edit only if its original path is still free.
				state, e := manualReturnState(parked)
				if e != nil || state != factory {
					if e == nil && state.Digest != "" && sameDir() && keepBootSameDir(dst, true) && unix.Renameat2(int(dst.Fd()), name, int(lock.Fd()), name, unix.RENAME_NOREPLACE) == nil {
						syncErr = errors.Join(syncErr, lock.Sync(), syncDir(slot))
					}
					if syncErr != nil {
						return errors.Join(ErrAPKConfigConflict, ErrSnapshotPublished)
					}
					return ErrAPKConfigConflict
				}
				if syncErr != nil {
					return ErrSnapshotPublished
				}
				if stopped() != nil || !sameDir() || !keepBootSameDir(dst, true) || checkSlot() != nil {
					return ErrSnapshot
				}
			}
			if unix.Renameat2(unix.AT_FDCWD, from, int(lock.Fd()), name, unix.RENAME_NOREPLACE) != nil {
				return ErrAPKConfigConflict
			}
			if errors.Join(lock.Sync(), syncDir(tmp)) != nil {
				return ErrSnapshotPublished
			}
		}
	}
	if stopped() != nil || !sameDir() || checkSlot() != nil || !matchManualUCI(dir, bundle) {
		return ErrSnapshot
	}
	if errors.Join(lock.Sync(), syncDir(etc)) != nil {
		return ErrSnapshotPublished
	}
	return nil
}

// Called under the migration lock after indexed packages have been restored.
// The baseline must come from the pre-install inventory, never the current db.
func returnManualSettings(root, archiveDir, keyDir, scratch string, baseline manualState, stopped func() error) error {
	if stopped == nil || !privateDir(archiveDir) || !privateDir(keyDir) {
		return ErrSnapshot
	}
	if _, err := manualInventory(baseline.db, baseline.world); err != nil {
		return err
	}
	unchanged := func() error {
		if err := stopped(); err != nil {
			return err
		}
		cur, err := readManualState(root)
		if err != nil || !bytes.Equal(cur.db, baseline.db) || !bytes.Equal(cur.world, baseline.world) || !bytes.Equal(cur.arch, baseline.arch) {
			return ErrAPKInventory
		}
		return nil
	}
	if err := unchanged(); err != nil {
		return err
	}
	etc := filepath.Join(root, "etc")
	key, err := manualKey(filepath.Join(keyDir, "uci.key"))
	if err != nil {
		return err
	}
	defer clear(key)
	binding, err := manualDataKey(archiveDir, key)
	if err != nil {
		return err
	}
	defer clear(binding)
	archive := filepath.Join(archiveDir, "uci.wbk")
	bundle, err := openManualUCI(archive, key)
	if err != nil {
		return err
	}
	_, nikki := bundle.Secrets["nikki.apk-new"]
	_, wellboard := bundle.Secrets["wellboard.apk-new"]
	defer clearBundle104(bundle)
	if nikki != baseline.nikki || wellboard != baseline.wellboard {
		return ErrAPKInventory
	}
	if err := manualUCIPhase(etc, archive, key, stopped, sync104, true); err != nil {
		return err
	}
	if err := returnManualData(etc, archiveDir, keyDir, scratch, stopped); err != nil {
		return err
	}
	if err := unchanged(); err != nil {
		return err
	}
	if !sameManualPair(archiveDir, keyDir, binding) {
		return ErrSnapshot
	}
	if err := returnManualUCI(etc, archive, key, stopped); err != nil {
		return err
	}
	if err := unchanged(); err != nil {
		return err
	}
	cur, err := readManualState(root)
	if err != nil || cur.nikki != baseline.nikki || cur.wellboard != baseline.wellboard || !sameManualPair(archiveDir, keyDir, binding) {
		return ErrSnapshot
	}
	if !matchManualUCI(filepath.Join(etc, "config"), bundle) {
		return ErrManualUCIChanged
	}
	expected, err := manualUCIManifest(bundle)
	if err != nil {
		return err
	}
	return clearParkedManualUCI(scratch, binding, filepath.Join(etc, "config"), expected, unchanged)
}

func clearParkedManualUCI(scratch string, binding []byte, config string, expected map[string]uciState104, check func() error) error {
	if !privateDir(scratch) || !manualUCIDir(config) || check == nil || !restorePassword104(binding) {
		return ErrSnapshot
	}
	path := manualConfigStage(scratch, binding)
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if !privateDir(path) {
		return ErrSnapshot
	}
	dir, err := os.OpenFile(path, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return ErrSnapshot
	}
	defer dir.Close()
	if unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return ErrRollbackExists
	}
	held, err := dir.Stat()
	if err != nil {
		return ErrSnapshot
	}
	guard := func() error {
		if err := check(); err != nil {
			return err
		}
		now, err := os.Lstat(path)
		if err != nil || !os.SameFile(held, now) || !privateDir(path) || !manualUCIDir(config) {
			return ErrSnapshot
		}
		return nil
	}
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return ErrSnapshot
	}
	valid := func(name string) bool {
		want, ok := expected[name]
		if !ok {
			return false
		}
		for _, base := range []string{config, path} {
			got, e := manualReturnState(filepath.Join(base, name))
			if e != nil || got != want {
				return false
			}
		}
		return true
	}
	for _, entry := range entries {
		if !valid(entry.Name()) {
			return ErrManualUCIChanged
		}
	}
	for _, entry := range entries {
		if err := guard(); err != nil {
			return err
		}
		if !valid(entry.Name()) {
			return ErrManualUCIChanged
		}
		if unix.Unlinkat(int(dir.Fd()), entry.Name(), 0) != nil || dir.Sync() != nil {
			return ErrSnapshotPublished
		}
	}
	if err := guard(); err != nil {
		return err
	}
	if unix.Rmdir(path) != nil || sync104(scratch) != nil {
		return ErrSnapshotPublished
	}
	return nil
}

// apk keeps modified config files. Park only the exact disabled UCI round trip
// of the candidate, after its data has been returned and before the real del.
func parkTrialUCI(root, keyDir, pin string, stopped func() error) error {
	return trialUCIPhase(root, keyDir, pin, stopped, false)
}

func trialUCIPhase(root, keyDir, pin string, stopped func() error, preflight bool) error {
	if stopped == nil || !validReceiptHash(pin) || !privateDir(keyDir) || stopped() != nil {
		return ErrSnapshot
	}
	config := filepath.Join(root, "etc/config")
	if !manualUCIDir(config) {
		return ErrSnapshot
	}
	live := filepath.Join(config, "wellboard")
	slot := filepath.Join(keyDir, "trial-"+pin)
	factory := uciState104{Digest: factoryClient104, Mode: 0644}
	expected := uciState104{Digest: committedClient104, Mode: 0644}
	if _, err := os.Lstat(slot); errors.Is(err, os.ErrNotExist) {
		if got, e := manualReturnState(live); e != nil || got != factory {
			return ErrAPKConfigConflict
		}
		return stopped()
	}
	if !privateDir(slot) {
		return ErrSnapshot
	}
	held := filepath.Join(slot, parkedClient104)
	src, e := os.OpenFile(config, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if e != nil {
		return ErrSnapshot
	}
	defer src.Close()
	dst, e := os.OpenFile(slot, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if e != nil {
		return ErrSnapshot
	}
	defer dst.Close()
	if unix.Flock(int(src.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return ErrRollbackExists
	}
	check := func() (uciState104, uciState104, error) {
		var empty uciState104
		if err := stopped(); err != nil {
			return empty, empty, err
		}
		for _, dir := range []*os.File{src, dst} {
			info, err := dir.Stat()
			if err != nil {
				return empty, empty, ErrSnapshot
			}
			current, err := os.Lstat(dir.Name())
			if err != nil || !os.SameFile(info, current) {
				return empty, empty, ErrSnapshot
			}
		}
		if !privateDir(slot) || !manualUCIDir(config) {
			return empty, empty, ErrSnapshot
		}
		current, err := manualReturnState(live)
		if err != nil {
			return empty, empty, err
		}
		saved, err := manualReturnState(held)
		return current, saved, err
	}
	var moved os.FileInfo
	current, saved, err := check()
	if err != nil {
		return err
	}
	switch {
	case current == factory && saved == (uciState104{}):
		return nil
	case current == expected && saved == (uciState104{}):
		if preflight {
			return nil
		}
		file, err := os.OpenFile(live, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
		if err != nil {
			return ErrAPKConfigConflict
		}
		defer file.Close()
		moved, err = file.Stat()
		if err != nil || moved.Mode() != 0644 {
			return ErrAPKConfigConflict
		}
		if got, e := manualReturnState(live); e != nil || got != expected {
			return ErrAPKConfigConflict
		}
		if unix.Renameat2(int(src.Fd()), "wellboard", int(dst.Fd()), parkedClient104, unix.RENAME_NOREPLACE) != nil {
			return ErrAPKConfigConflict
		}
	case current == (uciState104{}) && saved == expected:
		if preflight {
			return nil
		}
	default:
		return ErrAPKConfigConflict
	}
	if errors.Join(src.Sync(), dst.Sync()) != nil {
		return ErrSnapshotPublished
	}
	current, saved, err = check()
	if moved != nil {
		now, e := os.Lstat(held)
		if e != nil || !os.SameFile(moved, now) {
			return errors.Join(err, ErrAPKConfigConflict)
		}
		// Preserve a racing edit without ever replacing a new live configuration.
		if got, e := manualReturnState(held); e != nil || got != expected {
			if same, statErr := os.Lstat(held); statErr == nil && os.SameFile(moved, same) {
				if unix.Renameat2(int(dst.Fd()), parkedClient104, int(src.Fd()), "wellboard", unix.RENAME_NOREPLACE) == nil {
					if errors.Join(src.Sync(), dst.Sync()) != nil {
						return ErrSnapshotPublished
					}
				}
			}
			return errors.Join(err, ErrAPKConfigConflict)
		}
	}
	if err != nil {
		return err
	}
	if current != (uciState104{}) || saved != expected {
		return ErrAPKConfigConflict
	}
	return nil
}
