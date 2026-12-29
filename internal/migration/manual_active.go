package migration

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/wellboard/wellboard/internal/store"
	"golang.org/x/sys/unix"
)

// A fresh key directory is required for every trial. Only the installer may
// arm it, under the same migration lock used for completion and rollback.
type manualActive struct {
	KeyDir  string `json:"key_dir"`
	Journal string `json:"journal_sha256"`
}

func manualRecordIdentity(control, keyDir string) (manualActive, error) {
	var empty manualActive
	if !privateDir(control) || !privateDir(keyDir) || control == keyDir || filepath.Dir(control) != filepath.Dir(keyDir) {
		return empty, ErrSnapshot
	}
	digest, err := manualJournalDigest(keyDir)
	if err != nil {
		return empty, err
	}
	return manualActive{KeyDir: keyDir, Journal: digest}, nil
}

func manualJournalDigest(keyDir string) (string, error) {
	data, err := readLegacy(filepath.Join(keyDir, "journal.wbk"), journalLimit, true)
	if err != nil {
		return "", err
	}
	defer clear(data)
	return store.Digest(data), nil
}

func manualClosedPath(control, keyDir string) string {
	return filepath.Join(control, "closed-"+store.Digest([]byte(keyDir)))
}

func manualActiveRecord(control, keyDir string) (manualActive, error) {
	for _, path := range []string{filepath.Join(control, manualInstalled), filepath.Join(control, "resuming.json"), filepath.Join(control, "stopping.json"), manualClosedPath(control, keyDir), filepath.Join(control, "restored.json"), filepath.Join(control, "starting.json"), filepath.Join(control, "checking.json")} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return manualActive{}, ErrRollbackExists
		}
	}
	return manualRecordIdentity(control, keyDir)
}

func currentManualRecord(control string) (manualActive, error) {
	record, err := readManualMarker(control, "active.json")
	if err != nil {
		return manualActive{}, err
	}
	want, err := manualActiveRecord(control, record.KeyDir)
	if err != nil || record != want {
		return manualActive{}, ErrSnapshot
	}
	return record, nil
}

func readManualMarker(control, name string) (manualActive, error) {
	var record, empty manualActive
	if !privateDir(control) {
		return empty, ErrSnapshot
	}
	path := filepath.Join(control, name)
	st, err := os.Lstat(path)
	if err != nil || st.Mode() != 0600 {
		return empty, ErrSnapshot
	}
	raw, err := readLegacy(path, 4096, true)
	if err != nil || json.Unmarshal(raw, &record) != nil {
		return empty, ErrSnapshot
	}
	canonical, err := json.Marshal(record)
	if err != nil || !bytes.Equal(raw, canonical) {
		return empty, ErrSnapshot
	}
	want, err := manualRecordIdentity(control, record.KeyDir)
	if err != nil || record != want {
		return empty, ErrSnapshot
	}
	return record, nil
}

func activeManualJournal(control string) (string, error) {
	record, err := currentManualRecord(control)
	if err != nil {
		return "", err
	}
	if _, err := readManualJournal(record.KeyDir); err != nil {
		return "", err
	}
	return record.KeyDir, nil
}

func publishManualMarker(control, keyDir, name string, verify func() error) error {
	if verify == nil || (name != "active.json" && name != "stopping.json") {
		return ErrSnapshot
	}
	record, err := manualActiveRecord(control, keyDir)
	if err != nil {
		return err
	}
	j, err := readManualJournal(keyDir)
	if err != nil {
		return err
	}
	matchesPrepared := func() bool {
		id, err := manualBackupID(control)
		if err != nil {
			return false
		}
		archive, key, err := preparedManualPaths(control, id)
		return err == nil && key == keyDir && archive == j.Archive
	}
	if !matchesPrepared() {
		return ErrSnapshot
	}
	if !manualReceiptPath(j.Root, control, j.Receipt, j.Backup, j.Archive, j.Scratch, j.Kit, j.Slot, keyDir) {
		return ErrSnapshot
	}
	if name == "stopping.json" {
		if _, err := os.Lstat(filepath.Join(control, "active.json")); !errors.Is(err, os.ErrNotExist) {
			return ErrRollbackExists
		}
	}
	path := filepath.Join(control, name)
	if _, e := os.Lstat(path); e == nil {
		if cur, e := currentManualRecord(control); e != nil || cur != record {
			return ErrRollbackExists
		}
		if sync104(control) != nil {
			return ErrSnapshotPublished
		}
		return nil
	} else if !errors.Is(e, os.ErrNotExist) {
		return ErrSnapshot
	}
	raw, err := json.Marshal(record)
	if err != nil || len(raw) > 4096 {
		return ErrSnapshot
	}
	tmp, err := os.MkdirTemp(control, ".arm-*")
	if err != nil {
		return ErrSnapshot
	}
	defer os.RemoveAll(tmp)
	staged := filepath.Join(tmp, name)
	if write104(staged, raw) != nil || sync104(keyDir) != nil || sync104(filepath.Dir(control)) != nil {
		return ErrSnapshot
	}
	if err := verify(); err != nil {
		return err
	}
	if cur, e := manualActiveRecord(control, keyDir); e != nil || cur != record || !matchesPrepared() {
		return ErrSnapshot
	}
	if name == "stopping.json" {
		if _, err := os.Lstat(filepath.Join(control, "active.json")); !errors.Is(err, os.ErrNotExist) {
			return ErrRollbackExists
		}
	}
	if unix.Renameat2(unix.AT_FDCWD, staged, unix.AT_FDCWD, path, unix.RENAME_NOREPLACE) != nil {
		return ErrRollbackExists
	}
	if errors.Join(sync104(tmp), sync104(control)) != nil {
		return ErrSnapshotPublished
	}
	if name == "stopping.json" {
		if cur, e := stoppingManualRecord(control); e != nil || cur != record {
			return ErrSnapshotPublished
		}
		return nil
	}
	if cur, e := currentManualRecord(control); e != nil || cur != record {
		return ErrSnapshotPublished
	}
	return nil
}

type manualStage uint8

const (
	manualRestored manualStage = iota + 1
	manualStarting
	manualChecking
	manualClosed
)

func advanceManualMarker(control, keyDir string, stage manualStage, syncDir func(string) error) error {
	return advanceManualStartPath(control, keyDir, stage, syncDir, false)
}

func advanceManualStartPath(control, keyDir string, stage manualStage, syncDir func(string) error, resuming bool) error {
	if resuming && stage != manualChecking {
		return ErrSnapshot
	}
	if syncDir == nil || !privateDir(control) || !privateDir(keyDir) || stage < manualRestored || stage > manualClosed {
		return ErrSnapshot
	}
	if _, err := os.Lstat(filepath.Join(control, manualInstalled)); !errors.Is(err, os.ErrNotExist) {
		return ErrRollbackExists
	}
	if _, err := os.Lstat(filepath.Join(control, "stopping.json")); !errors.Is(err, os.ErrNotExist) {
		return ErrRollbackExists
	}
	start, other := "starting.json", "resuming.json"
	if resuming {
		start, other = other, start
	}
	if _, err := os.Lstat(filepath.Join(control, other)); !errors.Is(err, os.ErrNotExist) {
		return ErrRollbackExists
	}
	names := []string{filepath.Join(control, "active.json"), filepath.Join(control, "restored.json"), filepath.Join(control, start), filepath.Join(control, "checking.json"), manualClosedPath(control, keyDir)}
	from, to := names[stage-1], names[stage]
	for _, path := range names {
		if path == from || path == to {
			continue
		}
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return ErrSnapshot
		}
	}
	if _, err := os.Lstat(from); err == nil {
		cur, e := readManualMarker(control, filepath.Base(from))
		if e != nil || cur.KeyDir != keyDir {
			return ErrSnapshot
		}
		if _, e := readManualJournal(keyDir); e != nil {
			return e
		}
		if unix.Renameat2(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_NOREPLACE) != nil {
			return ErrSnapshot
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return ErrSnapshot
	}
	// If rename succeeded before a crash or failed fsync, retry only the sync.
	cur, err := readManualMarker(control, filepath.Base(to))
	if err != nil || cur.KeyDir != keyDir {
		return ErrSnapshot
	}
	if syncDir(control) != nil {
		return ErrSnapshotPublished
	}
	return nil
}

func finishManualJournal(control, keyDir string) error {
	return advanceManualMarker(control, keyDir, manualClosed, sync104)
}

func recoverActiveManual(root, control string, stopped func() error, firewall func(func() error) error, clean func() error) error {
	if stopped == nil || firewall == nil || clean == nil || stopped() != nil {
		return ErrSnapshot
	}
	current, err := currentManualRecord(control)
	if err != nil {
		return err
	}
	keyDir := current.KeyDir
	if _, err := InspectManualJournal(keyDir); err != nil {
		return err
	}
	strict := false
	guard := func() error {
		if err := stopped(); err != nil {
			return err
		}
		if strict {
			if err := clean(); err != nil {
				return err
			}
		}
		if record, e := currentManualRecord(control); e != nil || record != current {
			return ErrSnapshot
		}
		return nil
	}
	transition := func(check func() error) error {
		if err := firewall(check); err != nil {
			return err
		}
		strict = true
		return check()
	}
	if err := rollbackManualJournal(root, keyDir, guard, transition); err != nil {
		return err
	}
	if !strict {
		return ErrSnapshot
	}
	if err := guard(); err != nil {
		return err
	}
	return advanceManualMarker(control, keyDir, manualRestored, sync104)
}
