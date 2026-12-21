package migration

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

var candidateBootOrder104 = []string{"S18wellboard", "S99wellboard-core", "K88wellboard-core", "K89wellboard"}

// A retry may see a prefix of the four links already moved. Never infer a
// partial installation from missing links alone.
func candidateBootState104(etc string) (int, error) {
	slot := filepath.Join(etc, ".wellboard-uci104")
	original, err := bootManifest104(slot)
	if err != nil {
		return 0, err
	}
	old, err := bootScan104(filepath.Join(slot, "boot"))
	if err != nil || !maps.Equal(original, old) {
		return 0, ErrAPKConfigConflict
	}
	live, held := filepath.Join(etc, "rc.d"), filepath.Join(slot, "candidate-boot")
	if !bootDir104(live) {
		return 0, ErrAPKConfigConflict
	}
	_, err = os.Lstat(held)
	exists := err == nil
	if exists && !privateDir(held) || !exists && !errors.Is(err, os.ErrNotExist) {
		return 0, ErrAPKConfigConflict
	}
	seen := map[string]bool{}
	for _, dir := range []string{live, held} {
		if dir == held && !exists {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return 0, ErrAPKConfigConflict
		}
		for _, entry := range entries {
			key := entry.Name()
			path := filepath.Join(dir, key)
			target, _ := os.Readlink(path)
			if dir == live && !strings.Contains(key, "wellboard") && !strings.Contains(key, "nikki") && !strings.Contains(target, "/init.d/wellboard") && !strings.Contains(target, "/init.d/nikki") {
				continue
			}
			valid := false
			for _, allowed := range candidateBootOrder104 {
				if key == allowed && target == "../init.d/"+allowed[3:] {
					valid = true
					break
				}
			}
			st, err := os.Lstat(path)
			if err != nil || !valid || st.Mode()&os.ModeSymlink == 0 {
				return 0, ErrAPKConfigConflict
			}
			stat := st.Sys().(*syscall.Stat_t)
			if stat.Uid != uint32(os.Geteuid()) || stat.Nlink != 1 {
				return 0, ErrAPKConfigConflict
			}
			if _, duplicate := seen[key]; duplicate {
				return 0, ErrAPKConfigConflict
			}
			seen[key] = dir == held
		}
	}
	if !exists && len(seen) == 0 {
		return -1, nil
	}
	if len(seen) != len(candidateBootOrder104) {
		return 0, ErrAPKConfigConflict
	}
	moved := 0
	for i, key := range candidateBootOrder104 {
		if seen[key] {
			if i != moved {
				return 0, ErrAPKConfigConflict
			}
			moved++
		}
	}
	return moved, nil
}

func parkCandidateBoot104(etc string, off func() error) error {
	if off == nil {
		return ErrAPKConfigConflict
	}
	slot := filepath.Join(etc, ".wellboard-uci104")
	held := filepath.Join(slot, "candidate-boot")
	live := filepath.Join(etc, "rc.d")
	moved, err := candidateBootState104(etc)
	if err != nil {
		return err
	}
	if moved < 0 {
		return nil
	}
	for ; moved < len(candidateBootOrder104); moved++ {
		if off() != nil {
			return ErrAPKConfigConflict
		}
		if current, err := candidateBootState104(etc); err != nil || current != moved {
			return ErrAPKConfigConflict
		}
		if moved == 0 && !privateDir(held) {
			if os.Mkdir(held, 0700) != nil || sync104(slot) != nil {
				return ErrSnapshotPublished
			}
		}
		key := candidateBootOrder104[moved]
		if unix.Renameat2(unix.AT_FDCWD, filepath.Join(live, key), unix.AT_FDCWD, filepath.Join(held, key), unix.RENAME_NOREPLACE) != nil {
			return ErrAPKConfigConflict
		}
		if errors.Join(sync104(held), sync104(live)) != nil {
			return ErrSnapshotPublished
		}
	}
	if current, err := candidateBootState104(etc); err != nil || current != len(candidateBootOrder104) {
		return ErrAPKConfigConflict
	}
	return nil
}

func enableCandidateBoot104(etc string, guard func() error) error {
	if guard == nil {
		return ErrAPKConfigConflict
	}
	slot := filepath.Join(etc, ".wellboard-uci104")
	live, held := filepath.Join(etc, "rc.d"), filepath.Join(slot, "candidate-boot")
	moved, err := candidateBootState104(etc)
	if err != nil {
		return err
	}
	if moved < 0 {
		tmp, err := os.MkdirTemp(slot, ".boot-new-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		for _, key := range candidateBootOrder104 {
			if err := os.Symlink("../init.d/"+key[3:], filepath.Join(tmp, key)); err != nil {
				return err
			}
		}
		if sync104(tmp) != nil || guard() != nil {
			return ErrAPKConfigConflict
		}
		if unix.Renameat2(unix.AT_FDCWD, tmp, unix.AT_FDCWD, held, unix.RENAME_NOREPLACE) != nil || sync104(slot) != nil {
			return ErrSnapshotPublished
		}
		moved = len(candidateBootOrder104)
	}
	for ; moved > 0; moved-- {
		if guard() != nil {
			return ErrAPKConfigConflict
		}
		if got, err := candidateBootState104(etc); err != nil || got != moved {
			return ErrAPKConfigConflict
		}
		key := candidateBootOrder104[moved-1]
		if unix.Renameat2(unix.AT_FDCWD, filepath.Join(held, key), unix.AT_FDCWD, filepath.Join(live, key), unix.RENAME_NOREPLACE) != nil {
			return ErrAPKConfigConflict
		}
		if errors.Join(sync104(held), sync104(live)) != nil {
			return ErrSnapshotPublished
		}
	}
	if got, err := candidateBootState104(etc); err != nil || got != 0 {
		return ErrAPKConfigConflict
	}
	return guard()
}

func EnableCandidateBoot104(guard func() error) error {
	if guard == nil || CheckCandidatePlan104(guard) != nil {
		return ErrAPKConfigConflict
	}
	return enableCandidateBoot104("/etc", guard)
}
