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
	"syscall"
	"time"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
)

func openCandidateDB104(root string) (*os.File, int64, error) {
	db, err := os.OpenFile(filepath.Join(root, "lib/apk/db/installed"), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, 0, ErrAPKInventory
	}

	st, err := db.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() < 1 || st.Size() > 32<<20 || st.Mode().Perm()&0022 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		db.Close()
		return nil, 0, ErrAPKInventory
	}
	return db, st.Size(), nil
}

func candidateProjection104(db io.Reader, world []byte, r recoveryRecord104, retainedDB, retainedWorld io.Writer) error {
	expected := append([]package104(nil), candidatePackages104...)
	for _, pkg := range legacyPackages104[5:] {
		if pkg.name == r.Engine {
			expected = append(expected, pkg)
		}
	}
	if len(expected) != 4 {
		return ErrAPKInventory
	}
	retained := sha256.New()
	out := io.MultiWriter(retained, retainedDB)
	pkgs, err := projectInstalled104(db, out, out, expected, 4, candidateRecords104)
	if err != nil || hex.EncodeToString(retained.Sum(nil)) != r.Retained {
		return ErrAPKInventory
	}
	digest, err := projectWorld104(world, pkgs, retainedWorld)
	if err != nil || digest != r.RetainedWorld {
		return ErrAPKInventory
	}
	return nil
}

func checkCandidatePlan104(root, dir string, r recoveryRecord104, off func() error) error {
	return candidateTransition104(root, dir, r, off, "")
}

func candidateTransition104(root, dir string, r recoveryRecord104, off func() error, rollbackKit string) error {
	return transitionWithStop104(root, dir, r, off, rollbackKit, nil)
}

func transitionWithStop104(root, dir string, r recoveryRecord104, off func() error, rollbackKit string, stop func() error) error {
	if !candidateBound104() {
		return ErrAPKKit
	}
	if !privateDir(dir) || off == nil {
		return ErrAPKConfigConflict
	}
	etc := filepath.Join(root, "etc")
	active := checkCandidateUCI104(etc, true) == nil
	needsStop := active || off() != nil
	if needsStop && (stop == nil || rollbackKit == "") {
		return ErrAPKConfigConflict
	}
	bootBefore, bootErr := candidateBootState104(etc)
	if bootErr != nil || checkCandidateUCI104(etc, active) != nil || !clearDefaults104(etc) {
		return ErrAPKConfigConflict
	}
	if _, err := candidateKit104(dir); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "wb-plan104-*")
	if err != nil {
		return ErrAPKSolver
	}
	defer os.RemoveAll(tmp)
	for _, sub := range []string{"lib/apk/db", "etc/apk"} {
		if os.MkdirAll(filepath.Join(tmp, sub), 0700) != nil {
			return ErrAPKSolver
		}
	}
	world, err := readLegacy(filepath.Join(etc, "apk/world"), 1<<20, false)
	if err != nil {
		return ErrAPKInventory
	}
	arch, err := readLegacy(filepath.Join(etc, "apk/arch"), 1<<20, false)
	if err != nil || store.Digest(arch) != r.Arch {
		return ErrAPKInventory
	}
	if write104(filepath.Join(tmp, "etc/apk/world"), world) != nil || write104(filepath.Join(tmp, "etc/apk/arch"), arch) != nil {
		return ErrAPKSolver
	}
	db, size, err := openCandidateDB104(root)
	if err != nil {
		return err
	}
	defer db.Close()
	shadow, err := os.OpenFile(filepath.Join(tmp, "lib/apk/db/installed"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return ErrAPKSolver
	}
	full := sha256.New()
	var remainingWorld bytes.Buffer
	projected, err := os.OpenFile(filepath.Join(tmp, "retained"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		shadow.Close()
		return ErrAPKSolver
	}
	err = candidateProjection104(io.TeeReader(io.LimitReader(db, size+1), io.MultiWriter(full, shadow)), world, r, projected, &remainingWorld)
	if projected.Close() != nil {
		err = ErrAPKSolver
	}
	if closeErr := shadow.Close(); err != nil || closeErr != nil {
		return ErrAPKInventory
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	remove := func(base string) []string {
		return []string{"--root", base, "--root-tmpfs=no", "--no-network", "--no-cache", "--repositories-file", "/dev/null", "--no-progress", "--no-logfile", "del", "--no-scripts", "--no-commit-hooks", "luci-app-wellboard", "wellboard", "wellboard-core"}
	}
	plan, err := runAPK104(ctx, append(remove(tmp), "--simulate"))
	if err != nil || !validateAPKPlan104(plan, candidatePackages104, removeCandidate104) {
		return ErrAPKRemoval
	}
	if rollbackKit != "" {
		if err := checkRemovalTarget104(etc); err != nil {
			return err
		}
		if os.Rename(filepath.Join(tmp, "retained"), filepath.Join(tmp, "lib/apk/db/installed")) != nil || os.WriteFile(filepath.Join(tmp, "etc/apk/world"), remainingWorld.Bytes(), 0600) != nil {
			return ErrAPKSolver
		}
		if done, err := restoreState104(tmp, r); err != nil || done {
			return ErrAPKInventory
		}
		restore, err := legacyArgs104(tmp, rollbackKit, r)
		if err != nil {
			return err
		}
		back, err := runAPK104(ctx, append(restore, "--simulate"))
		if err != nil || !validateAPKPlan104(back, recoveryPackages104(r.Engine), restoreLegacy104) {
			return ErrAPKSolver
		}
	}
	if err := checkCandidateFiles104(ctx, root, dir, active); err != nil {
		return err
	}
	current, err := inventoryDigest104(root)
	if err != nil || current != hex.EncodeToString(full.Sum(nil)) {
		return ErrAPKInventory
	}
	for name, want := range map[string]string{"world": store.Digest(world), "arch": r.Arch} {
		data, err := readLegacy(filepath.Join(etc, "apk", name), 1<<20, false)
		if err != nil || store.Digest(data) != want {
			return ErrAPKInventory
		}
	}
	bootNow, bootErr := candidateBootState104(etc)
	if bootErr != nil || bootNow != bootBefore || checkCandidateUCI104(etc, active) != nil || !clearDefaults104(etc) {
		return ErrAPKConfigConflict
	}
	if needsStop {
		if bootNow > 0 || checkRemovalTarget104(etc) != nil || stop() != nil || off() != nil || CheckCandidateUCI104(etc) != nil {
			return ErrAPKConfigConflict
		}
		// Both service locks were released for rc.common. Revalidate the whole plan before any rename.
		return candidateTransition104(root, dir, r, off, rollbackKit)
	}
	if off() != nil {
		return ErrAPKConfigConflict
	}
	if rollbackKit != "" {
		if err := checkRemovalTarget104(etc); err != nil {
			return err
		}
		if err := candidateData104(etc, off); err != nil {
			return err
		}
		if off() != nil || checkDataState104(etc, false) != nil {
			return ErrAPKConfigConflict
		}
		if err := parkCandidateBoot104(etc, off); err != nil {
			return err
		}
		if off() != nil || !parked104(etc, filepath.Join(etc, ".wellboard-uci104")) || CheckCandidateUCI104(etc) != nil || !clearDefaults104(etc) || checkRemovalTarget104(etc) != nil || checkDataState104(etc, false) != nil {
			return ErrAPKConfigConflict
		}
		if current, err := inventoryDigest104(root); err != nil || current != hex.EncodeToString(full.Sum(nil)) {
			return ErrAPKInventory
		}
		apply, cancelApply := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancelApply()
		actual, err := runAPK104(apply, remove(root))
		if err != nil || !bytes.Equal(actual, plan) || !validateAPKPlan104(actual, candidatePackages104, removeCandidate104) {
			return ErrAPKRemoval
		}
		if done, err := restoreState104(root, r); err != nil || done {
			return ErrAPKInventory
		}
	}
	return nil
}

func checkRemovalTarget104(etc string) error {
	slot := filepath.Join(etc, ".wellboard-uci104")
	if _, err := os.Lstat(filepath.Join(slot, parkedClient104)); !errors.Is(err, os.ErrNotExist) {
		return ErrAPKConfigConflict
	}
	if !privateDir(filepath.Join(slot, "defaults")) || candidateData104(etc, nil) != nil {
		return ErrAPKConfigConflict
	}
	if started, err := defaultsStarted104(etc); err != nil || started {
		return ErrAPKConfigConflict
	}
	entries, err := os.ReadDir(filepath.Join(slot, "defaults"))
	if err != nil || len(entries) != 0 {
		return ErrAPKConfigConflict
	}
	return nil
}

const candidateDir104 = Recovery104 + "/candidate"

func candidateKit104(dir string) (int64, error) {
	if !candidateBound104() || !privateDir(dir) {
		return 0, ErrAPKKit
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != len(candidatePackages104) {
		return 0, ErrAPKKit
	}
	var total int64
	for _, pkg := range candidatePackages104 {
		size, err := checkAPK104(filepath.Join(dir, pkg.filename()), pkg.digest)
		if err != nil {
			return 0, err
		}
		total += size
	}
	return total, nil
}

func VerifyCandidateKit104() error {
	_, err := candidateKit104(candidateDir104)
	return err
}

func CheckCandidatePlan104(off func() error) error {
	if VerifyRecovery104() != nil {
		return ErrAPKKit
	}
	raw, err := readLegacy(filepath.Join(Recovery104, "receipt.json"), 1024, true)
	var r recoveryRecord104
	if err != nil || !model.StrictJSON(raw, &r) {
		return ErrAPKKit
	}
	return checkCandidatePlan104("/", candidateDir104, r, off)
}

func candidateBound104() bool {
	return len(candidatePackages104) == 3 && len(candidateRecords104) == 3 && len(candidatePaths104) != 0
}
