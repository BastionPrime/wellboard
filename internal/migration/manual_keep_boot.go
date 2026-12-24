package migration

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

const keepBootReadyName = "ready"
const keepNikkiProof = "keep-nikki.json"

// The indexed APK transaction leaves the original rc.d links in place.
// They become live again when the original init script is restored.
func keepNikkiLinks(live *os.File) ([]byte, error) {
	type link struct {
		Target  string
		Inode   uint64
		Changed unix.Timespec
	}
	var links [2]link
	for i, name := range []string{"S99nikki", "K10nikki"} {
		var st unix.Stat_t
		if err := unix.Fstatat(keepBootFD(live), name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			if err == unix.ENOENT {
				continue
			}
			return nil, ErrAPKConfigConflict
		}
		if st.Mode&unix.S_IFMT != unix.S_IFLNK || st.Uid != uint32(os.Geteuid()) || st.Nlink != 1 {
			return nil, ErrAPKConfigConflict
		}
		var buf [64]byte
		n, err := unix.Readlinkat(keepBootFD(live), name, buf[:])
		if err != nil || n <= 0 || n >= len(buf) || !bootTarget104(name, string(buf[:n])) {
			return nil, ErrAPKConfigConflict
		}
		links[i] = link{string(buf[:n]), uint64(st.Ino), st.Ctim}
	}
	return json.Marshal(links)
}

func keepBootTarget(key string) string { return "../init.d/" + key[3:] }

func keepBootCandidate(key string) bool {
	for _, name := range candidateBootOrder104 {
		if key == name {
			return true
		}
	}
	return false
}

// Include aliases with differently named rc.d entries, even dangling ones.
func keepBootRelated(s string) bool {
	s = strings.ToLower(s)
	return strings.Contains(s, "wellboard") || strings.Contains(s, "nikki")
}

func keepBootScan(etc string, candidates bool) error {
	live := filepath.Join(etc, "rc.d")
	if !bootDir104(etc) || !bootDir104(live) {
		return ErrAPKConfigConflict
	}
	entries, err := os.ReadDir(live)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		key := entry.Name()
		path := filepath.Join(live, key)
		target, _ := os.Readlink(path)
		if candidates && keepBootCandidate(key) && target == keepBootTarget(key) {
			continue
		}
		if (key == "S99nikki" || key == "K10nikki") && bootTarget104(key, target) {
			continue
		}
		resolved, _ := filepath.EvalSymlinks(path)
		if keepBootRelated(key) || keepBootRelated(target) || keepBootRelated(filepath.Base(resolved)) {
			return ErrAPKConfigConflict
		}
	}
	return nil
}

func manualKeepBootReady(etc string) error { return keepBootScan(etc, false) }

func keepBootOpen(path string, private bool) (*os.File, error) {
	if !bootDir104(path) || private && !privateDir(path) {
		return nil, ErrSnapshot
	}
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	if !keepBootSameDir(f, private) {
		f.Close()
		return nil, ErrSnapshot
	}
	return f, nil
}

func keepBootSameDir(f *os.File, private bool) bool {
	if !bootDir104(f.Name()) || private && !privateDir(f.Name()) {
		return false
	}
	a, err := f.Stat()
	b, e := os.Lstat(f.Name())
	return err == nil && e == nil && os.SameFile(a, b)
}

func keepBootFD(f *os.File) int { return int(f.Fd()) }

func keepBootSameFS(a, b *os.File) bool {
	x, err := a.Stat()
	y, e := b.Stat()
	return err == nil && e == nil && x.Sys().(*syscall.Stat_t).Dev == y.Sys().(*syscall.Stat_t).Dev
}

func keepBootLink(dir *os.File, key string) (os.FileInfo, error) {
	path := filepath.Join(dir.Name(), key)
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	target, err := os.Readlink(path)
	if err != nil || target != keepBootTarget(key) || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return nil, ErrAPKConfigConflict
	}
	return st, nil
}

// The private anchors form the manifest. The empty ready directory commits
// the complete set before publication. Inode equality is checked against
// the current anchor, never against inode numbers persisted across reboot.
func keepBootState(etc string, live, parent, held *os.File) (map[string]bool, bool, error) {
	if !keepBootSameDir(live, false) || !keepBootSameDir(parent, true) || !keepBootSameDir(held, true) || !keepBootSameFS(live, held) {
		return nil, false, ErrSnapshot
	}
	if err := keepBootScan(etc, true); err != nil {
		return nil, false, err
	}
	entries, err := os.ReadDir(held.Name())
	if err != nil {
		return nil, false, err
	}
	ready := false
	for _, entry := range entries {
		if entry.Name() == keepBootReadyName {
			p := filepath.Join(held.Name(), entry.Name())
			if !privateDir(p) {
				return nil, false, ErrSnapshot
			}
			items, err := os.ReadDir(p)
			if err != nil || len(items) != 0 {
				return nil, false, ErrSnapshot
			}
			ready = true
		} else if !keepBootCandidate(entry.Name()) {
			return nil, false, ErrAPKConfigConflict
		}
	}
	if ready {
		want, e := readLegacy(filepath.Join(parent.Name(), keepNikkiProof), 1024, true)
		current, err := keepNikkiLinks(live)
		if e != nil || err != nil || string(want) != string(current) {
			return nil, false, ErrAPKConfigConflict
		}
	}
	published := map[string]bool{}
	for _, key := range candidateBootOrder104 {
		a, err := keepBootLink(held, key)
		if err != nil {
			return nil, false, err
		}
		b, err := keepBootLink(live, key)
		if err != nil {
			return nil, false, err
		}
		if a == nil {
			if ready || b != nil {
				return nil, false, ErrAPKConfigConflict
			}
			continue
		}
		want := uint64(1)
		if b != nil {
			if !ready || !os.SameFile(a, b) {
				return nil, false, ErrAPKConfigConflict
			}
			published[key] = true
			want++
		}
		if uint64(a.Sys().(*syscall.Stat_t).Nlink) != want {
			return nil, false, ErrAPKConfigConflict
		}
	}
	return published, ready, nil
}

// All mutating callers hold the migration locks. Revalidate directory identity
// and the whole set after each guard, use directory-relative no-replace calls.
func withKeepBoot(etc, held string, create bool, guard func() error, work func(live, parent, slot *os.File) error) error {
	if filepath.Base(held) != "keep-boot" || !filepath.IsAbs(held) || filepath.Clean(held) != held {
		return ErrSnapshot
	}
	parent, err := keepBootOpen(filepath.Dir(held), true)
	if err != nil {
		return err
	}
	defer parent.Close()
	live, err := keepBootOpen(filepath.Join(etc, "rc.d"), false)
	if err != nil {
		return err
	}
	defer live.Close()
	if !keepBootSameFS(live, parent) {
		return ErrSnapshot
	}
	if create {
		if guard == nil {
			return ErrSnapshot
		}
		if err := guard(); err != nil {
			return err
		}
		if !keepBootSameDir(parent, true) || !keepBootSameDir(live, false) || manualKeepBootReady(etc) != nil {
			return ErrAPKConfigConflict
		}
		if err := unix.Mkdirat(keepBootFD(parent), "keep-boot", 0700); err != nil {
			return err
		}
		if parent.Sync() != nil {
			return ErrSnapshotPublished
		}
	}
	slot, err := keepBootOpen(held, true)
	if err != nil {
		return err
	}
	defer slot.Close()
	return work(live, parent, slot)
}

func stageManualKeepBoot(etc, held string, guard func() error) error {
	return withKeepBoot(etc, held, true, guard, func(live, parent, slot *os.File) error {
		for _, key := range candidateBootOrder104 {
			if err := guard(); err != nil {
				return err
			}
			if _, ready, err := keepBootState(etc, live, parent, slot); err != nil || ready {
				return ErrAPKConfigConflict
			}
			if err := unix.Symlinkat(keepBootTarget(key), keepBootFD(slot), key); err != nil {
				return err
			}
		}
		if slot.Sync() != nil {
			return ErrSnapshotPublished
		}
		if err := guard(); err != nil {
			return err
		}
		if _, ready, err := keepBootState(etc, live, parent, slot); err != nil || ready {
			return ErrAPKConfigConflict
		}
		for _, key := range candidateBootOrder104 {
			if anchor, err := keepBootLink(slot, key); err != nil || anchor == nil {
				return ErrAPKConfigConflict
			}
		}
		links, err := keepNikkiLinks(live)
		if err != nil {
			return err
		}
		if err := write104(filepath.Join(parent.Name(), keepNikkiProof), links); err != nil {
			return err
		}
		if parent.Sync() != nil {
			return ErrSnapshotPublished
		}
		if err := unix.Mkdirat(keepBootFD(slot), keepBootReadyName, 0700); err != nil {
			return err
		}
		if slot.Sync() != nil {
			return ErrSnapshotPublished
		}
		for i, key := range candidateBootOrder104 {
			if err := guard(); err != nil {
				return err
			}
			published, ready, err := keepBootState(etc, live, parent, slot)
			if err != nil || !ready || len(published) != i || published[key] {
				return ErrAPKConfigConflict
			}
			if err := unix.Linkat(keepBootFD(slot), key, keepBootFD(live), key, 0); err != nil {
				return err
			}
			if errors.Join(slot.Sync(), live.Sync()) != nil {
				return ErrSnapshotPublished
			}
		}
		if err := guard(); err != nil {
			return err
		}
		published, ready, err := keepBootState(etc, live, parent, slot)
		if err != nil || !ready || len(published) != len(candidateBootOrder104) {
			return ErrAPKConfigConflict
		}
		return nil
	})
}

func checkManualKeepBoot(etc, held string) error {
	return withKeepBoot(etc, held, false, nil, func(live, parent, slot *os.File) error {
		published, ready, err := keepBootState(etc, live, parent, slot)
		if err != nil || !ready || len(published) != len(candidateBootOrder104) {
			return ErrAPKConfigConflict
		}
		return nil
	})
}

func undoManualKeepBoot(etc, held string, guard func() error) error {
	if _, err := os.Lstat(held); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if guard == nil {
		return ErrSnapshot
	}
	return withKeepBoot(etc, held, false, nil, func(live, parent, slot *os.File) error {
		for i := len(candidateBootOrder104) - 1; i >= 0; i-- {
			if err := guard(); err != nil {
				return err
			}
			published, _, err := keepBootState(etc, live, parent, slot)
			if err != nil {
				return err
			}
			key := candidateBootOrder104[i]
			if !published[key] {
				continue
			}
			if err := unix.Unlinkat(keepBootFD(live), key, 0); err != nil {
				return err
			}
			if errors.Join(live.Sync(), slot.Sync()) != nil {
				return ErrSnapshotPublished
			}
		}
		if err := guard(); err != nil {
			return err
		}
		published, _, err := keepBootState(etc, live, parent, slot)
		if err != nil || len(published) != 0 {
			return ErrAPKConfigConflict
		}
		return errors.Join(live.Sync(), slot.Sync())
	})
}
