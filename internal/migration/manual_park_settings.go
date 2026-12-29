package migration

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"github.com/wellboard/wellboard/internal/store"
	"golang.org/x/sys/unix"
)

func parkActiveSettings(control string, record manualActive, j manualJournal, check func() error) error {
	if check == nil || check() != nil {
		return ErrSnapshot
	}
	saved, err := readManualJournal(record.KeyDir)
	if err != nil || saved != j || !manualReceiptPath(j.Root, control, j.Receipt, j.Backup, j.Archive, j.Scratch, j.Kit, j.Slot, record.KeyDir) {
		return ErrSnapshot
	}
	etc := filepath.Join(j.Root, "etc")
	config := filepath.Join(etc, "config")
	if !manualUCIDir(etc) || !manualUCIDir(config) || !privateDir(j.Scratch) {
		return ErrSnapshot
	}
	if entries, e := os.ReadDir(j.Scratch); e != nil || len(entries) != 0 {
		return ErrSnapshot
	}
	dirs := map[string]*os.File{}
	defer func() {
		for _, f := range dirs {
			f.Close()
		}
	}()
	acquire := func(path string) error {
		f, err := os.OpenFile(path, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
		if err != nil {
			return ErrSnapshot
		}
		dirs[path] = f
		if unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
			return ErrRollbackExists
		}
		return nil
	}
	for _, dir := range []string{etc, config, j.Scratch} {
		if err := acquire(dir); err != nil {
			return err
		}
	}
	guard := func() error {
		if err := check(); err != nil {
			return err
		}
		current, err := currentManualRecord(control)
		if err != nil || current != record {
			return ErrSnapshot
		}
		for path, f := range dirs {
			held, e := f.Stat()
			if e != nil {
				return ErrSnapshot
			}
			live, e := os.Lstat(path)
			if e != nil || !os.SameFile(held, live) || !manualUCIDir(path) || path != etc && path != config && !privateDir(path) {
				return ErrSnapshot
			}
		}
		return nil
	}
	verify := func() error {
		if err := guard(); err != nil {
			return err
		}
		if entries, e := os.ReadDir(j.Slot); e != nil || len(entries) != len(manualMoveOrder()) {
			return ErrSnapshot
		}
		report, err := InspectManualJournal(record.KeyDir)
		if err != nil {
			return err
		}
		if report.PackagePhase != "original" {
			return ErrAPKInventory
		}
		return guard()
	}
	if err := verify(); err != nil {
		return err
	}
	key, err := manualKey(filepath.Join(record.KeyDir, "uci.key"))
	if err != nil {
		return err
	}
	defer clear(key)
	binding, err := manualDataKey(j.Archive, key)
	if err != nil {
		return err
	}
	defer clear(binding)
	bundle, err := openManualUCI(filepath.Join(j.Archive, "uci.wbk"), key)
	if err != nil {
		return err
	}
	defer clearBundle104(bundle)
	manifest, err := manualUCIManifest(bundle)
	if err != nil || !matchManualUCI(config, bundle) {
		return ErrManualUCIChanged
	}
	var tree manualTree
	change, err := readShutdown(j, record.KeyDir)
	if err != nil {
		return err
	}
	if report, e := checkManualPairWith(etc, j.Archive, record.KeyDir, false, manualPairRules{change: change, verified: &tree}); e != nil || !report.RestoreVerified {
		return ErrManualTreeChanged
	}
	if !sameManualPair(j.Archive, record.KeyDir, binding) {
		return ErrSnapshot
	}
	stage := manualDataStage(j.Scratch, binding)
	uci := manualConfigStage(j.Scratch, binding)
	if err := verify(); err != nil {
		return err
	}
	for _, path := range []string{stage, uci} {
		if os.Mkdir(path, 0700) != nil {
			return ErrSnapshot
		}
		if err := acquire(path); err != nil {
			return err
		}
		if dirs[path].Sync() != nil || dirs[j.Scratch].Sync() != nil {
			return ErrSnapshotPublished
		}
	}
	move := func(parent, to, name string, valid func(*os.File) bool) error {
		if err := guard(); err != nil {
			return err
		}
		from, dest := dirs[parent], dirs[to]
		if !valid(from) {
			return ErrSnapshot
		}
		if err := guard(); err != nil {
			return err
		}
		if unix.Renameat2(int(from.Fd()), name, int(dest.Fd()), name, unix.RENAME_NOREPLACE) != nil {
			return ErrAPKConfigConflict
		}
		syncErr := errors.Join(from.Sync(), dest.Sync())
		if !valid(dest) {
			// Preserve a racing edit in its original location only if the name is still free.
			if unix.Renameat2(int(dest.Fd()), name, int(from.Fd()), name, unix.RENAME_NOREPLACE) == nil {
				syncErr = errors.Join(syncErr, from.Sync(), dest.Sync())
			}
			return errors.Join(ErrSnapshotPublished, ErrManualTreeChanged, syncErr)
		}
		if syncErr != nil {
			return ErrSnapshotPublished
		}
		return guard()
	}
	for _, name := range []string{"nikki", "wellboard"} {
		part := manualTree{}
		for path, item := range tree {
			if path == name || strings.HasPrefix(path, name+"/") {
				part[path] = item
			}
		}
		digest := manualReturnDigest(part)
		if err := move(etc, stage, name, func(dir *os.File) bool {
			got, e := manualReturnRoot(dir, name)
			return e == nil && got != "" && got == digest
		}); err != nil {
			return err
		}
	}
	for _, name := range manualUCINames() {
		want, ok := manifest[name]
		if !ok {
			continue
		}
		if err := move(config, uci, name, func(dir *os.File) bool {
			state, e := manualReturnState(filepath.Join(dir.Name(), name))
			return e == nil && state == want
		}); err != nil {
			return err
		}
	}
	if !matchManualUCI(uci, bundle) {
		return ErrManualUCIChanged
	}
	for _, name := range manualUCINames() {
		if _, e := os.Lstat(filepath.Join(config, name)); !errors.Is(e, os.ErrNotExist) {
			return ErrManualUCIChanged
		}
	}
	for _, name := range []string{"nikki", "wellboard"} {
		if _, e := os.Lstat(filepath.Join(etc, name)); !errors.Is(e, os.ErrNotExist) {
			return ErrManualTreeChanged
		}
	}
	if got, e := scanManualTree(stage); e != nil || !maps.Equal(got, tree) {
		return ErrManualTreeChanged
	}
	return verify()
}

func manualDataStage(scratch string, binding []byte) string {
	return filepath.Join(scratch, ".wb-return-"+store.Digest(binding))
}
func manualConfigStage(scratch string, binding []byte) string {
	return filepath.Join(scratch, ".wb-uci-"+store.Digest(binding))
}
