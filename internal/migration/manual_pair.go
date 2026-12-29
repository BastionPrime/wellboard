package migration

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

var ErrManualCacheChanged = fmt.Errorf("Nikki runtime cache differs from backup: %w", ErrManualTreeChanged)

func manualCacheOnly(before, after manualTree) bool {
	const cache = "nikki/run/cache.db"
	old, a := before[cache]
	now, b := after[cache]
	if !a || !b || len(before) != len(after) || old.Mode != now.Mode || !old.Mode.IsRegular() || old.Mode.Perm()&0022 != 0 ||
		old.Size <= 0 || now.Size <= 0 || old.Size > manualSelectorCacheMax || now.Size > manualSelectorCacheMax ||
		old.Digest == "" || now.Digest == "" || old.Digest == now.Digest {
		return false
	}
	for name, entry := range before {
		if name != cache {
			if current, ok := after[name]; !ok || current != entry {
				return false
			}
		}
	}
	return true
}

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
	return checkManualPair(etc, archiveDir, keyDir, create, nil)
}

type manualPairRules struct {
	resume   *ManualServicePlan
	capture  *manualShutdown
	cache    bool
	history  *shutdownHistory
	change   manualShutdown
	verified *manualTree
}

func checkManualPair(etc, archiveDir, keyDir string, create bool, resume *ManualServicePlan) (ManualPairReport, error) {
	return checkManualPairWith(etc, archiveDir, keyDir, create, manualPairRules{resume: resume})
}

func checkManualPairWith(etc, archiveDir, keyDir string, create bool, rules manualPairRules) (ManualPairReport, error) {
	if create && rules != (manualPairRules{}) || rules.resume != nil && !rules.resume.Valid() || rules.cache && rules.capture == nil || rules.history != nil && !rules.cache ||
		rules.capture != nil && (rules.change != (manualShutdown{}) || rules.resume != nil) ||
		rules.verified != nil && (rules.capture != nil || rules.resume != nil) {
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
	report, err := verifyManualPair(etc, archive, dataKey, before, rules)
	if err == nil || errors.Is(err, ErrManualCacheChanged) {
		after, checkErr := runManualUCI(etc, archiveDir, keyDir, false)
		if checkErr != nil {
			err = checkErr
		} else if before != after || !sameManualPair(archiveDir, keyDir, dataKey) {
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

func verifyManualPair(etc, archive string, key []byte, uci ManualUCIReport, rules manualPairRules) (result ManualPairReport, resultErr error) {
	var empty ManualPairReport
	tmp, err := os.MkdirTemp("/tmp", "wb-pair-check-*")
	if err != nil {
		return empty, ErrSnapshot
	}
	defer func() {
		if os.RemoveAll(tmp) != nil {
			result, resultErr = empty, ErrSnapshot
		}
	}()
	dest := filepath.Join(tmp, "offline")
	if err := processStoppedTree(archive, dest, key, nil, false, rules.change); err != nil {
		return empty, err
	}
	restored, err := scanManualTree(dest)
	if err != nil {
		return empty, err
	}
	current, err := scanManualTree(etc)
	if err != nil {
		return empty, err
	}
	resume := rules.resume
	allowAppend := rules.capture != nil || resume != nil && resume.WellBoard && rules.change == (manualShutdown{})
	if allowAppend && restored[legacyManagerLog] != current[legacyManagerLog] {
		if !captureShutdownLine(etc, restored[legacyManagerLog], current[legacyManagerLog], rules.capture) {
			return empty, ErrManualTreeChanged
		}
		current[legacyManagerLog] = restored[legacyManagerLog]
	}
	allowCache := resume != nil && resume.Nikki
	if allowCache {
		const cache = "nikki/run/cache.db"
		for _, tree := range []manualTree{restored, current} {
			if file, ok := tree[cache]; ok && (!file.Mode.IsRegular() || file.Mode.Perm()&0022 != 0) {
				return empty, ErrManualTreeChanged
			}
			delete(tree, cache)
		}
	}
	if !uci.RestoreVerified {
		return empty, ErrSnapshot
	}
	if rules.history != nil && rules.history.position.IsValid() && restored[shutdownCachePath] == current[shutdownCachePath] {
		return empty, ErrManualTreeChanged
	}
	if !maps.Equal(restored, current) {
		if !allowCache && manualCacheOnly(restored, current) {
			if rules.cache && rules.capture.validAppend() && captureShutdownCache(dest, etc, restored, current, rules.capture, rules.history) {
				return manualPairReport(restored, uci.Files), nil
			}
			return empty, ErrManualCacheChanged
		}
		return empty, ErrManualTreeChanged
	}
	if rules.verified != nil {
		*rules.verified = restored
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
