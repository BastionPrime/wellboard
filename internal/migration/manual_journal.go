package migration

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wellboard/wellboard/internal/backup"
	"golang.org/x/sys/unix"
)

const journalProduct = "wellboard-manual-rollback-v2"
const journalLimit = 64 << 10

var errManualJournalOpen = errors.New("cannot open protected rollback journal")

type manualJournal struct {
	Candidate                                          string `json:",omitempty"`
	Services                                           ManualServicePlan
	Root, Backup, Slot, Archive, Scratch, Kit, Receipt string
	ProgramSHA, ControllerSHA, Pin                     string
	TrackShutdown                                      bool   `json:",omitempty"`
	Hold                                               string `json:",omitempty"`
	NikkiPage                                          string `json:",omitempty"`
}

func (j manualJournal) valid(keyDir string) bool {
	return j.Services.Valid() && validReceiptHash(j.ProgramSHA) && validReceiptHash(j.ControllerSHA) && validReceiptHash(j.Pin) && privateDir(j.Receipt) && manualReceiptLayout(j.Root, j.Receipt, j.Backup, j.Slot, j.Archive, keyDir, j.Scratch, j.Kit)
}

type manualRecord interface {
	comparable
	validRecord(string, string) bool
}

type manualJournalRecord[T manualRecord] struct {
	KeyDir  string
	Journal T
}

func (j manualJournal) validRecord(keyDir, product string) bool {
	if product == serviceProduct {
		return j.Services.Valid() && j == (manualJournal{Services: j.Services})
	}
	if j.Hold != "" && !manualHoldArgs(append([]string{"add"}, strings.Split(j.Hold, " ")...), "add") {
		return false
	}
	return product == journalProduct && j.valid(keyDir) && validNikkiPage(j.NikkiPage) && (!j.TrackShutdown || j.Services.WellBoard)
}

func openManualJournal[T manualRecord](path, keyDir string, key []byte, product string) (T, error) {
	var empty T
	info, err := os.Lstat(path)
	if err != nil || info.Mode() != 0600 {
		return empty, ErrSnapshot
	}
	data, err := readLegacy(path, journalLimit, true)
	if err != nil {
		return empty, err
	}
	defer clear(data)
	bundle, err := backup.Open(data, key)
	if err != nil {
		return empty, errors.Join(ErrSnapshot, errManualJournalOpen)
	}
	defer clearBundle104(bundle)
	if bundle.Schema != 1 || bundle.Product != product || len(bundle.Secrets) != 0 || len(bundle.Dependencies) != 0 {
		return empty, ErrSnapshot
	}
	var record manualJournalRecord[T]
	if json.Unmarshal(bundle.Entities, &record) != nil || record.KeyDir != keyDir || !record.Journal.validRecord(keyDir, product) {
		return empty, ErrSnapshot
	}
	canonical, err := json.Marshal(record)
	if err != nil || !bytes.Equal(canonical, bundle.Entities) {
		return empty, ErrSnapshot
	}
	return record.Journal, nil
}

func readManualJournal(keyDir string) (manualJournal, error) {
	j, err := readManualRecord[manualJournal](keyDir, journalProduct, "journal.wbk")
	if err != nil {
		return manualJournal{}, err
	}
	plan, err := savedManualServices(keyDir)
	if err != nil || j.Services != plan {
		return manualJournal{}, ErrSnapshot
	}
	return j, nil
}

func readManualRecord[T manualRecord](keyDir, product, name string) (T, error) {
	var empty T
	if !privateDir(keyDir) {
		return empty, ErrSnapshot
	}
	key, err := manualKey(filepath.Join(keyDir, "uci.key"))
	if err != nil {
		return empty, err
	}
	defer clear(key)
	return openManualJournal[T](filepath.Join(keyDir, name), keyDir, key, product)
}

func writeManualJournal(keyDir string, j manualJournal) error {
	return writeManualJournalWithSync(keyDir, j, sync104)
}

func writeManualJournalWithSync(keyDir string, j manualJournal, syncDir func(string) error) error {
	plan, err := savedManualServices(keyDir)
	if err != nil || plan != j.Services {
		return ErrSnapshot
	}
	return writeManualRecord(keyDir, j, journalProduct, "journal.wbk", syncDir, func() error {
		saved, err := savedManualServices(keyDir)
		if err != nil || saved != plan {
			return ErrSnapshot
		}
		return nil
	})
}

func writeManualRecord[T manualRecord](keyDir string, j T, product, name string, syncDir func(string) error, beforePublish func() error) error {
	if beforePublish == nil || syncDir == nil || !privateDir(keyDir) || !j.validRecord(keyDir, product) {
		return ErrSnapshot
	}
	dest := filepath.Join(keyDir, name)
	if _, err := os.Lstat(dest); err == nil {
		saved, e := readManualRecord[T](keyDir, product, name)
		if e != nil || saved != j || beforePublish() != nil {
			return ErrSnapshot
		}
		if syncDir(keyDir) != nil {
			return ErrSnapshotPublished
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return ErrSnapshot
	}
	key, err := manualKey(filepath.Join(keyDir, "uci.key"))
	if err != nil {
		return err
	}
	defer clear(key)
	raw, err := json.Marshal(manualJournalRecord[T]{KeyDir: keyDir, Journal: j})
	if err != nil {
		return ErrSnapshot
	}
	data, err := backup.Seal(backup.Bundle{Schema: 1, Product: product, Created: time.Now().UTC(), Entities: raw}, key)
	if err != nil || len(data) > journalLimit {
		return ErrSnapshot
	}
	defer clear(data)
	tmp, err := os.MkdirTemp(keyDir, ".wb-journal-*")
	if err != nil {
		return ErrSnapshot
	}
	defer os.RemoveAll(tmp)
	path := filepath.Join(tmp, name)
	if write104(path, data) != nil {
		return ErrSnapshot
	}
	if saved, err := openManualJournal[T](path, keyDir, key, product); err != nil || saved != j {
		return ErrSnapshot
	}
	if err := beforePublish(); err != nil {
		return err
	}
	if unix.Renameat2(unix.AT_FDCWD, path, unix.AT_FDCWD, dest, unix.RENAME_NOREPLACE) != nil {
		return ErrSnapshot
	}
	if errors.Join(syncDir(tmp), syncDir(keyDir)) != nil {
		return ErrSnapshotPublished
	}
	if saved, err := readManualRecord[T](keyDir, product, name); err != nil || saved != j {
		return ErrSnapshotPublished
	}
	return nil
}

// The caller holds the migration lock and supplies the trusted installation root.
func rollbackManualJournal(root, keyDir string, stopped func() error, firewall func(func() error) error) error {
	if stopped == nil || stopped() != nil || !privateDir(keyDir) {
		return ErrSnapshot
	}
	lock, err := os.OpenFile(keyDir, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return ErrSnapshot
	}
	defer lock.Close()
	if unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return ErrSnapshot
	}
	j, err := readManualJournal(keyDir)
	if err != nil {
		return err
	}
	if j.Root != root {
		return ErrSnapshot
	}
	guard, err := pinShutdown(j, keyDir, stopped)
	if err != nil {
		return err
	}
	if firewall == nil {
		return ErrSnapshot
	}
	restore := func(check func() error) error {
		if err := firewall(check); err != nil {
			return err
		}
		return j.restoreNikkiPage(keyDir, check)
	}
	return rollbackBoundManual(root, j.Backup, j.Slot, j.ProgramSHA, j.ControllerSHA, j.Archive, keyDir, j.Scratch, j.Kit, j.Receipt, j.Pin, j.Hold, guard, restore)
}
