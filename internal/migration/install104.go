package migration

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
)

var ErrAPKRestore104 = errors.New("offline package restoration refused")

// apk add FILE pins the local package. Never silently replace an unpinned world entry.
func retainedWorld104(world []byte, pkgs []package104) (string, error) {
	if len(pkgs) != 6 {
		return "", ErrAPKInventory
	}
	return projectWorld104(world, pkgs, io.Discard)
}

func projectWorld104(world []byte, pkgs []package104, out io.Writer) (string, error) {
	if !bytes.HasSuffix(world, []byte("\n")) {
		return "", ErrAPKInventory
	}
	pins := map[string]bool{}
	for _, pkg := range pkgs {
		pins[pkg.name+"><"+pkg.identity] = strings.HasPrefix(pkg.name, "mihomo-")
	}
	var retained bytes.Buffer
	for _, line := range strings.Split(strings.TrimSuffix(string(world), "\n"), "\n") {
		if line == "" {
			return "", ErrAPKInventory
		}
		if keep, ok := pins[line]; ok {
			delete(pins, line)
			if !keep {
				continue
			}
		} else {
			name, _, _ := strings.Cut(line, ">")
			for _, pkg := range pkgs {
				if name == pkg.name || strings.HasPrefix(line, pkg.name+"=") || strings.HasPrefix(line, pkg.name+"<") {
					return "", ErrAPKInventory
				}
			}
		}
		retained.WriteString(line + "\n")
	}
	if len(pins) != 0 {
		return "", ErrAPKInventory
	}
	if _, err := out.Write(retained.Bytes()); err != nil {
		return "", ErrAPKInventory
	}
	return store.Digest(retained.Bytes()), nil
}

func captureRetained104(root string, record *recoveryRecord104) error {
	f, err := os.OpenFile(filepath.Join(root, "lib/apk/db/installed"), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return ErrAPKInventory
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() < 1 || st.Size() > 32<<20 {
		return ErrAPKInventory
	}
	full, retained := sha256.New(), sha256.New()
	pkgs, err := installed104(io.TeeReader(io.LimitReader(f, st.Size()+1), full), retained, retained)
	if err != nil || hex.EncodeToString(full.Sum(nil)) != record.Installed {
		return ErrAPKInventory
	}
	record.Retained = hex.EncodeToString(retained.Sum(nil))
	world, err := readLegacy(filepath.Join(root, "etc/apk/world"), 1<<20, false)
	if err != nil || store.Digest(world) != record.World {
		return ErrAPKInventory
	}
	record.RetainedWorld, err = retainedWorld104(world, pkgs)
	return err
}

func restoreState104(root string, r recoveryRecord104) (bool, error) {
	arch, err := readLegacy(filepath.Join(root, "etc/apk/arch"), 1<<20, false)
	if err != nil || store.Digest(arch) != r.Arch {
		return false, ErrAPKInventory
	}
	world, err := readLegacy(filepath.Join(root, "etc/apk/world"), 1<<20, false)
	if err != nil {
		return false, ErrAPKInventory
	}
	db, err := inventoryDigest104(root)
	if err != nil {
		return false, err
	}
	if db == r.Installed && store.Digest(world) == r.World {
		return true, nil
	}
	if db != r.Retained || store.Digest(world) != r.RetainedWorld {
		return false, ErrAPKInventory
	}
	return false, nil
}

func ensureParkedConfig104(root string, r recoveryRecord104) error {
	etc := filepath.Join(root, "etc")
	u := uciFiles104{dir: filepath.Join(etc, "config"), slot: filepath.Join(etc, ".wellboard-uci104")}
	if _, err := os.Lstat(u.dir); !errors.Is(err, os.ErrNotExist) {
		if err != nil || !bootDir104(u.dir) {
			return ErrAPKConfigConflict
		}
		return nil
	}
	if !bootDir104(etc) || !privateDir(u.slot) || !parked104(etc, u.slot) {
		return ErrAPKConfigConflict
	}
	if done, err := restoreState104(root, r); err != nil || done {
		return ErrAPKInventory
	}
	sums, err := u.manifest()
	if err != nil {
		return err
	}
	for _, name := range uciNames104 {
		if old, err := configState104(filepath.Join(u.slot, name)); err != nil || old != sums[name] {
			return ErrAPKConfigConflict
		}
	}
	if os.Mkdir(u.dir, 0700) != nil || sync104(etc) != nil {
		return ErrAPKConfigConflict
	}
	return nil
}

func verifyInstallTarget104(root string, r recoveryRecord104, off func() error) error {
	return verifyParkedTarget104(root, r, off, false)
}

func verifyParkedTarget104(root string, r recoveryRecord104, off func() error, original bool) error {
	if off == nil || off() != nil {
		return ErrAPKRestore104
	}
	u, err := uciPaths104(filepath.Join(root, "etc"))
	if err != nil {
		return err
	}
	if !clearDefaults104(filepath.Join(root, "etc")) || !privateDir(filepath.Join(u.slot, "defaults")) || !parked104(filepath.Join(root, "etc"), u.slot) {
		return ErrAPKConfigConflict
	}
	sums, err := u.manifest()
	if err != nil {
		return err
	}
	for _, name := range uciNames104 {
		if old, err := configState104(filepath.Join(u.slot, name)); err != nil || old != sums[name] {
			return ErrAPKConfigConflict
		}
		if _, err := os.Lstat(filepath.Join(u.dir, name)); !errors.Is(err, os.ErrNotExist) {
			return ErrAPKConfigConflict
		}
	}
	if err := checkDataState104(filepath.Join(root, "etc"), !original); err != nil {
		return err
	}
	if restored, err := restoreState104(root, r); err != nil || restored != original {
		return ErrAPKInventory
	}
	return nil
}

func legacyArgs104(root, kit string, r recoveryRecord104) ([]string, error) {
	if !privateDir(kit) {
		return nil, ErrAPKKit
	}
	pkgs := recoveryPackages104(r.Engine)
	if len(pkgs) != 6 {
		return nil, ErrAPKKit
	}
	args := []string{"--root", root, "--root-tmpfs=no", "--no-network", "--no-cache", "--repositories-file", "/dev/null", "--no-progress", "--no-logfile", "add", "--no-scripts", "--no-commit-hooks", "--allow-untrusted"}
	for _, pkg := range pkgs {
		path := filepath.Join(kit, pkg.filename())
		if _, err := checkAPK104(path, pkg.digest); err != nil {
			return nil, err
		}
		args = append(args, path)
	}
	return args, nil
}

func installLegacy104(root, kit string, r recoveryRecord104, off func() error) error {
	if !privateDir(kit) {
		return ErrAPKKit
	}
	done, err := restoreState104(root, r)
	if err != nil {
		return err
	}
	etc := filepath.Join(root, "etc")
	if done {
		if defaultsReady104(etc) {
			started, err := defaultsStarted104(etc)
			if err != nil {
				return err
			}
			if !started {
				return nil
			}
			if err := checkDataState104(etc, false); err != nil {
				return err
			}
			return ensureOwners104(root, off, true)
		}
		if started, err := defaultsStarted104(etc); err != nil || !started {
			return ErrAPKConfigConflict
		}
		if off == nil || off() != nil {
			return ErrAPKRestore104
		}
		if err := parkDefaults104(etc); err != nil {
			return err
		}
		if err := checkDataState104(etc, false); err != nil {
			return err
		}
		return ensureOwners104(root, off, true)
	}
	args, err := legacyArgs104(root, kit, r)
	if err != nil {
		return err
	}
	pkgs := recoveryPackages104(r.Engine)
	run := func(argv []string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		return runAPK104(ctx, argv)
	}
	if err := verifyInstallTarget104(root, r, off); err != nil {
		return err
	}
	plan, err := run(append(args, "--simulate"))
	if err != nil || !validateAPKPlan104(plan, pkgs, restoreLegacy104) {
		return ErrAPKSolver
	}
	if err := verifyInstallTarget104(root, r, off); err != nil {
		return err
	}
	if err := ownerParents104(root, true); err != nil {
		return err
	}
	if err := markDefaults104(etc); err != nil {
		return err
	}
	actual, err := run(args)
	if parkErr := parkDefaults104(etc); parkErr != nil {
		return parkErr
	}
	if err != nil || !validateAPKPlan104(actual, pkgs, restoreLegacy104) || !bytes.Equal(plan, actual) {
		return ErrAPKRestore104
	}
	if done, err := restoreState104(root, r); err != nil || !done {
		return ErrAPKRestore104
	}
	if err := checkDataState104(etc, false); err != nil {
		return err
	}
	return ensureOwners104(root, off, true)
}

func InstallLegacy104(off func() error) error {
	if VerifyRecovery104() != nil {
		return ErrAPKKit
	}
	raw, err := readLegacy(filepath.Join(Recovery104, "receipt.json"), 1024, true)
	var r recoveryRecord104
	if err != nil || !model.StrictJSON(raw, &r) {
		return ErrAPKKit
	}
	return installLegacy104("/", filepath.Join(Recovery104, "kit"), r, off)
}
