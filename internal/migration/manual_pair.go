package migration

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

type ManualPairReport struct {
	UCIFiles          int   `json:"uci_files"`
	DataFiles         int   `json:"data_files"`
	DataBytes         int64 `json:"data_bytes"`
	RestoreVerified   bool  `json:"restore_verified"`
	InstallAuthorized bool  `json:"install_authorized"`
}

func ManualPair(archiveDir, keyDir string, create bool) (ManualPairReport, error) {
	if !manualLocalDirs(archiveDir, keyDir) {
		return ManualPairReport{}, ErrSnapshot
	}
	return runManualPair("/etc", archiveDir, keyDir, create)
}

// Bind data.wbk to the exact sealed UCI snapshot, even when the UCI contents match.
func manualDataKey(archiveDir string, key []byte) ([]byte, error) {
	raw, err := readLegacy(filepath.Join(archiveDir, "uci.wbk"), manualUCILimit, true)
	if err != nil || len(raw) == 0 {
		return nil, ErrSnapshot
	}
	defer clear(raw)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("wellboard/manual-pair/v1\x00"))
	mac.Write(raw)
	digest := mac.Sum(nil)
	defer clear(digest)
	derived := make([]byte, hex.EncodedLen(len(digest)))
	hex.Encode(derived, digest)
	return derived, nil
}

func sameManualPair(archiveDir, keyDir string, want []byte) bool {
	key, err := manualKey(filepath.Join(keyDir, "uci.key"))
	if err != nil {
		return false
	}
	defer clear(key)
	current, err := manualDataKey(archiveDir, key)
	defer clear(current)
	return err == nil && bytes.Equal(want, current)
}

func runManualPair(etc, archiveDir, keyDir string, create bool) (ManualPairReport, error) {
	return checkManualPair(etc, archiveDir, keyDir, create, false)
}

func checkManualPair(etc, archiveDir, keyDir string, create, allowCache bool) (ManualPairReport, error) {
	if create && allowCache {
		return ManualPairReport{}, ErrSnapshot
	}
	var empty ManualPairReport
	for _, dir := range []string{archiveDir, keyDir} {
		if !privateDir(dir) || dir == etc || strings.HasPrefix(dir, etc+"/") {
			return empty, ErrSnapshot
		}
	}
	lock, err := os.Open(archiveDir)
	if err != nil {
		return empty, ErrSnapshot
	}
	defer lock.Close()
	if unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return empty, ErrSnapshot
	}
	before, err := runManualUCI(etc, archiveDir, keyDir, false)
	if err != nil {
		return empty, err
	}
	key, err := manualKey(filepath.Join(keyDir, "uci.key"))
	if err != nil {
		return empty, err
	}
	defer clear(key)
	dataKey, err := manualDataKey(archiveDir, key)
	if err != nil {
		return empty, err
	}
	defer clear(dataKey)
	archive := filepath.Join(archiveDir, "data.wbk")
	if create {
		if err := backupManualTree(etc, archive, dataKey); err != nil {
			return empty, err
		}
	}
	report, err := verifyManualPair(etc, archive, dataKey, before, allowCache)
	if err == nil {
		var after ManualUCIReport
		after, err = runManualUCI(etc, archiveDir, keyDir, false)
		if err == nil && (before != after || !sameManualPair(archiveDir, keyDir, dataKey)) {
			err = ErrManualUCIChanged
		}
	}
	if err != nil {
		if create {
			return empty, errors.Join(ErrSnapshotPublished, err)
		}
		return empty, err
	}
	return report, nil
}

func verifyManualPair(etc, archive string, key []byte, uci ManualUCIReport, allowCache bool) (ManualPairReport, error) {
	var empty ManualPairReport
	tmp, err := os.MkdirTemp("/tmp", "wb-pair-check-*")
	if err != nil {
		return empty, ErrSnapshot
	}
	dest := filepath.Join(tmp, "offline")
	err = restoreManualTree(archive, dest, key)
	var restored manualTree
	if err == nil {
		restored, err = scanManualTree(dest)
	}
	if os.RemoveAll(tmp) != nil {
		return empty, ErrSnapshot
	}
	if err != nil {
		return empty, err
	}
	current, err := scanManualTree(etc)
	if err != nil {
		return empty, err
	}
	if allowCache {
		const cache = "nikki/run/cache.db"
		for _, tree := range []manualTree{restored, current} {
			if file, ok := tree[cache]; ok && (!file.Mode.IsRegular() || file.Mode.Perm()&0022 != 0) {
				return empty, ErrManualTreeChanged
			}
			delete(tree, cache)
		}
	}
	if !maps.Equal(restored, current) {
		return empty, ErrManualTreeChanged
	}
	if !uci.RestoreVerified {
		return empty, ErrSnapshot
	}
	return manualPairReport(restored, uci.Files), nil
}

func manualPairReport(restored manualTree, uciFiles int) ManualPairReport {
	report := ManualPairReport{UCIFiles: uciFiles, RestoreVerified: true}
	for _, item := range restored {
		if item.Mode.IsRegular() {
			report.DataFiles++
			report.DataBytes += item.Size
		}
	}
	return report
}
