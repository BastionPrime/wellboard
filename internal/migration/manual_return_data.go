package migration

import (
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/wellboard/wellboard/internal/store"
	"golang.org/x/sys/unix"
)

// nikki-2026.10.10-r1.apk: all 19 paths, permissions, sizes and file hashes.
const manualFactoryNikkiTree = "858a71a0ab9ffff7bdabf4f2181cf4ee9160abd1c9cfe20b62bbfb4d2d887fab"

func manualReturnDigest(tree manualTree) string {
	if len(tree) == 0 {
		return ""
	}
	data, err := json.Marshal(tree)
	if err != nil {
		return "invalid"
	}
	return store.Digest(data)
}

func manualReturnRoot(parent *os.File, name string) (string, error) {
	var st unix.Stat_t
	if err := unix.Fstatat(int(parent.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW); errors.Is(err, unix.ENOENT) {
		return "", nil
	} else if err != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return "", ErrManualTreeChanged
	}
	tree := manualTree{}
	left := int64(manualTreeBytes)
	if err := tree.visit(parent, name, name, &left); err != nil {
		return "", err
	}
	return manualReturnDigest(tree), nil
}

func manualReturnSlot(slot string) (bool, error) {
	if _, err := os.Lstat(slot); errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if !privateDir(slot) {
		return false, ErrManualTreeChanged
	}
	f, err := os.OpenFile(slot, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return false, ErrSnapshot
	}
	defer f.Close()
	names, err := f.Readdirnames(2)
	if err != nil && !errors.Is(err, io.EOF) || len(names) > 1 || len(names) == 1 && names[0] != "nikki" {
		return false, ErrManualTreeChanged
	}
	if len(names) == 0 {
		return false, nil
	}
	digest, err := manualReturnRoot(f, "nikki")
	if err != nil || digest != manualFactoryNikkiTree {
		return false, ErrManualTreeChanged
	}
	if f.Sync() != nil {
		return false, ErrSnapshotPublished
	}
	return true, nil
}

func parkManualFactory(root *os.File, slot string, guard func() bool) error {
	if guard == nil || !guard() {
		return ErrSnapshot
	}
	if err := os.Mkdir(slot, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return ErrSnapshot
	}
	if parked, err := manualReturnSlot(slot); err != nil || parked {
		return ErrManualTreeChanged
	}
	f, err := os.OpenFile(slot, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return ErrSnapshot
	}
	defer f.Close()
	if root.Sync() != nil || !guard() || !keepBootSameDir(f, true) || !keepBootSameFS(root, f) {
		return ErrSnapshot
	}
	src, dst := int(root.Fd()), int(f.Fd())
	if unix.Renameat2(src, "nikki", dst, "nikki", unix.RENAME_NOREPLACE) != nil {
		return ErrManualTreeChanged
	}
	syncBoth := func() error {
		if errors.Join(root.Sync(), f.Sync()) != nil {
			return ErrSnapshotPublished
		}
		return nil
	}
	syncErr := syncBoth()
	if !keepBootSameDir(f, true) || !keepBootSameDir(root, false) {
		return ErrSnapshotPublished
	}
	if digest, err := manualReturnRoot(f, "nikki"); err != nil || digest != manualFactoryNikkiTree {
		// Preserve a racing edit even if the directory sync failed.
		if unix.Renameat2(dst, "nikki", src, "nikki", unix.RENAME_NOREPLACE) == nil {
			syncErr = errors.Join(syncErr, syncBoth())
		}
		return errors.Join(ErrManualTreeChanged, syncErr)
	}
	return syncErr
}

// Caller holds the migration lock and keeps services stopped. Scratch is a
// private sibling on the same filesystem, not the offline tmpfs export.
func returnManualData(etc, archiveDir, keyDir, scratch string, stopped func() error) error {
	if stopped == nil || !manualUCIDir(etc) || stopped() != nil {
		return ErrSnapshot
	}
	for i, path := range []string{archiveDir, keyDir, scratch} {
		if !privateDir(path) {
			return ErrSnapshot
		}
		for _, other := range []string{etc, archiveDir, keyDir}[:i+1] {
			if path == other || strings.HasPrefix(path, other+"/") || strings.HasPrefix(other, path+"/") {
				return ErrSnapshot
			}
		}
	}
	root, err := os.OpenFile(etc, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return ErrSnapshot
	}
	defer root.Close()
	if unix.Flock(int(root.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return ErrSnapshot
	}
	held, err := root.Stat()
	if err != nil {
		return ErrSnapshot
	}
	space, err := os.Lstat(scratch)
	if err != nil || held.Sys().(*syscall.Stat_t).Dev != space.Sys().(*syscall.Stat_t).Dev {
		return ErrSnapshot
	}
	guard := func() bool {
		if stopped() != nil || !manualUCIDir(etc) {
			return false
		}
		now, err := os.Lstat(etc)
		return err == nil && os.SameFile(held, now)
	}
	lock, err := os.Open(archiveDir)
	if err != nil {
		return ErrSnapshot
	}
	defer lock.Close()
	if unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return ErrSnapshot
	}
	key, err := manualKey(filepath.Join(keyDir, "uci.key"))
	if err != nil {
		return err
	}
	defer clear(key)
	dataKey, err := manualDataKey(archiveDir, key)
	if err != nil {
		return err
	}
	defer clear(dataKey)
	change, err := returnShutdown(etc, archiveDir, keyDir, scratch)
	if err != nil {
		return err
	}
	// The name binds a fully staged tree to this UCI/data pair across restarts.
	stage := manualDataStage(scratch, dataKey)
	bundle, err := openManualUCI(filepath.Join(archiveDir, "uci.wbk"), key)
	if err != nil {
		return err
	}
	defer clearBundle104(bundle)
	if _, err := manualUCIManifest(bundle); err != nil {
		return err
	}
	if !guard() {
		return ErrSnapshot
	}
	_, slot := manualFactorySlots(etc, archiveDir)
	parked, err := manualReturnSlot(slot)
	if err != nil {
		return err
	}
	if parked && root.Sync() != nil {
		return ErrSnapshotPublished
	}
	names := []string{"nikki", "wellboard"}
	target := map[string]string{}
	before := map[string]string{}
	var want manualTree
	selectRoots := func(manifest manualTree) (map[string]bool, error) {
		want = manifest
		needed := map[string]bool{}
		for _, name := range names {
			part := manualTree{}
			for path, item := range want {
				if path == name || strings.HasPrefix(path, name+"/") {
					part[path] = item
				}
			}
			target[name] = manualReturnDigest(part)
			cur, err := manualReturnRoot(root, name)
			if err != nil {
				return nil, err
			}
			if cur == target[name] {
				// A reinstalled factory tree may match the parked original exactly.
				if name != "nikki" || cur != manualFactoryNikkiTree || parked {
					continue
				}
				if _, e := os.Lstat(filepath.Join(stage, name)); errors.Is(e, os.ErrNotExist) {
					continue
				} else if e != nil || !privateDir(stage) {
					return nil, ErrManualTreeChanged
				}
			}
			if cur != "" && (name != "nikki" || parked || cur != manualFactoryNikkiTree) {
				return nil, ErrManualTreeChanged
			}
			before[name] = cur
			needed[name] = true
		}
		return needed, nil
	}
	if err := processStoppedTree(filepath.Join(archiveDir, "data.wbk"), stage, dataKey, selectRoots, false, change); err != nil {
		return err
	}
	if !sameManualPair(archiveDir, keyDir, dataKey) {
		return ErrSnapshot
	}
	staged, err := os.OpenFile(stage, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return ErrSnapshot
	}
	defer staged.Close()
	for _, name := range names {
		cur, needed := before[name]
		if !needed {
			continue
		}
		if !guard() {
			return ErrSnapshot
		}
		if digest, err := manualReturnRoot(staged, name); err != nil || digest != target[name] {
			return ErrSnapshot
		}
		if digest, err := manualReturnRoot(root, name); err != nil || digest != cur {
			return ErrManualTreeChanged
		}
		if cur != "" {
			if err := parkManualFactory(root, slot, guard); err != nil {
				return err
			}
			parked = true
		}
		if !guard() {
			return ErrSnapshot
		}
		if ok, err := manualReturnSlot(slot); err != nil || ok != parked {
			return errors.Join(err, ErrManualTreeChanged)
		}
		if unix.Renameat2(int(staged.Fd()), name, int(root.Fd()), name, unix.RENAME_NOREPLACE) != nil {
			return ErrManualTreeChanged
		}
		if errors.Join(root.Sync(), staged.Sync()) != nil {
			return ErrSnapshotPublished
		}
	}
	if !guard() {
		return ErrSnapshot
	}
	got, err := scanManualTree(etc)
	if err != nil || !maps.Equal(got, want) || !sameManualPair(archiveDir, keyDir, dataKey) {
		return ErrManualTreeChanged
	}
	if ok, err := manualReturnSlot(slot); err != nil || ok != parked {
		return errors.Join(err, ErrManualTreeChanged)
	}
	if root.Sync() != nil || staged.Sync() != nil {
		return ErrSnapshotPublished
	}
	heldStage, err := staged.Stat()
	if err != nil {
		return ErrSnapshot
	}
	current, err := os.Lstat(stage)
	if err != nil || !os.SameFile(heldStage, current) || unix.Rmdir(stage) != nil {
		return ErrManualTreeChanged
	}
	if sync104(scratch) != nil {
		return ErrSnapshotPublished
	}
	return nil
}
