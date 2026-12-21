package migration

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/wellboard/wellboard/internal/backup"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
)

const archiveName104 = "profile.wbbackup"

type archive104 struct {
	password  []byte
	inventory Inventory104
}

func (a *archive104) stage(live, dir string) (string, error) {
	before, err := legacyDigest104(live)
	if err != nil {
		return "", err
	}
	dest := filepath.Join(dir, archiveName104)
	inventory, err := backup104(live, dest, a.password, before)
	if err != nil {
		return "", err
	}
	raw, err := readLegacy(dest, maxArchive104, true)
	if err != nil || len(raw) == 0 {
		return "", ErrSnapshot
	}
	a.inventory = inventory
	return store.Digest([]byte(before + store.Digest(raw))), nil
}

func checkArchive104(live, dir string, r recoveryRecord104) error {
	dest := filepath.Join(dir, archiveName104)
	if r.Archive == "" {
		if _, err := os.Lstat(dest); errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return ErrSnapshot
	}
	raw, err := readLegacy(dest, maxArchive104, true)
	if err != nil || len(raw) == 0 {
		return ErrSnapshot
	}
	current, err := legacyDigest104(live)
	if err != nil || store.Digest([]byte(current+store.Digest(raw))) != r.Archive {
		return ErrSnapshot
	}
	return nil
}

func CheckPreparedArchive104(required bool) error {
	raw, err := readLegacy(filepath.Join(Recovery104, "receipt.json"), 1024, true)
	var record recoveryRecord104
	if err != nil || !model.StrictJSON(raw, &record) || !record.Services.valid() || required && record.Archive == "" {
		return ErrAPKKit
	}
	return checkArchive104("/etc/wellboard", Recovery104, record)
}

func StageUpgrade104(source, candidate string, password []byte, readServices func() (ServicePIDs104, error)) (Inventory104, error) {
	var empty Inventory104
	if readServices == nil {
		return empty, ErrSnapshot
	}
	before, err := readServices()
	if err != nil || before.WellBoard != 0 {
		return empty, ErrSnapshot
	}
	if _, err := Preflight104(source, candidate); err != nil {
		return empty, err
	}
	a := archive104{password: password}
	stable := func() (ServicePIDs104, error) {
		got, err := readServices()
		if err != nil || got != before {
			return ServicePIDs104{}, ErrSnapshot
		}
		return got, nil
	}
	if err := prepareRecovery104(source, candidate, stable, &a); err != nil {
		return empty, err
	}
	return a.inventory, nil
}

const PreparedArchive104 = Recovery104 + "/" + archiveName104

func VerifyPreparedPassword104(password []byte) error {
	if VerifyRecovery104() != nil || CheckPreparedArchive104(true) != nil || upgradeMounts104("/") != nil {
		return ErrSnapshot
	}
	return verifyArchivePassword104("/etc/wellboard", PreparedArchive104, password)
}

func verifyArchivePassword104(live, path string, password []byte) error {
	raw, err := readLegacy(path, maxArchive104, true)
	if err != nil {
		return ErrSnapshot
	}
	decoded, err := backup.Open(raw, password)
	if err != nil {
		return ErrSnapshot
	}
	current, err := collect104(live)
	if err != nil || !matches104(decoded, current.Original) {
		return ErrSnapshot
	}
	return nil
}

func VerifyStagedProgram104() error {
	if verifyRecovery104(Recovery104, false) != nil {
		return ErrAPKKit
	}
	raw, err := readLegacy(filepath.Join(Recovery104, "receipt.json"), 1024, true)
	var r recoveryRecord104
	if err != nil || !model.StrictJSON(raw, &r) || r.Archive == "" {
		return ErrAPKKit
	}
	self, err := os.Executable()
	if err != nil {
		return ErrAPKKit
	}
	if _, err := checkAPK104(self, r.Program); err != nil {
		return ErrAPKKit
	}
	return nil
}

func CheckUnstarted104() error {
	for _, path := range []string{systemTrial104().slot, "/etc/.wellboard-104", "/etc/.wellboard-backup104"} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return ErrRollbackExists
		}
	}
	if CheckRecoveryBaseline104() != nil || VerifyCandidateKit104() != nil || CheckPreparedArchive104(true) != nil {
		return ErrRollbackExists
	}
	return nil
}
