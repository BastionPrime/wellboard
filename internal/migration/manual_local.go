package migration

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

var ErrManualUCIChanged = errors.New("UCI configuration differs from backup")

type ManualUCIReport struct {
	Files             int  `json:"files"`
	RestoreVerified   bool `json:"restore_verified"`
	InstallAuthorized bool `json:"install_authorized"`
}

func manualLocalDirs(archiveDir, keyDir string) bool {
	if archiveDir == keyDir {
		return false
	}
	var fs unix.Statfs_t
	if unix.Statfs("/tmp", &fs) != nil || fs.Type != unix.TMPFS_MAGIC {
		return false
	}
	for _, dir := range []string{archiveDir, keyDir} {
		if !manualBackupPath("/root", dir) {
			return false
		}
	}
	return true
}

func ManualUCI(archiveDir, keyDir string, create bool) (ManualUCIReport, error) {
	if !manualLocalDirs(archiveDir, keyDir) {
		return ManualUCIReport{}, ErrSnapshot
	}
	return runManualUCI("/etc", archiveDir, keyDir, create)
}

func manualKey(path string) ([]byte, error) {
	st, err := os.Lstat(path)
	if err != nil || st.Mode() != 0600 {
		return nil, ErrSnapshot
	}
	key, err := readLegacy(path, 64, true)
	if err != nil || len(key) != 64 {
		clear(key)
		return nil, ErrSnapshot
	}
	return key, nil
}

func createManualUCI(etc, archive, keyPath string) error {
	if _, err := os.Lstat(archive); !errors.Is(err, os.ErrNotExist) {
		return ErrSnapshot
	}
	seed := make([]byte, 32)
	defer clear(seed)
	if _, err := rand.Read(seed); err != nil {
		return ErrSnapshot
	}
	key := make([]byte, 64)
	defer clear(key)
	hex.Encode(key, seed)
	if write104(keyPath, key) != nil {
		return ErrSnapshot
	}
	if sync104(filepath.Dir(keyPath)) != nil {
		return ErrSnapshotPublished
	}
	saved, err := manualKey(keyPath)
	defer clear(saved)
	if err != nil || !bytes.Equal(saved, key) {
		return ErrSnapshotPublished
	}
	if err = backupManualUCI(etc, archive, saved); err != nil {
		if _, e := os.Lstat(archive); errors.Is(e, os.ErrNotExist) && os.Remove(keyPath) == nil && sync104(filepath.Dir(keyPath)) == nil {
			return ErrSnapshot
		}
		return ErrSnapshotPublished
	}
	return nil
}

func runManualUCI(etc, archiveDir, keyDir string, create bool) (ManualUCIReport, error) {
	var empty ManualUCIReport
	if !manualUCIDir(etc) || !privateDir(archiveDir) || !privateDir(keyDir) {
		return empty, ErrSnapshot
	}
	a, err := os.Stat(archiveDir)
	if err != nil {
		return empty, ErrSnapshot
	}
	k, err := os.Stat(keyDir)
	if err != nil || os.SameFile(a, k) {
		return empty, ErrSnapshot
	}
	config := filepath.Join(etc, "config")
	for _, dir := range []string{archiveDir, keyDir} {
		if dir == config || strings.HasPrefix(dir, config+"/") || strings.HasPrefix(dir, archiveDir+"/") || strings.HasPrefix(dir, keyDir+"/") {
			return empty, ErrSnapshot
		}
	}
	archive := filepath.Join(archiveDir, "uci.wbk")
	keyPath := filepath.Join(keyDir, "uci.key")
	if create {
		if err := createManualUCI(etc, archive, keyPath); err != nil {
			return empty, err
		}
	}
	report, err := checkManualLocal(archive, keyPath, config)
	if err != nil && create {
		return empty, ErrSnapshotPublished
	}
	return report, err
}

func checkManualLocal(archive, keyPath, config string) (ManualUCIReport, error) {
	var empty ManualUCIReport
	key, err := manualKey(keyPath)
	if err != nil {
		return empty, ErrSnapshot
	}
	defer clear(key)
	tmp, err := os.MkdirTemp("/tmp", "wb-uci-check-*")
	if err != nil {
		return empty, ErrSnapshot
	}
	report, err := verifyManualUCI(archive, config, filepath.Join(tmp, "restored"), key)
	if os.RemoveAll(tmp) != nil {
		return empty, ErrSnapshot
	}
	return report, err
}

func verifyManualUCI(archive, config, offline string, key []byte) (ManualUCIReport, error) {
	var empty ManualUCIReport
	if restoreManualUCI(archive, offline, key) != nil {
		return empty, ErrSnapshot
	}
	restored, err := collectManualUCI(offline)
	defer clearBundle104(restored)
	if err != nil {
		return empty, ErrSnapshot
	}
	live, err := collectManualUCI(config)
	defer clearBundle104(live)
	if err != nil {
		return empty, ErrSnapshot
	}
	if !matches104(live, restored) || !bytes.Equal(live.Entities, restored.Entities) {
		return empty, ErrManualUCIChanged
	}
	return ManualUCIReport{Files: len(restored.Secrets), RestoreVerified: true}, nil
}
