package migration

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
	"golang.org/x/sys/unix"
)

type ManualProfileCheck func(stage, geoDir string, profile model.Profile) error

// InspectManualInstall never authorizes a later transition. The installer must
// repeat preflight under its locks before stopping any service.
func InspectManualInstall(id, backup, programSHA, controllerSHA, kit, candidate string, read func() (ServicePIDs104, error), guard func() error, compile ManualProfileCheck) (ManualProjection, error) {
	req, err := manualInstallRequest(id, backup, programSHA, controllerSHA, kit, candidate)
	if err != nil {
		return ManualProjection{}, err
	}
	if _, err = checkManualInstall(req, candidate, read, guard, false, compile); err != nil {
		return ManualProjection{}, err
	}
	return req.selection.projection, nil
}

func manualInstallRequest(id, backup, programSHA, controllerSHA, kit, candidate string) (manualBindRequest, error) {
	if os.Getuid() != 0 || os.Geteuid() != 0 || os.Getgid() != os.Getegid() || !validManualBackupID(id) {
		return manualBindRequest{}, ErrSnapshot
	}
	var fs unix.Statfs_t
	if unix.Statfs("/tmp", &fs) != nil || fs.Type != unix.TMPFS_MAGIC {
		return manualBindRequest{}, ErrSnapshot
	}
	control, err := manualWorkspace("/root", false)
	if err != nil {
		return manualBindRequest{}, err
	}
	for _, dir := range []string{backup, kit, candidate} {
		if filepath.Dir(dir) != "/root" || !manualBackupPath("/root", dir) {
			return manualBindRequest{}, ErrSnapshot
		}
	}
	slot, scratch := manualInstallDirs(control, id)
	req := manualBindRequest{root: "/", control: control, id: id, backup: backup, programSHA: programSHA, controllerSHA: controllerSHA, kit: kit, slot: slot, scratch: scratch, selection: &manualSelection{}, history: &shutdownHistory{}}
	return req, nil
}

func preflightManualInstall(req manualBindRequest, candidate string, read func() (ServicePIDs104, error), guard func() error) (manualBindRequest, error) {
	return checkManualInstall(req, candidate, read, guard, false, nil)
}

func checkManualInstall(req manualBindRequest, candidate string, read func() (ServicePIDs104, error), guard func() error, retry bool, compile ManualProfileCheck) (manualBindRequest, error) {
	var empty manualBindRequest
	if read == nil || guard == nil || guard() != nil || req.services != (ManualServicePlan{}) {
		return empty, ErrSnapshot
	}
	first, err := read()
	if err != nil {
		return empty, err
	}
	req.services, err = first.ManualPlan()
	if err != nil {
		return empty, err
	}
	stable := func() error {
		if err := guard(); err != nil {
			return err
		}
		now, err := read()
		if err != nil || now != first {
			return ErrSnapshot
		}
		return nil
	}
	err = withManualBinding(req, stable, func(archive, key, receipt string, check func() error) error {
		layout := func() error {
			if !manualReceiptPath(req.root, req.control, candidate) || !manualReceiptLayout(req.root, receipt, req.backup, req.slot, archive, key, req.scratch, req.kit, candidate) {
				return ErrSnapshot
			}
			for _, path := range []string{receipt, filepath.Join(key, "journal.wbk")} {
				if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) && !(retry && err == nil) {
					return ErrRollbackExists
				}
			}
			if !manualFactorySlotsFree(filepath.Join(req.root, "etc"), archive) {
				return ErrAPKConfigConflict
			}
			entries, err := os.ReadDir(req.scratch)
			if err != nil || len(entries) != 0 {
				return ErrSnapshot
			}
			var etc, slot, scratch unix.Stat_t
			if unix.Lstat(filepath.Join(req.root, "etc"), &etc) != nil || unix.Lstat(req.slot, &slot) != nil || unix.Lstat(req.scratch, &scratch) != nil || etc.Dev != slot.Dev || etc.Dev != scratch.Dev {
				return ErrSnapshot
			}
			plan, err := savedManualServices(key)
			if err != nil || plan != req.services {
				return ErrSnapshot
			}
			return check()
		}
		if err := layout(); err != nil {
			return err
		}
		if err := VerifyManualCandidateKit(candidate); err != nil {
			return err
		}
		state, binding, err := verifiedManualInstallation(req.root, req.backup, req.programSHA, req.controllerSHA, archive, key, req.kit, check)
		if err != nil {
			return err
		}
		if req.root == "/" {
			if req.history == nil || req.selection == nil || req.selection.frozen || req.selection.captured != nil || req.selection.read != nil {
				return ErrSnapshot
			}
			req.selection.pid = first.Nikki
			if err := checkManualProfile(archive, key, compile, check, req.selection, req.history); err != nil {
				return err
			}
			if err := req.selection.verify(); err != nil {
				return err
			}
			current, err := manualReceiptBinding(archive, key, req.programSHA, req.controllerSHA)
			if err != nil || current != binding {
				return ErrManualTreeChanged
			}
			req.profileBinding = binding
		}
		page, err := captureNikkiPage(req.root)
		if err != nil {
			return err
		}
		raw, err := encodeManualReceipt(state, binding)
		if err != nil {
			return err
		}
		if err := previewManualTransition(req.root, req.kit, candidate, state, check); err != nil {
			return err
		}
		current, err := readManualState(req.root)
		if err != nil {
			return err
		}
		confirmed, err := encodeManualReceipt(current, binding)
		if err != nil || store.Digest(confirmed) != store.Digest(raw) {
			return ErrAPKInventory
		}
		if again, err := captureNikkiPage(req.root); err != nil || again != page || !keepMissing(filepath.Join(key, nikkiPageStage)) {
			return ErrAPKConfigConflict
		}
		if req.root == "/" {
			req.packagePin = store.Digest(raw)
			req.pagePin = store.Digest([]byte(page))
		}
		if err := VerifyManualCandidateKit(candidate); err != nil {
			return err
		}
		return layout()
	})
	if err != nil {
		return empty, err
	}
	return req, nil
}

// The sealed pair supplies the profile. A live selector may only confirm a
// choice within its exact group. No plaintext profile may outlive preflight.
func checkManualProfile(archive, key string, compile ManualProfileCheck, guard func() error, selection *manualSelection, history *shutdownHistory) (result error) {
	if compile == nil || guard == nil || guard() != nil {
		return ErrSnapshot
	}
	scratch, err := os.MkdirTemp("/tmp", "wb-restore-")
	if err != nil {
		return ErrSnapshot
	}
	defer func() {
		if os.RemoveAll(scratch) != nil {
			result = errors.Join(result, ErrSnapshot)
		}
	}()
	report, err := RestoreManualOffline(archive, key, scratch)
	if err != nil {
		return err
	}
	if !report.RestoreVerified || report.InstallAuthorized || guard() != nil {
		return ErrSnapshot
	}
	root := filepath.Join(scratch, "restored")
	if history != nil {
		if err := history.prepare(archive, key, root); err != nil {
			return err
		}
		if err := guard(); err != nil {
			return err
		}
	}
	feeds, err := readManualSources(context.Background(), root)
	if err != nil {
		return err
	}
	return compileManualRoutesWithSelection(root, feeds, compile, guard, selection)
}

func compileManualRoutes(root string, feeds NikkiSources104, compile ManualProfileCheck, guard func() error) error {
	return compileManualRoutesWithSelection(root, feeds, compile, guard, nil)
}

func compileManualRoutesWithSelection(root string, feeds NikkiSources104, compile ManualProfileCheck, guard func() error, selection *manualSelection) error {
	if compile == nil || guard == nil || guard() != nil {
		return ErrSnapshot
	}
	scratch := filepath.Dir(root)
	sources := filepath.Join(scratch, "candidate-sources")
	routes := filepath.Join(scratch, "candidate-routes")
	src, err := stageManualSources(root, sources, feeds)
	if err != nil {
		return err
	}
	if src.Subscriptions < 1 || guard() != nil {
		return ErrSnapshot
	}
	inv, err := stageManualRoutesWithSelection(root, sources, routes, feeds, selection)
	if err != nil {
		return err
	}
	if inv.Subscriptions != src.Subscriptions || inv.Servers < inv.Subscriptions || guard() != nil {
		return ErrSnapshot
	}
	data, err := readLegacy(filepath.Join(routes, "routes.json"), 524288, true)
	defer clear(data)
	var profile model.Profile
	if err != nil || !model.StrictJSON(data, &profile) || profile.Validate() != nil || !profile.Standalone() || len(profile.Subscriptions) != inv.Subscriptions || len(profile.Servers) != inv.Servers || len(profile.Rules) != inv.Routes {
		return ErrSnapshot
	}
	if err := compile(routes, filepath.Join(root, "nikki/run"), profile); err != nil {
		return err
	}
	return guard()
}
