package migration

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
	"golang.org/x/sys/unix"
)

const trialLimit104 = int64(5 * time.Minute)

var bootID104 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

type trialClock104 struct {
	boot  string
	nanos int64
}

func currentTrialClock104() (trialClock104, error) {
	raw, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	var ts unix.Timespec
	if err != nil || len(raw) != 37 || raw[36] != '\n' || !bootID104.Match(raw[:36]) || unix.ClockGettime(unix.CLOCK_BOOTTIME, &ts) != nil || ts.Nano() <= 0 {
		return trialClock104{}, ErrSnapshot
	}
	return trialClock104{string(raw[:36]), ts.Nano()}, nil
}

type trialRecord104 struct {
	Boot    string `json:"boot"`
	Started int64  `json:"started"`
	Binding string `json:"binding"`
}

type trial104 struct {
	slot, recovery string
	clock          func() (trialClock104, error)
}

func systemTrial104() trial104 {
	return trial104{"/etc/.wellboard-uci104", Recovery104, currentTrialClock104}
}

func trialDigest104(binding, boot string, started int64) string {
	return store.Digest([]byte(binding + boot + strconv.FormatInt(started, 10)))
}

func (t trial104) binding(slot string) (string, error) {
	if !privateDir(slot) || !privateDir(t.recovery) {
		return "", ErrSnapshot
	}
	var sums string
	for _, path := range []string{filepath.Join(t.recovery, "receipt.json"), filepath.Join(slot, "manifest.json"), filepath.Join(slot, "boot.json"), filepath.Join(slot, "data.sha256")} {
		data, err := readLegacy(path, 1024, true)
		if err != nil || len(data) == 0 {
			return "", ErrSnapshot
		}
		sums += store.Digest(data)
	}
	return store.Digest([]byte(sums)), nil
}

// The journal and the original settings are published by the same directory rename.
func (t trial104) stage(tmp string) error {
	binding, err := t.binding(tmp)
	if err != nil {
		return err
	}
	now, err := t.clock()
	if err != nil || now.nanos <= 0 || !bootID104.MatchString(now.boot) {
		return ErrSnapshot
	}
	raw, err := json.Marshal(trialRecord104{now.boot, now.nanos, trialDigest104(binding, now.boot, now.nanos)})
	if err != nil {
		return ErrSnapshot
	}
	return write104(filepath.Join(tmp, "trial.pending"), raw)
}

func (t trial104) status() (string, error) {
	binding, err := t.binding(t.slot)
	if err != nil {
		return "", err
	}
	state := ""
	var record trialRecord104
	for _, phase := range []string{"pending", "recovering", "restored", "confirmed"} {
		path := filepath.Join(t.slot, "trial."+phase)
		st, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || st.Mode() != 0600 || state != "" {
			return "", ErrSnapshot
		}
		data, err := readLegacy(path, 512, true)
		if err != nil || !model.StrictJSON(data, &record) || record.Binding != trialDigest104(binding, record.Boot, record.Started) || record.Started <= 0 || !bootID104.MatchString(record.Boot) {
			return "", ErrSnapshot
		}
		state = phase
	}
	switch state {
	case "restored", "recovering", "confirmed":
		return state, nil
	case "pending":
		now, err := t.clock()
		if err != nil || now.boot != record.Boot || now.nanos < record.Started || now.nanos-record.Started >= trialLimit104 {
			return "due", nil
		}
		return state, nil
	default:
		return "", ErrSnapshot
	}
}

func (t trial104) move(from, to string) error {
	if err := unix.Renameat2(unix.AT_FDCWD, filepath.Join(t.slot, "trial."+from), unix.AT_FDCWD, filepath.Join(t.slot, "trial."+to), unix.RENAME_NOREPLACE); err != nil {
		return ErrSnapshot
	}
	if sync104(t.slot) != nil {
		return ErrSnapshotPublished
	}
	return nil
}

// The watcher stays armed throughout validation, including release of the
// temporary LAN guard. Only the final durable rename cancels automatic rollback.
func (t trial104) confirm(validate func() error) error {
	state, err := t.status()
	if err != nil || validate == nil {
		return ErrSnapshot
	}
	if state == "confirmed" {
		if sync104(t.slot) != nil {
			return ErrSnapshotPublished
		}
		return nil
	}
	if state != "pending" {
		return ErrSnapshot
	}
	path := filepath.Join(t.slot, "trial.pending")
	before, err := readLegacy(path, 512, true)
	if err != nil {
		return ErrSnapshot
	}
	if err := validate(); err != nil {
		return err
	}
	after, err := readLegacy(path, 512, true)
	if err != nil || string(after) != string(before) {
		return ErrSnapshot
	}
	if state, err = t.status(); err != nil || state != "pending" {
		return ErrSnapshot
	}
	return t.move("pending", "confirmed")
}

// All transitions run under the same migration and service locks as the package swap.
func (t trial104) recover(force bool, rollback func() error) (string, error) {
	state, err := t.status()
	if err != nil || rollback == nil {
		return "", ErrSnapshot
	}
	if state == "confirmed" {
		if force {
			return state, ErrRollbackExists
		}
		return state, nil
	}
	if state == "restored" {
		if force {
			return state, rollback()
		}
		return state, nil
	}
	if state == "pending" && !force {
		return state, nil
	}
	if state != "recovering" {
		if err := t.move("pending", "recovering"); err != nil {
			return "", err
		}
	}
	if err := rollback(); err != nil {
		return "recovering", err
	}
	if state, err := t.status(); err != nil || state != "recovering" {
		return "", ErrSnapshot
	}
	if err := t.move("recovering", "restored"); err != nil {
		return "", err
	}
	return "restored", nil
}

func RunRollback104(rollback func() error) error {
	_, err := systemTrial104().recover(true, rollback)
	return err
}

func RecoveryTransit104() (string, string, error) {
	return systemTrial104().transit()
}

func PendingTransit104() (string, string, error) {
	return systemTrial104().transitFor("pending")
}

func (t trial104) transit() (string, string, error) {
	return t.transitFor("recovering")
}

func (t trial104) transitFor(phase string) (string, string, error) {
	state, err := t.status()
	if err != nil || state != phase && !(phase == "recovering" && state == "restored") {
		return "", "", ErrSnapshot
	}
	if state == "restored" {
		return "", "", nil
	}
	raw, err := readLegacy(filepath.Join(t.recovery, "receipt.json"), 1024, true)
	var record recoveryRecord104
	if err != nil || !model.StrictJSON(raw, &record) || !record.Services.valid() {
		return "", "", ErrAPKKit
	}
	lan := record.Services.NikkiLAN
	if lan == "" || lan == "router-only:" {
		return "", "", nil
	}
	trial, err := readLegacy(filepath.Join(t.slot, "trial."+phase), 512, true)
	if err != nil {
		return "", "", err
	}
	return lan, store.Digest(trial), nil
}

func RecoverTrial104(rollback func() error) (string, error) {
	if VerifyRecovery104() != nil {
		return "", ErrAPKKit
	}
	return systemTrial104().recover(false, rollback)
}
