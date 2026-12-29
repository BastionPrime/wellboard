package migration

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/wellboard/wellboard/internal/store"
	"golang.org/x/sys/unix"
)

func stoppingManualRecord(control string) (manualActive, error) {
	record, err := readManualMarker(control, "stopping.json")
	if err != nil {
		return manualActive{}, err
	}
	for _, path := range []string{filepath.Join(control, manualInstalled), filepath.Join(control, "active.json"), filepath.Join(control, "restored.json"), filepath.Join(control, "starting.json"), filepath.Join(control, "resuming.json"), filepath.Join(control, "checking.json"), manualClosedPath(control, record.KeyDir)} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return manualActive{}, ErrRollbackExists
		}
	}
	return record, nil
}

func advanceStoppingManual(control, keyDir string, abort bool, verify func() error, syncDir func(string) error) error {
	if verify == nil || syncDir == nil {
		return ErrSnapshot
	}
	rec, err := stoppingManualRecord(control)
	if err != nil || rec.KeyDir != keyDir {
		return ErrSnapshot
	}
	if _, err := readManualJournal(keyDir); err != nil {
		return err
	}
	if err := verify(); err != nil {
		return err
	}
	if got, err := stoppingManualRecord(control); err != nil || got != rec {
		return ErrSnapshot
	}
	name := "active.json"
	if abort {
		name = "resuming.json"
	}
	if unix.Renameat2(unix.AT_FDCWD, filepath.Join(control, "stopping.json"), unix.AT_FDCWD, filepath.Join(control, name), unix.RENAME_NOREPLACE) != nil {
		return ErrRollbackExists
	}
	if syncDir(control) != nil {
		return ErrSnapshotPublished
	}
	if got, err := readManualMarker(control, name); err != nil || got != rec {
		return ErrSnapshotPublished
	}
	return nil
}

// With the installer and procd locks held, only this path can grant the first package change.
func activateManualStop(control, candidate string, want manualJournal, stopped func() error, history *shutdownHistory) error {
	if stopped == nil || stopped() != nil {
		return ErrSnapshot
	}
	rec, err := stoppingManualRecord(control)
	if err != nil {
		return err
	}
	j, err := readManualJournal(rec.KeyDir)
	if err != nil || j != want || j.Candidate != "" && j.Candidate != candidate {
		return ErrSnapshot
	}
	return advanceStoppingManual(control, rec.KeyDir, false, func() error {
		if err := VerifyManualCandidateKit(candidate); err != nil {
			return err
		}
		return sealStoppedOrigin(j, rec, func() error {
			if got, err := stoppingManualRecord(control); err != nil || got != rec || !history.valid() {
				return ErrSnapshot
			}
			return stopped()
		}, func(rules manualPairRules, guard func() error) error {
			if rules.cache {
				rules.history = history
			}
			if err := checkStoppedOrigin(j, rec.KeyDir, guard, rules); err != nil {
				return err
			}
			return VerifyManualCandidateKit(candidate)
		})
	}, sync104)
}

func verifyStoppedOrigin(j manualJournal, key string, check func() error, resuming bool) error {
	var rules manualPairRules
	if resuming {
		var err error
		rules, err = restartPairRules(j, key, true)
		if err != nil {
			return err
		}
	} else if !keepMissing(filepath.Join(key, shutdownFile)) {
		return ErrRollbackExists
	}
	return checkStoppedOrigin(j, key, check, rules)
}

func checkStoppedOrigin(j manualJournal, key string, check func() error, rules manualPairRules) error {
	if entries, err := os.ReadDir(j.Slot); err != nil || len(entries) != 0 {
		return ErrSnapshot
	}
	state, binding, err := verifyManualOrigin(j.Root, j.Backup, j.ProgramSHA, j.ControllerSHA, j.Archive, key, j.Kit, check, rules)
	if err != nil {
		return err
	}
	if _, err := readManualReceipt(j.Receipt, j.Pin, binding); err != nil {
		return err
	}
	raw, err := encodeManualReceipt(state, binding)
	if err != nil || store.Digest(raw) != j.Pin {
		return ErrAPKInventory
	}
	return check()
}

// No packages have changed yet. Resume only missing services; never run apk here.
func cancelManualStop(root, control string, check func() error) error {
	rec, err := stoppingManualRecord(control)
	if err != nil {
		return err
	}
	j, err := readManualJournal(rec.KeyDir)
	if err != nil || j.Root != root || !manualReceiptPath(root, control, j.Receipt, j.Backup, j.Archive, j.Scratch, j.Kit, j.Slot, rec.KeyDir) {
		return ErrSnapshot
	}
	return advanceStoppingManual(control, rec.KeyDir, true, func() error {
		if err := verifyStoppedOrigin(j, rec.KeyDir, check, true); err != nil {
			return err
		}
		if got, err := stoppingManualRecord(control); err != nil || got != rec {
			return ErrSnapshot
		}
		return check()
	}, sync104)
}

type ManualStopWatch struct {
	approval         *manualApprovalPin
	observedStopping bool
	pinned           manualActive
	active           bool
}

func (w *ManualStopWatch) bind(record manualActive) error {
	if w == nil || record.KeyDir == "" || !validReceiptHash(record.Journal) {
		return ErrSnapshot
	}
	if w.pinned == (manualActive{}) {
		w.pinned = record
	}
	if w.pinned != record {
		return ErrSnapshot
	}
	return nil
}

func watchCanRegister(control, key string) error {
	for _, name := range []string{manualInstalled, "stopping.json", "resuming.json", "active.json", "restored.json", "starting.json", "checking.json", filepath.Base(manualClosedPath(control, key))} {
		if _, err := os.Lstat(filepath.Join(control, name)); !errors.Is(err, os.ErrNotExist) {
			return ErrRollbackExists
		}
	}
	return nil
}

func (w *ManualStopWatch) Observe(id string) error {
	if w == nil || !validManualBackupID(id) || os.Getuid() != 0 || os.Geteuid() != 0 {
		return ErrSnapshot
	}
	control, err := manualWorkspace("/root", false)
	if err != nil {
		return err
	}
	return w.observeStage(control, id)
}

func (w *ManualStopWatch) observeStage(control, id string) error {
	if w == nil || !validManualBackupID(id) || !privateDir(control) {
		return ErrSnapshot
	}
	key := filepath.Join(filepath.Dir(control), "wb-keys-"+id)
	if !w.Armed() {
		_, got, err := preparedManualPaths(control, id)
		if err != nil || got != key {
			return ErrSnapshot
		}
		if _, err := os.Lstat(filepath.Join(control, "stopping.json")); errors.Is(err, os.ErrNotExist) {
			return watchCanRegister(control, key)
		}
	} else if _, err := os.Lstat(filepath.Join(control, "active.json")); err == nil {
		if !w.observedStopping {
			return ErrSnapshot
		}
		rec, err := currentManualRecord(control)
		if err != nil || rec.KeyDir != key || rec != w.pinned {
			return ErrSnapshot
		}
		w.active = true
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return ErrSnapshot
	}
	if w.active {
		return ErrSnapshot
	}
	rec, err := stoppingManualRecord(control)
	if err != nil || rec.KeyDir != key {
		return ErrSnapshot
	}
	if err := w.bind(rec); err != nil {
		return err
	}
	w.observedStopping = true
	return nil
}

func (w *ManualStopWatch) Armed() bool { return w != nil && w.pinned != (manualActive{}) }

func (w *ManualStopWatch) Check(id string, waiting bool) error {
	if os.Getuid() != 0 || os.Geteuid() != 0 || !validManualBackupID(id) {
		return ErrSnapshot
	}
	if _, _, err := manualBuildPins(); err != nil {
		return err
	}
	control, err := manualWorkspace("/root", false)
	if err != nil {
		return err
	}
	key := filepath.Join(filepath.Dir(control), "wb-keys-"+id)
	if waiting {
		if err := watchCanRegister(control, key); err != nil {
			return err
		}
		_, got, err := preparedManualPaths(control, id)
		if err != nil || got != key {
			return ErrSnapshot
		}
		_, err = savedManualServices(key)
		return err
	}
	if w == nil {
		return ErrSnapshot
	}
	next := *w
	stage, err := next.watchStage("/", control, id)
	if err != nil {
		return err
	}
	if stage == "active.json" {
		return ErrRollbackExists
	}
	*w = next
	return nil
}

func (w *ManualStopWatch) watchStage(root, control, id string) (string, error) {
	if w == nil || !validManualBackupID(id) || !privateDir(control) {
		return "", ErrSnapshot
	}
	base := filepath.Dir(control)
	key := filepath.Join(base, "wb-keys-"+id)
	if _, err := os.Lstat(filepath.Join(control, manualInstalled)); !errors.Is(err, os.ErrNotExist) {
		return "", ErrSnapshot
	}
	if _, err := os.Lstat(manualClosedPath(control, key)); !errors.Is(err, os.ErrNotExist) {
		return "", ErrSnapshot
	}
	stage := ""
	for _, name := range []string{"stopping.json", "resuming.json", "active.json", "restored.json", "starting.json", "checking.json"} {
		if _, err := os.Lstat(filepath.Join(control, name)); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil || stage != "" || name == "checking.json" {
			return "", ErrSnapshot
		}
		stage = name
	}
	if stage == "" {
		return "", ErrSnapshot
	}
	rec, err := readManualMarker(control, stage)
	if err != nil || rec.KeyDir != key {
		return "", ErrSnapshot
	}
	j, err := readManualJournal(key)
	if err != nil || j.Root != root || j.Archive != filepath.Join(base, "wb-archive-"+id) || !manualReceiptPath(root, control, j.Receipt, j.Backup, j.Archive, j.Scratch, j.Kit, j.Slot, key) {
		return "", ErrSnapshot
	}
	if err := w.bind(rec); err != nil {
		return "", err
	}
	return stage, nil
}

func (w *ManualStopWatch) RestoreIfActive(id string, stopped func() error, firewall func(func() error) error, clean func() error) error {
	if os.Getuid() != 0 || os.Geteuid() != 0 || os.Getgid() != os.Getegid() {
		return ErrSnapshot
	}
	control, err := manualWorkspace("/root", false)
	if err != nil {
		return err
	}
	return w.restoreIfActive("/", control, id, stopped, firewall, clean)
}

func (w *ManualStopWatch) restoreIfActive(root, control, id string, stopped func() error, firewall func(func() error) error, clean func() error) error {
	stage, err := w.watchStage(root, control, id)
	if err != nil || stage != "active.json" {
		return err
	}
	if stopped == nil || firewall == nil || clean == nil {
		return ErrSnapshot
	}
	check := func() error {
		if err := stopped(); err != nil {
			return err
		}
		rec, err := currentManualRecord(control)
		if err != nil || rec != w.pinned {
			return ErrSnapshot
		}
		return nil
	}
	if err := recoverActiveManual(root, control, check, firewall, clean); err != nil {
		return err
	}
	stage, err = w.watchStage(root, control, id)
	if err != nil || stage != "restored.json" {
		return ErrSnapshot
	}
	return nil
}

// Check the pinned active record again without advancing the watcher.
func (w *ManualStopWatch) CheckTrialMarker(id string) error {
	if w == nil || !w.active || !w.observedStopping || !w.Armed() || !validManualBackupID(id) || os.Getuid() != 0 || os.Geteuid() != 0 {
		return ErrSnapshot
	}
	control, err := manualWorkspace("/root", false)
	if err != nil {
		return err
	}
	rec, err := currentManualRecord(control)
	if err != nil || rec != w.pinned || rec.KeyDir != filepath.Join(filepath.Dir(control), "wb-keys-"+id) {
		return ErrSnapshot
	}
	return nil
}

func CheckTrialUCI(retry bool) error {
	expected := activeClient104
	if retry {
		expected = committedClient104
	}
	state, err := manualReturnState("/etc/config/wellboard")
	if err != nil || state.Digest != expected || state.Mode != 0644 {
		return ErrAPKConfigConflict
	}
	return nil
}

// Only the watch which observed this transition may authorize stopping a
// running trial. Older journals remain readable for offline recovery only.
func (w *ManualStopWatch) RunningTrialSHA(id string, retry bool) (string, error) {
	if w == nil || !w.active || !w.Armed() || os.Getuid() != 0 || os.Geteuid() != 0 || os.Getgid() != os.Getegid() || !validManualBackupID(id) {
		return "", ErrSnapshot
	}
	control, err := manualWorkspace("/root", false)
	if err != nil {
		return "", err
	}
	var sha string
	expected := activeClient104
	if retry {
		expected = committedClient104
	}
	if err := w.checkTrialFiles("/", control, id, &sha, expected); err != nil {
		return "", err
	}
	return sha, nil
}

func (w *ManualStopWatch) verifyRunningTrial(root, control, id string, coreSHA *string) error {
	return w.checkTrialFiles(root, control, id, coreSHA, activeClient104)
}

func (w *ManualStopWatch) checkTrialFiles(root, control, id string, coreSHA *string, expected string) error {
	if expected != activeClient104 && expected != committedClient104 {
		return ErrSnapshot
	}
	if w == nil || !w.observedStopping || !w.active || !w.Armed() {
		return ErrSnapshot
	}
	check := func() error {
		stage, err := w.watchStage(root, control, id)
		if err != nil || stage != "active.json" {
			return ErrSnapshot
		}
		rec, err := currentManualRecord(control)
		if err != nil || rec != w.pinned {
			return ErrSnapshot
		}
		return nil
	}
	if err := check(); err != nil {
		return err
	}
	key := w.pinned.KeyDir
	j, err := readManualJournal(key)
	if err != nil || j.Candidate == "" || !manualReceiptLayout(root, j.Receipt, j.Backup, j.Slot, j.Archive, key, j.Scratch, j.Kit, j.Candidate) || !manualReceiptPath(root, control, j.Candidate) {
		return ErrSnapshot
	}
	if root == "/" && (filepath.Dir(j.Candidate) != "/root" || !manualBackupPath("/root", j.Candidate)) {
		return ErrSnapshot
	}
	report, err := InspectManualJournal(key)
	if err != nil || report.PackagePhase != "candidate" {
		return ErrAPKInventory
	}
	if err := verifyParkedSettings(j, key); err != nil {
		return err
	}
	if err := verifyManualClientFiles(root, j.Candidate, expected); err != nil {
		return err
	}
	if err := verifyRunningTrial(root, key, j.Pin, coreSHA); err != nil {
		return err
	}
	return check()
}
