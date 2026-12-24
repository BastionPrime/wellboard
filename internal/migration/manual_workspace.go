package migration

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const manualWorkspaceName = "wb-recovery"

func manualWorkspace(home string, create bool) (string, error) {
	if !bootDir104(home) || home == "/" {
		return "", ErrSnapshot
	}
	info, err := os.Lstat(home)
	if err != nil || (info.Mode().Perm() != 0700 && info.Mode().Perm() != 0750) {
		return "", ErrSnapshot
	}
	if _, err := os.Lstat(filepath.Join(home, "wb-recovery-control")); !errors.Is(err, os.ErrNotExist) {
		return "", ErrRollbackExists
	}
	base := filepath.Join(home, manualWorkspaceName)
	control := filepath.Join(base, "control")
	for _, path := range []string{base, control} {
		if create {
			if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
				return "", ErrSnapshot
			}
		}
		if !privateDir(path) {
			return "", ErrSnapshot
		}
		if create && sync104(filepath.Dir(path)) != nil {
			return "", ErrSnapshotPublished
		}
	}
	return control, nil
}

func manualBackupPath(home, dir string) bool {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || !strings.HasPrefix(filepath.Base(dir), "wb-") {
		return false
	}
	if filepath.Dir(dir) == home {
		return filepath.Base(dir) != manualWorkspaceName && filepath.Base(dir) != "wb-recovery-control"
	}
	if filepath.Dir(dir) != filepath.Join(home, manualWorkspaceName) {
		return false
	}
	_, err := manualWorkspace(home, false)
	return err == nil
}
