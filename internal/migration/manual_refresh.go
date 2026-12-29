package migration

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

type refreshPins map[string]manualUCIStamp

func refreshStamp(path string) (manualUCIStamp, error) {
	st, err := os.Lstat(path)
	if err != nil || (!st.IsDir() && !st.Mode().IsRegular()) {
		return manualUCIStamp{}, ErrSnapshot
	}
	s := st.Sys().(*syscall.Stat_t)
	return manualUCIStamp{uint64(s.Dev), uint64(s.Ino), s.Ctim}, nil
}

func (pins refreshPins) add(path string) error {
	stamp, err := refreshStamp(path)
	if err != nil {
		return err
	}
	pins[path] = stamp
	return nil
}

func (pins refreshPins) valid() bool {
	for path, stamp := range pins {
		if now, e := refreshStamp(path); e != nil || now != stamp {
			return false
		}
	}
	return true
}

type manualRefresh struct {
	control, prepared *os.File
	old               string
	sources           manualSourcePins
	files             refreshPins
	dirs              map[string][]string
	marker            manualUCIStamp
	history           int
}

func refreshMarker(path, id string) bool {
	st, err := os.Lstat(path)
	if err != nil || st.Mode() != 0600 || !validManualBackupID(id) {
		return false
	}
	data, err := readLegacy(path, 32, true)
	return err == nil && string(data) == id
}

func (r *manualRefresh) pinHistory(pending string) error {
	control := r.control.Name()
	entries, err := os.ReadDir(control)
	if err != nil {
		return ErrSnapshot
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == "prepared" || name == pending {
			continue
		}
		path := filepath.Join(control, name)
		if r.files.add(path) != nil {
			return ErrRollbackExists
		}
		switch {
		case strings.HasPrefix(name, ".prepare-"):
			suffix := strings.TrimPrefix(name, ".prepare-")
			if len(suffix) == 0 || len(suffix) > 10 || strings.Trim(suffix, "0123456789") != "" || r.pinDir(path) != nil {
				return ErrManualRefreshInterrupted
			}
		case strings.HasPrefix(name, "retired-"):
			id := strings.TrimPrefix(name, "retired-")
			if id == r.old || !refreshMarker(path, id) {
				return ErrRollbackExists
			}
		case strings.HasPrefix(name, "closed-"):
			record, err := readManualMarker(control, name)
			id := strings.TrimPrefix(filepath.Base(record.KeyDir), "wb-keys-")
			if err != nil || id == r.old || !validManualBackupID(id) || record.KeyDir != filepath.Join(filepath.Dir(control), "wb-keys-"+id) ||
				manualClosedPath(control, record.KeyDir) != path || !refreshMarker(filepath.Join(control, "retired-"+id), id) {
				return ErrRollbackExists
			}
		default:
			return ErrRollbackExists
		}
		r.history++
	}
	return nil
}

func checkRefreshDir(dir string, names []string) error {
	st, err := os.Lstat(dir)
	if err != nil || st.Mode() != os.ModeDir|0700 || !privateDir(dir) {
		return ErrSnapshot
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != len(names) {
		return ErrRollbackExists
	}
	for i, name := range names {
		if entries[i].Name() != name {
			return ErrSnapshot
		}
		f, err := keepFile(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		f.Close()
	}
	return nil
}

func (r *manualRefresh) pinDir(dir string, names ...string) error {
	if _, pinned := r.dirs[dir]; pinned || r.files.add(dir) != nil {
		return ErrSnapshot
	}
	if err := checkRefreshDir(dir, names); err != nil {
		return err
	}
	for _, name := range names {
		if err := r.files.add(filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	if r.dirs == nil {
		r.dirs = make(map[string][]string)
	}
	r.dirs[dir] = slices.Clone(names)
	return nil
}

func (r *manualRefresh) validFiles() bool {
	for dir, names := range r.dirs {
		if checkRefreshDir(dir, names) != nil {
			return false
		}
	}
	return r.files.valid()
}

func (r *manualRefresh) pinLive(etc string, stamps [5]manualUCIStamp) error {
	tree, err := scanManualTree(etc)
	if err != nil {
		return err
	}
	return r.sources.pinSources(etc, tree, stamps)
}

func (r *manualRefresh) pinPair(id string) error {
	base := filepath.Dir(r.control.Name())
	if err := r.pinDir(filepath.Join(base, "wb-archive-"+id), "data.wbk", "uci.wbk"); err != nil {
		return err
	}
	return r.pinDir(filepath.Join(base, "wb-keys-"+id), "services.wbk", "uci.key")
}

func (r *manualRefresh) pinEmpty(id string) error {
	slot, scratch := manualInstallDirs(r.control.Name(), id)
	if err := r.pinDir(slot); err != nil {
		return err
	}
	return r.pinDir(scratch)
}

func (r *manualRefresh) check(next string, staged, published bool) error {
	control := r.control.Name()
	base := filepath.Dir(control)
	if !keepBootSameDir(r.control, true) || !privateDir(base) || !r.files.valid() {
		return ErrSnapshot
	}
	if err := r.sources.checkSources(); err != nil {
		return err
	}
	return r.checkReservation(next, staged, published)
}

func (r *manualRefresh) checkReservation(next string, staged, published bool) error {
	control := r.control.Name()
	base := filepath.Dir(control)
	if !keepBootSameDir(r.control, true) || !privateDir(base) || !r.files.valid() {
		return ErrSnapshot
	}
	for _, name := range []string{ManualStartupPending, "wellboard/.startup-pending"} {
		if !keepMissing(filepath.Join(r.sources.etc, name)) {
			return ErrRollbackExists
		}
	}
	for _, id := range []string{r.old, next} {
		if id != "" && (!keepMissing(filepath.Join(base, "wb-receipt-"+id)) || !keepMissing(filepath.Join(base, "wb-keys-"+id, "journal.wbk")) || !keepMissing(manualClosedPath(control, filepath.Join(base, "wb-keys-"+id)))) {
			return ErrRollbackExists
		}
	}
	n := r.history + 1
	if staged || published {
		n++
	}
	if entries, err := os.ReadDir(control); err != nil || len(entries) != n {
		return ErrRollbackExists
	}
	retired := filepath.Join(control, "retired-"+r.old)
	oldPath := r.prepared.Name()
	if published {
		oldPath = retired
	} else if stamp, err := refreshStamp(oldPath); err != nil || stamp != r.marker || !keepMissing(retired) {
		return ErrSnapshot
	}
	if !keepSameFile(r.prepared, oldPath) || !refreshMarker(oldPath, r.old) {
		return ErrSnapshot
	}
	if !r.validFiles() {
		return ErrSnapshot
	}
	return nil
}

func beginManualRefresh(lock *os.File, etc, id string, plan ManualServicePlan, uci [5]manualUCIStamp) (*manualRefresh, error) {
	if lock == nil || !keepBootSameDir(lock, true) || !plan.Valid() || !plan.Nikki || !validManualBackupID(id) {
		return nil, ErrSnapshot
	}
	archive, key, err := preparedManualPaths(lock.Name(), id)
	if err != nil {
		return nil, err
	}
	prepared, err := keepFile(filepath.Join(lock.Name(), "prepared"))
	if err != nil {
		return nil, err
	}
	r := &manualRefresh{control: lock, prepared: prepared, old: id, files: refreshPins{}}
	ok := false
	defer func() {
		if !ok {
			prepared.Close()
		}
	}()
	if r.marker, err = refreshStamp(prepared.Name()); err != nil {
		return nil, err
	}
	if err := r.pinHistory(""); err != nil {
		return nil, err
	}
	if err := r.pinEmpty(id); err != nil {
		return nil, err
	}
	if err := r.pinPair(id); err != nil {
		return nil, err
	}
	if err := r.pinLive(etc, uci); err != nil {
		return nil, err
	}
	if err := r.check("", false, false); err != nil {
		return nil, err
	}
	if saved, err := savedManualServices(key); err != nil || saved != plan {
		return nil, ErrSnapshot
	}
	if _, err := runManualPair(etc, archive, key, false); err != ErrManualCacheChanged {
		if err == nil {
			err = ErrSnapshot
		}
		return nil, err
	}
	if err := r.check("", false, false); err != nil {
		return nil, err
	}
	ok = true
	return r, nil
}

func (r *manualRefresh) publish(id string, guard func() error, create *bool) error {
	if !validManualBackupID(id) || id == r.old || guard == nil || create == nil || !*create {
		return ErrSnapshot
	}
	control := r.control.Name()
	base := filepath.Dir(control)
	if err := r.pinEmpty(id); err != nil {
		return err
	}
	if err := r.check(id, false, false); err != nil {
		return err
	}
	for _, path := range []string{filepath.Join(base, "wb-archive-"+id), filepath.Join(base, "wb-keys-"+id), base} {
		if sync104(path) != nil {
			return ErrSnapshot
		}
	}
	fd := int(r.control.Fd())
	stage := ".refresh-" + id
	path := filepath.Join(control, stage)
	// Never expose a partial marker in control, including on loss of power.
	f, err := os.CreateTemp(base, ".wb-refresh-*")
	if err != nil {
		return ErrSnapshot
	}
	defer f.Close()
	cleanup := f.Name()
	defer func() {
		if *create && keepBootSameDir(r.control, true) {
			st, e := f.Stat()
			cur, err := os.Lstat(cleanup)
			if e == nil && err == nil && os.SameFile(st, cur) {
				os.Remove(cleanup)
				sync104(filepath.Dir(cleanup))
			}
		}
	}()
	if _, err := f.WriteString(id); err != nil || f.Sync() != nil || !keepSameFile(f, cleanup) ||
		unix.Renameat2(unix.AT_FDCWD, cleanup, fd, stage, unix.RENAME_NOREPLACE) != nil {
		return ErrSnapshot
	}
	cleanup = path
	if r.control.Sync() != nil || sync104(base) != nil {
		return ErrSnapshot
	}
	if err := guard(); err != nil {
		return err
	}
	if err := r.check(id, true, false); err != nil {
		return err
	}
	if !keepSameFile(f, path) || !refreshMarker(path, id) || unix.Renameat2(fd, stage, fd, "prepared", unix.RENAME_EXCHANGE) != nil {
		return ErrSnapshot
	}
	*create = false
	if !keepSameFile(r.prepared, path) || !refreshMarker(path, r.old) || !keepSameFile(f, r.prepared.Name()) ||
		unix.Renameat2(fd, stage, fd, "retired-"+r.old, unix.RENAME_NOREPLACE) != nil || r.control.Sync() != nil {
		return ErrManualBackupUnconfirmed
	}
	if guard() != nil || r.check(id, false, true) != nil || !keepSameFile(f, r.prepared.Name()) {
		return ErrManualBackupUnconfirmed
	}
	if got, e := manualBackupID(control); e != nil || got != id {
		return ErrManualBackupUnconfirmed
	}
	return nil
}
