package migration

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
)

// The caller holds the migration lock and provides a guarded, repeatable
// package transaction. Never publish the original boot links on a failed step.
func rollbackManualInstall(root, backupDir, slot, programSHA, controllerSHA, archiveDir, keyDir, scratch string, baseline manualState, stopped, restorePackages func() error, firewall func(func() error) error) error {
	if stopped == nil || firewall == nil || restorePackages == nil || stopped() != nil || !bootDir104(root) {
		return ErrSnapshot
	}
	dirs := []string{backupDir, slot, archiveDir, keyDir, scratch}
	for i, dir := range dirs {
		if !privateDir(dir) || dir == root {
			return ErrSnapshot
		}
		if rel, err := filepath.Rel(root, dir); err != nil {
			return ErrSnapshot
		} else if filepath.IsLocal(rel) {
			part, _, _ := strings.Cut(rel, "/")
			if part == "etc" || part == "usr" || part == "www" || part == "lib" {
				return ErrSnapshot
			}
		}
		for _, prior := range dirs[:i] {
			if prior == dir || strings.HasPrefix(dir, prior+"/") || strings.HasPrefix(prior, dir+"/") {
				return ErrSnapshot
			}
		}
	}
	if _, err := manualInventory(baseline.db, baseline.world); err != nil {
		return err
	}
	if string(baseline.arch) != bpiArch104+"\n" && string(baseline.arch) != bpiArch104 {
		return ErrAPKInventory
	}
	current := func() (bool, error) {
		// apk del may prune an empty etc/config before the indexed reinstall.
		// The full inventory is mandatory again before settings or links return.
		read := readManualState
		dir := filepath.Join(root, "etc/config")
		if _, e := os.Lstat(dir); os.IsNotExist(e) {
			read = readManualPackageState
		} else if e != nil || !bootDir104(dir) {
			return false, ErrAPKInventory
		}
		cur, err := read(root)
		if err != nil {
			return false, err
		}
		return bytes.Equal(cur.db, baseline.db) && bytes.Equal(cur.world, baseline.world) && bytes.Equal(cur.arch, baseline.arch), nil
	}
	matches := func() bool {
		same, e := current()
		return e == nil && same && bootDir104(filepath.Join(root, "etc/config"))
	}
	err := withManualProgram(backupDir, programSHA, controllerSHA, func(m manualProgram, _ []string) error {
		return m.verifyManualSlot(root, slot, matches())
	})
	if err != nil {
		return err
	}
	if err := stopped(); err != nil {
		return err
	}
	same, err := current()
	if err != nil {
		return err
	}
	if !same {
		change, err := returnShutdown(filepath.Join(root, "etc"), archiveDir, keyDir, scratch)
		if err != nil {
			return err
		}
		if err := verifyManualRollbackPair(archiveDir, keyDir, scratch, baseline, change); err != nil {
			return err
		}
		if err := stopped(); err != nil {
			return err
		}
		if err := restorePackages(); err != nil {
			return err
		}
	}
	if !matches() {
		return ErrAPKInventory
	}
	// A restart can leave the original APK database with the candidate rules still loaded.
	beforeSettings := func() error {
		if err := stopped(); err != nil {
			return err
		}
		if !matches() {
			return ErrAPKInventory
		}
		return nil
	}
	if err := beforeSettings(); err != nil {
		return err
	}
	if err := firewall(beforeSettings); err != nil {
		return err
	}
	if err := beforeSettings(); err != nil {
		return err
	}
	if err := returnManualSettings(root, archiveDir, keyDir, scratch, baseline, stopped); err != nil {
		return err
	}
	guard := func() error {
		if err := stopped(); err != nil {
			return err
		}
		items, err := os.ReadDir(slot)
		if err != nil {
			return ErrSnapshot
		}
		if len(items) <= 2 && !matches() {
			return ErrAPKInventory
		}
		return nil
	}
	// apk del removes the empty package-owned parent of the parked templates.
	parent := manualProgramEntry{mode: os.ModeDir | 0755}
	if err := parent.publish(filepath.Join(root, "usr/share/wellboard"), scratch, guard); err != nil {
		return err
	}
	if err := moveManualProgram(root, backupDir, slot, programSHA, controllerSHA, true, guard); err != nil {
		return err
	}
	if err := stopped(); err != nil {
		return err
	}
	if !matches() {
		return ErrAPKInventory
	}
	return nil
}

func verifyManualRollbackPair(archive, keyDir, scratch string, baseline manualState, change manualShutdown) (result error) {
	key, err := manualKey(filepath.Join(keyDir, "uci.key"))
	if err != nil {
		return err
	}
	defer clear(key)
	dataKey, err := manualDataKey(archive, key)
	if err != nil {
		return err
	}
	defer clear(dataKey)
	bundle, err := openManualUCI(filepath.Join(archive, "uci.wbk"), key)
	if err != nil {
		return err
	}
	defer clearBundle104(bundle)
	if _, err := manualUCIManifest(bundle); err != nil {
		return err
	}
	_, n := bundle.Secrets["nikki.apk-new"]
	_, w := bundle.Secrets["wellboard.apk-new"]
	if n != baseline.nikki || w != baseline.wellboard {
		return ErrAPKInventory
	}
	tmp, err := os.MkdirTemp(scratch, ".wb-verify-*")
	if err != nil {
		return ErrSnapshot
	}
	defer func() {
		if os.RemoveAll(tmp) != nil {
			result = ErrSnapshot
		}
	}()
	if err := processStoppedTree(filepath.Join(archive, "data.wbk"), filepath.Join(tmp, "verify"), dataKey, func(manualTree) (map[string]bool, error) { return nil, nil }, false, change); err != nil {
		return err
	}
	if !sameManualPair(archive, keyDir, dataKey) {
		return ErrSnapshot
	}
	return nil
}

func (m manualProgram) verifyManualSlot(root, slot string, original bool) error {
	order := manualMoveOrder()
	list, err := os.ReadDir(slot)
	if err != nil || len(list) > len(order) {
		return ErrAPKConfigConflict
	}
	if len(list) < len(order) {
		if !original {
			return ErrAPKInventory
		}
		_, err = m.movedCount(root, slot, order)
		return err
	}
	for _, name := range order {
		if err := m.checkMoved(name, filepath.Join(slot, manualSlotName(name))); err != nil {
			return err
		}
	}
	return nil
}
