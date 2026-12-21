package migration

import (
	"bytes"
	_ "embed"
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

//go:embed wb-migrate104.init
var watchInit104 []byte

const WatchService104 = "wb-migrate104"

func watchFiles104(etc string, install bool) error {
	initDir, bootDir := filepath.Join(etc, "init.d"), filepath.Join(etc, "rc.d")
	if !bootDir104(etc) || !bootDir104(initDir) || !bootDir104(bootDir) {
		return ErrAPKConfigConflict
	}
	script, link := filepath.Join(initDir, WatchService104), filepath.Join(bootDir, "S17"+WatchService104)
	target := "../init.d/" + WatchService104
	st, linkErr := os.Lstat(link)
	if linkErr == nil {
		dest, err := os.Readlink(link)
		stat := st.Sys().(*syscall.Stat_t)
		if err != nil || dest != target || stat.Uid != uint32(os.Geteuid()) || stat.Nlink != 1 {
			return ErrAPKConfigConflict
		}
	} else if !install || !errors.Is(linkErr, os.ErrNotExist) {
		return ErrAPKConfigConflict
	}
	if _, err := os.Lstat(script); errors.Is(err, os.ErrNotExist) && install && linkErr != nil {
		temp, err := os.MkdirTemp(initDir, ".wb-guard-")
		if err != nil {
			return ErrSnapshot
		}
		defer os.RemoveAll(temp)
		file := filepath.Join(temp, "init")
		if write104(file, watchInit104) != nil || os.Chmod(file, 0755) != nil || sync104(file) != nil || unix.Renameat2(unix.AT_FDCWD, file, unix.AT_FDCWD, script, unix.RENAME_NOREPLACE) != nil {
			return ErrSnapshot
		}
	}
	st, err := os.Lstat(script)
	if err != nil || st.Mode() != 0755 {
		return ErrAPKConfigConflict
	}
	data, err := readLegacy(script, 4096, false)
	if err != nil || !bytes.Equal(data, watchInit104) {
		return ErrAPKConfigConflict
	}
	if !install {
		return nil
	}
	if sync104(initDir) != nil {
		return ErrSnapshotPublished
	}
	if linkErr != nil && os.Symlink(target, link) != nil {
		return ErrAPKConfigConflict
	}
	if sync104(bootDir) != nil {
		return ErrSnapshotPublished
	}
	return watchFiles104(etc, false)
}

func InstallWatch104() error {
	if VerifyRecovery104() != nil || VerifyCandidateKit104() != nil || CheckRecoveryBaseline104() != nil {
		return ErrAPKKit
	}
	if _, err := os.Lstat(systemTrial104().slot); !errors.Is(err, os.ErrNotExist) {
		return ErrRollbackExists
	}
	return watchFiles104("/etc", true)
}

func WatchState104() (string, error) {
	return systemTrial104().status()
}

func CheckWatch104() error { return watchFiles104("/etc", false) }
