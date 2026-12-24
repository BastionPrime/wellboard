package migration

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

func RestoreManualOffline(archiveDir, keyDir, scratch string) (ManualPairReport, error) {
	if !manualLocalDirs(archiveDir, keyDir) || filepath.Clean(scratch) != scratch || filepath.Dir(scratch) != "/tmp" || !strings.HasPrefix(filepath.Base(scratch), "wb-restore-") || !privateDir(scratch) {
		return ManualPairReport{}, ErrSnapshot
	}
	var fs unix.Statfs_t
	if unix.Statfs(scratch, &fs) != nil || fs.Type != unix.TMPFS_MAGIC {
		return ManualPairReport{}, ErrSnapshot
	}
	return restoreManualPair(archiveDir, keyDir, filepath.Join(scratch, "restored"))
}

func restoreManualPair(archiveDir, keyDir, dest string) (result ManualPairReport, resultErr error) {
	var empty ManualPairReport
	parent := filepath.Dir(dest)
	if !manualUCIOutput(dest) || dest == "/etc" || strings.HasPrefix(dest, "/etc/") {
		return empty, ErrSnapshot
	}
	dirs := []string{archiveDir, keyDir, parent}
	for i, dir := range dirs {
		if !privateDir(dir) {
			return empty, ErrSnapshot
		}
		st, err := os.Lstat(dir)
		if err != nil {
			return empty, ErrSnapshot
		}
		for _, other := range dirs[:i] {
			otherStat, err := os.Lstat(other)
			if err != nil || os.SameFile(st, otherStat) || strings.HasPrefix(dir, other+"/") || strings.HasPrefix(other, dir+"/") {
				return empty, ErrSnapshot
			}
		}
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		return empty, ErrSnapshot
	}
	lock, err := os.Open(archiveDir)
	if err != nil {
		return empty, ErrSnapshot
	}
	defer lock.Close()
	if unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return empty, ErrSnapshot
	}
	key, err := manualKey(filepath.Join(keyDir, "uci.key"))
	if err != nil {
		return empty, err
	}
	defer clear(key)
	tmp, err := os.MkdirTemp(parent, ".manual-pair-*")
	if err != nil {
		return empty, ErrSnapshot
	}
	defer func() {
		if os.RemoveAll(tmp) != nil {
			if result.RestoreVerified {
				resultErr = ErrSnapshotPublished
			} else {
				resultErr = errors.Join(resultErr, ErrSnapshot)
			}
			result = empty
		}
	}()
	dataKey, err := manualDataKey(archiveDir, key)
	if err != nil {
		return empty, err
	}
	defer clear(dataKey)
	root := filepath.Join(tmp, "offline")
	if err := restoreManualTree(filepath.Join(archiveDir, "data.wbk"), root, dataKey); err != nil {
		return empty, err
	}
	config := filepath.Join(root, "config")
	if err := restoreManualUCI(filepath.Join(archiveDir, "uci.wbk"), config, key); err != nil {
		return empty, err
	}
	uci, err := collectManualUCI(config)
	defer clearBundle104(uci)
	if err != nil {
		return empty, err
	}
	tree, err := scanManualTree(root)
	if err != nil {
		return empty, err
	}
	if !sameManualPair(archiveDir, keyDir, dataKey) {
		return empty, ErrSnapshot
	}
	if sync104(root) != nil || unix.Renameat2(unix.AT_FDCWD, root, unix.AT_FDCWD, dest, unix.RENAME_NOREPLACE) != nil {
		return empty, ErrSnapshot
	}
	if sync104(parent) != nil {
		return empty, ErrSnapshotPublished
	}
	return manualPairReport(tree, len(uci.Secrets)), nil
}
