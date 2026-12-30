package migration

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/wellboard/wellboard/internal/model"
)

type ManualInstallInput struct {
	ID, Backup, ProgramSHA, ControllerSHA, Kit, Candidate string
}

func WithActiveManual(input ManualInstallInput, read func() (ServicePIDs104, error), guard func() error, ready func(string) error, stop func(ServicePIDs104, func() error, func() error) error, off func() error, compile, validateInstalled ManualProfileCheck, action func(func() error, func(bool) (string, error)) error, beforeStop func(ServicePIDs104, func() error) error) error {
	if stop == nil || off == nil || compile == nil || validateInstalled == nil || action == nil || beforeStop == nil {
		return ErrSnapshot
	}
	req, err := manualInstallRequest(input.ID, input.Backup, input.ProgramSHA, input.ControllerSHA, input.Kit, input.Candidate)
	if err != nil {
		return err
	}
	verifiedStop := func(want ServicePIDs104, authorized func() error) error {
		return stop(want, authorized, req.selection.verify)
	}
	journal, err := stopPreparedManualWithBeforeStop(req, input.Candidate, compile, read, guard, ready, verifiedStop, beforeStop)
	if err != nil {
		return err
	}
	req.selection.frozen = true
	req.selection.read = nil
	record, err := stoppingManualRecord(req.control)
	if err != nil || record.KeyDir != filepath.Join(filepath.Dir(req.control), "wb-keys-"+input.ID) {
		return ErrSnapshot
	}
	check := func() error {
		if err := guard(); err != nil {
			return err
		}
		if err := off(); err != nil {
			return err
		}
		return ready(input.ID)
	}
	if err := activateManualStop(req.control, input.Candidate, journal, check, req.history); err != nil {
		return err
	}
	active, err := pinShutdown(journal, record.KeyDir, func() error {
		if err := check(); err != nil {
			return err
		}
		current, err := currentManualRecord(req.control)
		if err != nil || current != record {
			return ErrSnapshotPublished
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := parkActiveProgram(req.control, record, journal, active); err != nil {
		return err
	}
	if err := parkActiveSettings(req.control, record, journal, active); err != nil {
		return err
	}
	if err := installActiveManual(req.control, record, journal, input.Candidate, active, func(base string, args ...string) ([]byte, error) {
		return runManualForwardAPK(journal.Root, journal.Kit, input.Candidate, base, args...)
	}); err != nil {
		return err
	}
	candidateReady := func() error {
		if err := active(); err != nil {
			return err
		}
		report, err := InspectManualJournal(record.KeyDir)
		if err != nil {
			return err
		}
		if report.PackagePhase != "candidate" {
			return ErrAPKInventory
		}
		if err := verifyParkedSettings(journal, record.KeyDir); err != nil {
			return err
		}
		if err := verifyManualCandidateFiles(journal.Root, input.Candidate); err != nil {
			return err
		}
		return active()
	}
	if err := candidateReady(); err != nil {
		return err
	}
	prepare := func(stage, geo string, profile model.Profile) error {
		if err := validateInstalled(stage, geo, profile); err != nil {
			return err
		}
		return stageTrialProfile(stage, record.KeyDir, journal.Pin, candidateReady)
	}
	if err := checkManualProfile(journal.Archive, record.KeyDir, prepare, active, req.selection, nil); err != nil {
		return err
	}
	if err := candidateReady(); err != nil {
		return err
	}
	if err := exchangeManualTrial(journal.Root, record.KeyDir, journal.Pin, true, candidateReady); err != nil {
		return err
	}
	identity := func(running bool) (string, error) {
		if err := guard(); err != nil {
			return "", err
		}
		if current, err := currentManualRecord(req.control); err != nil || current != record {
			return "", ErrSnapshotPublished
		}
		var sha string
		if err := verifyPublishedTrial(journal.Root, record.KeyDir, journal.Pin, running, &sha); err != nil {
			return "", err
		}
		if err := ready(input.ID); err != nil {
			return "", err
		}
		return sha, nil
	}
	return action(candidateReady, identity)
}

func parkActiveProgram(control string, record manualActive, j manualJournal, check func() error) error {
	if check == nil {
		return ErrSnapshot
	}
	config := filepath.Join(j.Root, "etc/config")
	stamps, err := manualUCIStamps(config)
	if err != nil {
		return err
	}
	guard := func() error {
		if err := check(); err != nil {
			return err
		}
		if now, e := manualUCIStamps(config); e != nil || now != stamps {
			return ErrManualUCIChanged
		}
		if !privateDir(j.Scratch) {
			return ErrSnapshot
		}
		if entries, e := os.ReadDir(j.Scratch); e != nil || len(entries) != 0 {
			return ErrSnapshot
		}
		current, err := currentManualRecord(control)
		if err != nil || current != record {
			return ErrSnapshot
		}
		return nil
	}
	verify := func() error {
		if err := guard(); err != nil {
			return err
		}
		saved, err := readManualJournal(record.KeyDir)
		if err != nil || saved != j || !manualReceiptPath(j.Root, control, j.Receipt, j.Backup, j.Archive, j.Scratch, j.Kit, j.Slot, record.KeyDir) {
			return ErrSnapshot
		}
		uci, err := runManualUCI(filepath.Join(j.Root, "etc"), j.Archive, record.KeyDir, false)
		if err != nil {
			return err
		}
		if !uci.RestoreVerified || uci.InstallAuthorized {
			return ErrSnapshot
		}
		report, err := InspectManualJournal(record.KeyDir)
		if err != nil {
			return err
		}
		if report.PackagePhase != "original" {
			return ErrAPKInventory
		}
		return guard()
	}
	if err := verify(); err != nil {
		return err
	}
	if err := moveManualProgram(j.Root, j.Backup, j.Slot, j.ProgramSHA, j.ControllerSHA, false, guard); err != nil {
		return err
	}
	if err := verify(); err != nil {
		return err
	}
	entries, err := os.ReadDir(j.Slot)
	if err != nil || len(entries) != len(manualMoveOrder()) {
		return ErrSnapshot
	}
	return guard()
}

func stopPreparedManualWithBeforeStop(req manualBindRequest, candidate string, compile ManualProfileCheck, read func() (ServicePIDs104, error), guard func() error, ready func(string) error, stop, beforeStop func(ServicePIDs104, func() error) error) (manualJournal, error) {
	return stopPreparedManualWithSteps(req, candidate, compile, read, guard, ready, stop, beforeStop, checkManualInstall, stageManualStop)
}

func stopPreparedManualWithSteps(
	req manualBindRequest, candidate string, compile ManualProfileCheck, read func() (ServicePIDs104, error), guard func() error, ready func(string) error,
	stop, beforeStop func(ServicePIDs104, func() error) error,
	preflight func(manualBindRequest, string, func() (ServicePIDs104, error), func() error, bool, ManualProfileCheck) (manualBindRequest, error),
	stage func(manualBindRequest, func() error) (manualJournal, error),
) (manualJournal, error) {
	var empty manualJournal
	if read == nil || guard == nil || ready == nil || stop == nil || beforeStop == nil || !validManualBackupID(req.id) {
		return empty, ErrSnapshot
	}
	check := func() error {
		if err := guard(); err != nil {
			return err
		}
		return ready(req.id)
	}
	if err := check(); err != nil {
		return empty, err
	}
	before, err := read()
	if err != nil {
		return empty, err
	}
	stable := func() error {
		if err := check(); err != nil {
			return err
		}
		now, err := read()
		if err != nil {
			return err
		}
		if now != before {
			return ErrSnapshot
		}
		return nil
	}
	prepared, err := preflight(req, candidate, read, check, true, compile)
	if err != nil {
		return empty, err
	}
	plan, err := before.ManualPlan()
	if err != nil || plan != prepared.services {
		return empty, ErrSnapshot
	}
	if err := stable(); err != nil {
		return empty, err
	}
	probeErr := beforeStop(before, stable)
	stableErr := stable()
	if probeErr != nil && stableErr != nil {
		return empty, errors.Join(probeErr, stableErr)
	}
	if probeErr != nil {
		return empty, probeErr
	}
	if stableErr != nil {
		return empty, stableErr
	}
	if prepared.selection != req.selection || prepared.history != req.history || !req.history.valid() {
		return empty, ErrSnapshot
	}
	if err := prepared.selection.verify(); err != nil {
		return empty, err
	}
	prepared.candidate = candidate
	journal, err := stage(prepared, stable)
	if err != nil {
		return empty, err
	}
	key := filepath.Join(filepath.Dir(req.control), "wb-keys-"+req.id)
	record, err := stoppingManualRecord(req.control)
	if err != nil || record.KeyDir != key {
		return empty, ErrSnapshotPublished
	}
	checked, err := readManualJournal(key)
	if err != nil || checked != journal {
		return empty, ErrSnapshotPublished
	}
	config := filepath.Join(req.root, "etc/config")
	stamps, err := manualUCIStamps(config)
	if err != nil {
		return empty, err
	}
	authorized := func() error {
		if err := check(); err != nil {
			return err
		}
		if now, err := manualUCIStamps(config); err != nil || now != stamps {
			return ErrManualUCIChanged
		}
		current, err := stoppingManualRecord(req.control)
		if err != nil || current != record {
			return ErrSnapshotPublished
		}
		for _, dir := range []string{journal.Scratch, journal.Slot} {
			if !privateDir(dir) {
				return ErrSnapshot
			}
			entries, e := os.ReadDir(dir)
			if e != nil || len(entries) != 0 {
				return ErrSnapshot
			}
		}
		return nil
	}
	if err := verifyStoppedOrigin(journal, key, authorized, false); err != nil {
		return empty, err
	}
	if err := VerifyManualCandidateKit(candidate); err != nil {
		return empty, err
	}
	if err := stable(); err != nil {
		return empty, err
	}
	if err := authorized(); err != nil {
		return empty, err
	}
	if err := prepared.selection.verify(); err != nil {
		return empty, err
	}
	if !req.history.valid() {
		return empty, ErrManualTreeChanged
	}
	if err := journal.checkNikkiPage(); err != nil {
		return empty, err
	}
	if err := stop(before, authorized); err != nil {
		return empty, err
	}
	if err := authorized(); err != nil {
		return empty, err
	}
	current, err := read()
	if err != nil || current != (ServicePIDs104{}) {
		return empty, ErrSnapshot
	}
	if err := authorized(); err != nil {
		return empty, err
	}
	return journal, nil
}
