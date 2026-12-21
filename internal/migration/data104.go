package migration

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

func dataDigest104(dir string) (string, error) {
	if !privateDir(dir) {
		return "", ErrSnapshot
	}
	h := sha256.New()
	remaining := int64(32 << 20)
	count := 0
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return ErrSnapshot
		}
		st, err := entry.Info()
		if err != nil {
			return ErrSnapshot
		}
		stat := st.Sys().(*syscall.Stat_t)
		if stat.Uid != uint32(os.Geteuid()) || st.Mode().Perm()&0022 != 0 || st.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
			return ErrSnapshot
		}
		if path == dir {
			return nil
		}
		count++
		if count > 2048 {
			return ErrSnapshot
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil || rel == receipt104 || rel == ".startup-pending" {
			return ErrSnapshot
		}
		fmt.Fprintf(h, "%q:%o:%d:", rel, st.Mode(), stat.Gid)
		if entry.IsDir() {
			return nil
		}
		if !st.Mode().IsRegular() || stat.Nlink != 1 || st.Size() > remaining {
			return ErrSnapshot
		}
		f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return ErrSnapshot
		}
		defer f.Close()
		opened, err := f.Stat()
		if err != nil || !os.SameFile(st, opened) {
			return ErrSnapshot
		}
		fmt.Fprintf(h, "%d:", st.Size())
		n, err := io.Copy(h, io.LimitReader(f, st.Size()+1))
		if err != nil || n != st.Size() {
			return ErrSnapshot
		}
		after, err := os.Lstat(path)
		if err != nil || !os.SameFile(st, after) || after.Sys().(*syscall.Stat_t).Ctim != stat.Ctim {
			return ErrSnapshot
		}
		remaining -= n
		return nil
	})
	if err != nil {
		return "", ErrSnapshot
	}
	if count == 0 {
		return "empty", nil
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func saveDataState104(etc, slot string) error {
	digest, err := dataDigest104(filepath.Join(etc, "wellboard"))
	if err != nil {
		return err
	}
	return write104(filepath.Join(slot, "data.sha256"), []byte(digest))
}

func checkDataState104(etc string, create bool) error {
	slot := filepath.Join(etc, ".wellboard-uci104")
	if !bootDir104(etc) || !privateDir(slot) {
		return ErrAPKConfigConflict
	}
	expected, err := readLegacy(filepath.Join(slot, "data.sha256"), 64, true)
	if err != nil {
		return ErrAPKConfigConflict
	}
	dir := filepath.Join(etc, "wellboard")
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) && create && string(expected) == "empty" {
		if os.Mkdir(dir, 0700) != nil {
			return ErrAPKConfigConflict
		}
		if sync104(dir) != nil || sync104(etc) != nil {
			return ErrSnapshotPublished
		}
	}
	return matchData104(dir, string(expected))
}

func matchData104(dir, expected string) error {
	actual, err := dataDigest104(dir)
	if err != nil || actual != expected {
		return ErrAPKConfigConflict
	}
	return nil
}

func candidateData104(etc string, off func() error) error {
	if checkDataState104(etc, false) == nil {
		return nil
	}
	live := filepath.Join(etc, "wellboard")
	parent, slot, err := lock104(live)
	if err != nil {
		return err
	}
	defer parent.Close()
	snapshot := filepath.Join(etc, ".wellboard-uci104")
	data := filepath.Join(slot, "data")
	if !privateDir(snapshot) || !privateDir(slot) || !privateDir(data) {
		return ErrAPKConfigConflict
	}
	expected, err := readLegacy(filepath.Join(snapshot, "data.sha256"), 64, true)
	if err != nil || len(expected) != 64 || matchData104(data, string(expected)) != nil {
		return ErrAPKConfigConflict
	}
	if err := checkRevert104(live, slot); err != nil {
		return err
	}
	if off == nil {
		return nil
	}
	if off() != nil || CheckCandidateUCI104(etc) != nil || checkRevert104(live, slot) != nil || matchData104(data, string(expected)) != nil {
		return ErrAPKConfigConflict
	}
	if err := exchange104(parent, slot); err != nil {
		return err
	}
	return checkDataState104(etc, false)
}
