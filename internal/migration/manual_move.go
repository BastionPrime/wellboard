package migration

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// Only a prefix of this sequence can be parked. Reversing it restores the
// start link last, even if a previous attempt stopped between two renames.
func manualMoveOrder() []string {
	files := make([]string, 0, len(manualProgramFiles))
	for name := range manualProgramFiles {
		files = append(files, name)
	}
	sort.Strings(files)
	order := []string{manualProgramLinks[1], manualProgramLinks[0]}
	order = append(order, files...)
	return append(order, manualProgramDirs...)
}

func manualSlotName(name string) string { return strings.ReplaceAll(name, "/", "+") }

func (m manualProgram) checkMoved(name, path string) error {
	check := func(key, p string) error {
		entry, ok := m[key]
		if !ok {
			return ErrAPKConfigConflict
		}
		uid, gid := entry.uid, entry.gid
		if uid == 0 && gid == 0 {
			uid, gid = uint32(os.Geteuid()), uint32(os.Getegid())
		}
		if exists, err := entry.checkOwner(p, uid, gid); err != nil || !exists {
			return ErrAPKConfigConflict
		}
		return nil
	}
	if !m[name].mode.IsDir() {
		return check(name, path)
	}
	count := 0
	for key := range m {
		if key == name || strings.HasPrefix(key, name+"/") {
			count++
		}
	}
	err := filepath.WalkDir(path, func(p string, entry os.DirEntry, err error) error {
		if err != nil {
			return ErrAPKConfigConflict
		}
		rel, err := filepath.Rel(path, p)
		if err != nil {
			return ErrSnapshot
		}
		count--
		return check(filepath.Join(name, rel), p)
	})
	if err != nil || count != 0 {
		return ErrAPKConfigConflict
	}
	return nil
}

func (m manualProgram) movedCount(root, slot string, order []string) (int, error) {
	if !privateDir(slot) || checkManualProgramBoot(root) != nil {
		return 0, ErrAPKConfigConflict
	}
	list, err := os.ReadDir(slot)
	if err != nil || len(list) > len(order) {
		return 0, ErrAPKConfigConflict
	}
	for i, name := range order {
		live := filepath.Join(root, name)
		held := filepath.Join(slot, manualSlotName(name))
		if !bootDir104(filepath.Dir(live)) {
			return 0, ErrAPKConfigConflict
		}
		present, missing := live, held
		if i < len(list) {
			present, missing = held, live
		}
		if _, err := os.Lstat(missing); !errors.Is(err, os.ErrNotExist) {
			return 0, ErrAPKConfigConflict
		}
		if err := m.checkMoved(name, present); err != nil {
			return 0, err
		}
	}
	return len(list), nil
}

// The caller holds the migration lock and provides a dedicated private slot
// on the same filesystem. Only trusted, externally pinned archives are used.
func moveManualProgram(root, backupDir, slot, programSHA, controllerSHA string, restore bool, stopped func() error) error {
	if stopped == nil || stopped() != nil || !bootDir104(root) || !privateDir(backupDir) || !privateDir(slot) {
		return ErrSnapshot
	}
	if slot == root || backupDir == root || slot == backupDir || strings.HasPrefix(slot, backupDir+"/") || strings.HasPrefix(backupDir, slot+"/") {
		return ErrSnapshot
	}
	for _, dir := range []string{slot, backupDir} {
		rel, err := filepath.Rel(root, dir)
		if err != nil {
			return ErrSnapshot
		}
		if filepath.IsLocal(rel) {
			part, _, _ := strings.Cut(rel, "/")
			if part == "etc" || part == "usr" || part == "www" {
				return ErrSnapshot
			}
		}
	}
	held, err := os.OpenFile(slot, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return ErrSnapshot
	}
	defer held.Close()
	if unix.Flock(int(held.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return ErrSnapshot
	}
	st, err := held.Stat()
	if err != nil {
		return ErrSnapshot
	}
	order := manualMoveOrder()
	rootInfo, err := os.Lstat(root)
	if err != nil {
		return ErrSnapshot
	}
	sameDirs := func() bool {
		if !privateDir(slot) || !bootDir104(root) {
			return false
		}
		current, err := os.Lstat(slot)
		if err != nil || !os.SameFile(st, current) {
			return false
		}
		current, err = os.Lstat(root)
		return err == nil && os.SameFile(rootInfo, current)
	}
	guard := func() bool { return stopped() == nil && sameDirs() }
	return withManualProgram(backupDir, programSHA, controllerSHA, func(m manualProgram, _ []string) error {
		n, err := m.movedCount(root, slot, order)
		if err != nil {
			return err
		}
		writable := func(path string) bool {
			return unix.Faccessat(unix.AT_FDCWD, path, unix.W_OK|unix.X_OK, unix.AT_EACCESS) == nil
		}
		if !writable(slot) {
			return ErrSnapshot
		}
		for i, name := range order {
			dir := filepath.Dir(filepath.Join(root, name))
			if !writable(dir) {
				return ErrSnapshot
			}
			if m[name].mode.IsDir() && ((restore && i < n) || (!restore && i >= n)) {
				source := filepath.Join(root, name)
				if restore {
					source = filepath.Join(slot, manualSlotName(name))
				}
				if !writable(source) {
					return ErrSnapshot
				}
			}
			info, err := os.Lstat(dir)
			if err != nil || info.Sys().(*syscall.Stat_t).Dev != st.Sys().(*syscall.Stat_t).Dev {
				return ErrSnapshot
			}
			if sync104(dir) != nil {
				return ErrSnapshotPublished
			}
		}
		if held.Sync() != nil || sync104(filepath.Dir(slot)) != nil {
			return ErrSnapshotPublished
		}
		for (!restore && n < len(order)) || (restore && n > 0) {
			i := n
			if restore {
				i--
			}
			name := order[i]
			if !guard() || checkManualProgramBoot(root) != nil {
				return ErrSnapshot
			}
			if restore && i <= 1 {
				if actual, e := m.movedCount(root, slot, order); e != nil || actual != n {
					return ErrAPKConfigConflict
				}
			}
			live := filepath.Join(root, name)
			parked := filepath.Join(slot, manualSlotName(name))
			dir := filepath.Dir(live)
			if !bootDir104(dir) {
				return ErrSnapshot
			}
			from, to := live, parked
			if restore {
				from, to = to, from
			}
			if err := m.checkMoved(name, from); err != nil {
				return err
			}
			if !sameDirs() || !bootDir104(dir) {
				return ErrSnapshot
			}
			if unix.Renameat2(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_NOREPLACE) != nil {
				return ErrAPKConfigConflict
			}
			syncBoth := func() error {
				if errors.Join(sync104(dir), held.Sync()) != nil {
					return ErrSnapshotPublished
				}
				return nil
			}
			syncErr := syncBoth()
			if e := m.checkMoved(name, to); e != nil {
				if sameDirs() && bootDir104(dir) && unix.Renameat2(unix.AT_FDCWD, to, unix.AT_FDCWD, from, unix.RENAME_NOREPLACE) == nil {
					syncErr = errors.Join(syncErr, syncBoth())
				}
				return errors.Join(e, syncErr)
			}
			if syncErr != nil {
				return syncErr
			}
			if restore {
				n--
			} else {
				n++
			}
		}
		if !guard() {
			return ErrSnapshot
		}
		if actual, e := m.movedCount(root, slot, order); e != nil || actual != n {
			return ErrAPKConfigConflict
		}
		return nil
	})
}
