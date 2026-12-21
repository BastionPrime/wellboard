package migration

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"path/filepath"
	"time"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
)

func activeFiles104(etc string) error {
	moved, err := candidateBootState104(etc)
	if err != nil || moved != 0 || !clearDefaults104(etc) || checkCandidateUCI104(etc, true) != nil {
		return ErrAPKConfigConflict
	}
	live := filepath.Join(etc, "wellboard")
	if checkRemovalTarget104(etc) != nil || checkRevert104(live, filepath.Join(etc, ".wellboard-104")) != nil {
		return ErrAPKConfigConflict
	}
	for _, name := range []string{"baseline.json", "network.json", "network-site.json"} {
		raw, err := readLegacy(filepath.Join(live, name), 524288, true)
		if err != nil || !json.Valid(raw) {
			return ErrAPKConfigConflict
		}
	}
	return nil
}

// Confirmation has no stop hook or removal path. Check the installed database
// against the same projection as rollback, without invoking the APK solver.
func checkActiveCandidate104(root, dir string, r recoveryRecord104) error {
	if !candidateBound104() {
		return ErrAPKKit
	}
	etc := filepath.Join(root, "etc")
	if err := activeFiles104(etc); err != nil {
		return err
	}
	if _, err := candidateKit104(dir); err != nil {
		return err
	}
	world, err := readLegacy(filepath.Join(etc, "apk/world"), 1<<20, false)
	if err != nil {
		return ErrAPKInventory
	}
	db, size, err := openCandidateDB104(root)
	if err != nil {
		return err
	}
	defer db.Close()
	full := sha256.New()
	if err := candidateProjection104(io.TeeReader(io.LimitReader(db, size+1), full), world, r, io.Discard, io.Discard); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := checkCandidateFiles104(ctx, root, dir, true); err != nil {
		return err
	}
	if current, err := inventoryDigest104(root); err != nil || current != hex.EncodeToString(full.Sum(nil)) {
		return ErrAPKInventory
	}
	for name, want := range map[string]string{"world": store.Digest(world), "arch": r.Arch} {
		raw, err := readLegacy(filepath.Join(etc, "apk", name), 1<<20, false)
		if err != nil || store.Digest(raw) != want {
			return ErrAPKInventory
		}
	}
	return activeFiles104(etc)
}

// ConfirmTrial104 requires the caller to hold the install, migration and
// service locks and to verify the live routes before releasing the LAN guard.
func ConfirmTrial104(validate func() error) error {
	if validate == nil || CheckWatch104() != nil || VerifyRecovery104() != nil {
		return ErrAPKKit
	}
	tr := systemTrial104()
	return tr.confirm(func() error {
		raw, err := readLegacy(filepath.Join(Recovery104, "receipt.json"), 1024, true)
		var r recoveryRecord104
		if err != nil || !model.StrictJSON(raw, &r) {
			return ErrAPKKit
		}
		if err := checkActiveCandidate104("/", candidateDir104, r); err != nil {
			return err
		}
		if state, err := tr.status(); err != nil || state != "pending" {
			return ErrSnapshot
		}
		if err := validate(); err != nil {
			return err
		}
		if CheckWatch104() != nil {
			return ErrSnapshot
		}
		return activeFiles104("/etc")
	})
}
