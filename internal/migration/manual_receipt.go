package migration

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/wellboard/wellboard/internal/store"
	"golang.org/x/sys/unix"
)

type manualReceipt struct {
	Version   int    `json:"version"`
	Binding   string `json:"binding"`
	Installed string `json:"installed"`
	World     string `json:"world"`
	Arch      string `json:"arch"`
	Nikki     bool   `json:"nikki_pending"`
	WellBoard bool   `json:"wellboard_pending"`
}

func validReceiptHash(s string) bool {
	if len(s) != 64 || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func encodeManualReceipt(state manualState, binding string) ([]byte, error) {
	if !validReceiptHash(binding) || len(state.db) > 32<<20 || len(state.world) > 1<<20 || (string(state.arch) != bpiArch104 && string(state.arch) != bpiArch104+"\n") {
		return nil, ErrAPKInventory
	}
	if flock, err := manualInventory(state.db, state.world); err != nil || flock {
		return nil, ErrAPKInventory
	}
	return json.Marshal(manualReceipt{Version: 1, Binding: binding, Installed: store.Digest(state.db), World: store.Digest(state.world), Arch: store.Digest(state.arch), Nikki: state.nikki, WellBoard: state.wellboard})
}

func writeManualReceipt(dest string, baseline manualState, binding string) (string, error) {
	parent := filepath.Dir(dest)
	if !manualUCIOutput(dest) {
		return "", ErrSnapshot
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		return "", ErrSnapshot
	}
	raw, err := encodeManualReceipt(baseline, binding)
	if err != nil {
		return "", err
	}
	pin := store.Digest(raw)
	stage, err := os.MkdirTemp(parent, ".manual-receipt-*")
	if err != nil {
		return "", ErrSnapshot
	}
	defer func() {
		if stage != "" {
			os.RemoveAll(stage)
		}
	}()
	for name, data := range map[string][]byte{"installed": baseline.db, "world": baseline.world, "arch": baseline.arch, "receipt.json": raw} {
		if write104(filepath.Join(stage, name), data) != nil {
			return "", ErrSnapshot
		}
	}
	if _, err := readManualReceipt(stage, pin, binding); err != nil {
		return "", err
	}
	if sync104(stage) != nil || unix.Renameat2(unix.AT_FDCWD, stage, unix.AT_FDCWD, dest, unix.RENAME_NOREPLACE) != nil {
		return "", ErrSnapshot
	}
	stage = ""
	if sync104(parent) != nil {
		return pin, ErrSnapshotPublished
	}
	return pin, nil
}

func ensureManualReceipt(dest string, baseline manualState, binding string) (string, error) {
	if !manualUCIOutput(dest) {
		return "", ErrSnapshot
	}
	if _, err := os.Lstat(dest); errors.Is(err, os.ErrNotExist) {
		return writeManualReceipt(dest, baseline, binding)
	} else if err != nil {
		return "", ErrSnapshot
	}
	raw, err := encodeManualReceipt(baseline, binding)
	if err != nil {
		return "", err
	}
	pin := store.Digest(raw)
	if _, err := readManualReceipt(dest, pin, binding); err != nil {
		return "", err
	}
	if sync104(dest) != nil || sync104(filepath.Dir(dest)) != nil {
		return "", ErrSnapshotPublished
	}
	return pin, nil
}

// The pin comes from the caller's independent pre-install record, never from dest.
func readManualReceipt(dest, pin, binding string) (manualState, error) {
	var empty manualState
	if !validReceiptHash(pin) || !validReceiptHash(binding) || !privateDir(dest) || !privateDir(filepath.Dir(dest)) {
		return empty, ErrSnapshot
	}
	entries, err := os.ReadDir(dest)
	if err != nil || len(entries) != 4 {
		return empty, ErrSnapshot
	}
	read := func(name string, limit int64) ([]byte, error) {
		path := filepath.Join(dest, name)
		st, err := os.Lstat(path)
		if err != nil || st.Mode() != 0600 {
			return nil, ErrSnapshot
		}
		data, err := readLegacy(path, limit, true)
		if err != nil {
			return nil, err
		}
		after, err := os.Lstat(path)
		if err != nil || !os.SameFile(st, after) || st.Sys().(*syscall.Stat_t).Ctim != after.Sys().(*syscall.Stat_t).Ctim {
			return nil, ErrSnapshot
		}
		return data, nil
	}
	raw, err := read("receipt.json", 1024)
	if err != nil || store.Digest(raw) != pin {
		return empty, ErrSnapshot
	}
	var meta manualReceipt
	if json.Unmarshal(raw, &meta) != nil || meta.Version != 1 || meta.Binding != binding {
		return empty, ErrSnapshot
	}
	state := manualState{nikki: meta.Nikki, wellboard: meta.WellBoard}
	if state.db, err = read("installed", 32<<20); err != nil {
		return empty, err
	}
	if state.world, err = read("world", 1<<20); err != nil {
		return empty, err
	}
	if state.arch, err = read("arch", 4096); err != nil {
		return empty, err
	}
	encoded, err := encodeManualReceipt(state, binding)
	if err != nil || !bytes.Equal(raw, encoded) {
		return empty, ErrSnapshot
	}
	return state, nil
}

func manualReceiptBinding(archiveDir, keyDir, programSHA, controllerSHA string) (string, error) {
	if !privateDir(archiveDir) || !validReceiptHash(programSHA) || !validReceiptHash(controllerSHA) {
		return "", ErrSnapshot
	}
	pkgs, records, err := manualBuildPins()
	if err != nil {
		return "", err
	}
	if !privateDir(keyDir) {
		return "", ErrSnapshot
	}
	key, err := manualKey(filepath.Join(keyDir, "uci.key"))
	if err != nil {
		return "", err
	}
	defer clear(key)
	hashes := []string{"wellboard/manual-install/v1", manualIndexDigest, programSHA, controllerSHA, store.Digest(key)}
	for _, pkg := range pkgs {
		hashes = append(hashes, pkg.digest, records[pkg.name])
	}
	for _, part := range []struct {
		name  string
		limit int64
	}{{"uci.wbk", manualUCILimit}, {"data.wbk", manualTreeBytes + treeHeaderLimit + (1 << 20)}} {
		path := filepath.Join(archiveDir, part.name)
		f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
		if err != nil {
			return "", ErrSnapshot
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil || st.Mode() != 0600 || st.Size() < 1 || st.Size() > part.limit {
			return "", ErrSnapshot
		}
		stat := st.Sys().(*syscall.Stat_t)
		if stat.Uid != uint32(os.Geteuid()) || stat.Nlink != 1 {
			return "", ErrSnapshot
		}
		sum, err := programDigest(f, st.Size())
		if err != nil {
			return "", err
		}
		after, err := os.Lstat(path)
		if err != nil || !os.SameFile(st, after) || stat.Ctim != after.Sys().(*syscall.Stat_t).Ctim {
			return "", ErrSnapshot
		}
		hashes = append(hashes, sum)
	}
	return store.Digest([]byte(strings.Join(hashes, "\x00"))), nil
}

func manualReceiptPath(root, dest string, protected ...string) bool {
	if !bootDir104(root) || !manualUCIOutput(dest) {
		return false
	}
	for _, dir := range append(protected, filepath.Join(root, "etc"), filepath.Join(root, "usr"), filepath.Join(root, "www"), filepath.Join(root, "lib")) {
		if !filepath.IsAbs(dir) || dir != filepath.Clean(dir) || dir == dest || strings.HasPrefix(dest, dir+"/") || strings.HasPrefix(dir, dest+"/") {
			return false
		}
	}
	return dest != root && !strings.HasPrefix(root, dest+"/")
}

func manualReceiptLayout(root, dest, backupDir, slot, archiveDir, keyDir, scratch, kit string, extra ...string) bool {
	dirs := append([]string{backupDir, slot, archiveDir, keyDir, scratch, kit}, extra...)
	if !manualReceiptPath(root, dest, dirs...) {
		return false
	}
	for i, dir := range dirs {
		if !privateDir(dir) || dir == root {
			return false
		}
		for _, prior := range dirs[:i] {
			if prior == dir || strings.HasPrefix(dir, prior+"/") || strings.HasPrefix(prior, dir+"/") {
				return false
			}
		}
	}
	return true
}

func captureManualReceipt(root, dest, backupDir, slot, programSHA, controllerSHA, archiveDir, keyDir, scratch, kit string, stopped func() error) (string, error) {
	if stopped == nil || stopped() != nil || !manualReceiptLayout(root, dest, backupDir, slot, archiveDir, keyDir, scratch, kit) {
		return "", ErrSnapshot
	}
	first, binding, err := verifiedManualInstallation(root, backupDir, programSHA, controllerSHA, archiveDir, keyDir, kit, stopped)
	if err != nil {
		return "", err
	}
	return writeManualReceipt(dest, first, binding)
}

func verifiedManualInstallation(root, backupDir, programSHA, controllerSHA, archiveDir, keyDir, kit string, check func() error) (manualState, string, error) {
	return verifyManualOrigin(root, backupDir, programSHA, controllerSHA, archiveDir, keyDir, kit, check, manualPairRules{})
}

func verifyManualOrigin(root, backupDir, programSHA, controllerSHA, archiveDir, keyDir, kit string, check func() error, rules manualPairRules) (manualState, string, error) {
	if check == nil || check() != nil {
		return manualState{}, "", ErrSnapshot
	}
	first, err := readManualState(root)
	if err != nil {
		return manualState{}, "", err
	}
	binding, err := manualReceiptBinding(archiveDir, keyDir, programSHA, controllerSHA)
	if err != nil {
		return manualState{}, "", err
	}
	if _, err := inspectManual(root, kit, manualKit()); err != nil {
		return manualState{}, "", err
	}
	if _, err := inspectManualProgram(root, backupDir, programSHA, controllerSHA); err != nil {
		return manualState{}, "", err
	}
	report, err := checkManualPairWith(filepath.Join(root, "etc"), archiveDir, keyDir, false, rules)
	if err != nil {
		return manualState{}, "", errors.Join(ErrSnapshot, err)
	}
	if !report.RestoreVerified || report.InstallAuthorized {
		return manualState{}, "", ErrSnapshot
	}
	if current, err := manualReceiptBinding(archiveDir, keyDir, programSHA, controllerSHA); err != nil || current != binding {
		return manualState{}, "", ErrSnapshot
	}
	last, err := readManualState(root)
	if err != nil || first.nikki != last.nikki || first.wellboard != last.wellboard || !bytes.Equal(first.arch, last.arch) || !bytes.Equal(first.db, last.db) || !bytes.Equal(first.world, last.world) || check() != nil {
		return manualState{}, "", ErrAPKInventory
	}
	return first, binding, nil
}
