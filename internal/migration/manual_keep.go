package migration

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

const (
	ManualStartupPending = ".wellboard-manual-startup-pending"
	ManualApproval       = "keep-approved"
	manualInstalled      = "installed.json"
)

type manualApprovalPin struct {
	active, pending *os.File
}

func (w *ManualStopWatch) CloseManualInstall() {
	if w != nil && w.approval != nil {
		w.approval.active.Close()
		w.approval.pending.Close()
		w.approval = nil
	}
}

func keepFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, ErrSnapshot
	}
	if !keepSameFile(f, path) {
		f.Close()
		return nil, ErrSnapshot
	}
	return f, nil
}

func keepSameFile(f *os.File, path string) bool {
	info, err := f.Stat()
	if err != nil || info.Mode() != 0600 || info.Size() == 0 {
		return false
	}
	stat := info.Sys().(*syscall.Stat_t)
	cur, err := os.Lstat(path)
	return err == nil && os.SameFile(info, cur) && stat.Uid == uint32(os.Geteuid()) && stat.Nlink == 1
}

func keepMissing(path string) bool {
	_, err := os.Lstat(path)
	return errors.Is(err, os.ErrNotExist)
}

func (w *ManualStopWatch) PinManualInstall(id string) error {
	if w == nil || w.approval != nil || w.CheckTrialMarker(id) != nil {
		return ErrSnapshot
	}
	control, err := manualWorkspace("/root", false)
	if err != nil {
		return err
	}
	return w.pinManualInstall("/", control, id)
}

func (w *ManualStopWatch) pinManualInstall(root, control, id string) error {
	if w == nil || w.approval != nil || !w.active || !w.observedStopping || !validManualBackupID(id) {
		return ErrSnapshot
	}
	rec, err := currentManualRecord(control)
	if err != nil || rec != w.pinned || rec.KeyDir != filepath.Join(filepath.Dir(control), "wb-keys-"+id) || !keepMissing(filepath.Join(rec.KeyDir, ManualApproval)) || !keepMissing(filepath.Join(rec.KeyDir, "keep-boot")) {
		return ErrSnapshot
	}
	a, err := keepFile(filepath.Join(control, "active.json"))
	if err != nil {
		return err
	}
	p, err := keepFile(filepath.Join(root, "etc", ManualStartupPending))
	if err != nil {
		a.Close()
		return err
	}
	w.approval = &manualApprovalPin{active: a, pending: p}
	return nil
}

// The only decision is the no-replace rename of the boot inhibitor into
// the private transaction directory. Until then every published link is reversible.
func PublishManualInstall(input ManualInstallInput, guard, disarm func() error, commit func(*os.File) error) error {
	if os.Geteuid() != 0 || os.Getuid() != 0 || os.Getegid() != os.Getgid() || !validManualBackupID(input.ID) || guard == nil || disarm == nil || commit == nil {
		return ErrSnapshot
	}
	control, err := manualWorkspace("/root", false)
	if err != nil {
		return err
	}
	rec, err := currentManualRecord(control)
	if err != nil || rec.KeyDir != filepath.Join(filepath.Dir(control), "wb-keys-"+input.ID) {
		return ErrSnapshot
	}
	j, err := readManualJournal(rec.KeyDir)
	slot, scratch := manualInstallDirs(control, input.ID)
	base := filepath.Dir(control)
	if err != nil || j.Root != "/" || j.Candidate != input.Candidate || j.Backup != input.Backup || j.Kit != input.Kit || j.ControllerSHA != input.ControllerSHA || j.ProgramSHA != input.ProgramSHA || j.Slot != slot || j.Scratch != scratch || j.Archive != filepath.Join(base, "wb-archive-"+input.ID) || j.Receipt != filepath.Join(base, "wb-receipt-"+input.ID) || !j.Services.Nikki {
		return ErrSnapshot
	}
	if err := guard(); err != nil {
		return err
	}
	report, err := InspectManualJournal(rec.KeyDir)
	if err != nil || report.PackagePhase != "candidate" || !report.InventoryOnly || report.InstallAuthorized {
		return ErrAPKInventory
	}
	if err := verifyParkedSettings(j, rec.KeyDir); err != nil {
		return err
	}
	if err := verifyManualClientFiles("/", j.Candidate, activeClient104); err != nil {
		return err
	}
	return publishManualInstall("/", control, rec, guard, disarm, commit)
}

func publishManualInstall(root, control string, rec manualActive, guard, disarm func() error, commit func(*os.File) error) error {
	etc := filepath.Join(root, "etc")
	key := rec.KeyDir
	held := filepath.Join(key, "keep-boot")
	if guard == nil || disarm == nil || commit == nil || !privateDir(key) || !keepMissing(filepath.Join(key, ManualApproval)) || !keepMissing(filepath.Join(etc, "wellboard/.startup-pending")) {
		return ErrSnapshot
	}
	lock, err := keepBootOpen(control, true)
	if err != nil {
		return err
	}
	defer lock.Close()
	if unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return ErrRollbackExists
	}
	dir, err := keepBootOpen(key, true)
	if err != nil {
		return err
	}
	defer dir.Close()
	active, err := keepFile(filepath.Join(control, "active.json"))
	if err != nil {
		return err
	}
	defer active.Close()
	pending, err := keepFile(filepath.Join(etc, ManualStartupPending))
	if err != nil {
		return err
	}
	defer pending.Close()
	check := func() error {
		if err := guard(); err != nil {
			return err
		}
		cur, err := currentManualRecord(control)
		if err != nil || cur != rec || !keepBootSameDir(lock, true) || !keepBootSameDir(dir, true) || !keepSameFile(active, active.Name()) || !keepSameFile(pending, pending.Name()) || !keepMissing(filepath.Join(key, ManualApproval)) {
			return ErrSnapshot
		}
		return nil
	}
	if err := stageManualKeepBoot(etc, held, check); err != nil {
		return err
	}
	if err := check(); err != nil {
		return err
	}
	if err := disarm(); err != nil {
		return err
	}
	if err := check(); err != nil {
		return err
	}
	if err := checkManualKeepBoot(etc, held); err != nil {
		return err
	}
	if err := commit(dir); err != nil {
		return err
	}
	if !keepSameFile(pending, filepath.Join(key, ManualApproval)) || !keepMissing(pending.Name()) {
		return ErrSnapshotPublished
	}
	return nil
}

// Called by the original watcher under the five service locks, before any
// attempt to stop the candidate. A temporary trial never receives this pin.
func (w *ManualStopWatch) ResolveManualInstall(id string, check func() error) (bool, error) {
	if w == nil || check == nil || !validManualBackupID(id) || os.Geteuid() != 0 || os.Getuid() != 0 {
		return false, ErrSnapshot
	}
	if w.approval == nil {
		return false, nil
	}
	control, err := manualWorkspace("/root", false)
	if err != nil {
		return false, err
	}
	return w.resolveManualInstall("/", control, id, check, sync104)
}

func (w *ManualStopWatch) resolveManualInstall(root, control, id string, check func() error, syncDir func(string) error) (bool, error) {
	if w == nil || w.approval == nil || !w.active || !w.observedStopping || !validManualBackupID(id) || check == nil || syncDir == nil {
		return false, ErrSnapshot
	}
	key := filepath.Join(filepath.Dir(control), "wb-keys-"+id)
	active, installed := filepath.Join(control, "active.json"), filepath.Join(control, manualInstalled)
	etc, held := filepath.Join(root, "etc"), filepath.Join(key, "keep-boot")
	approval := filepath.Join(key, ManualApproval)
	guard := func() error {
		if err := check(); err != nil {
			return err
		}
		rec, err := currentManualRecord(control)
		if err != nil || rec != w.pinned || rec.KeyDir != key || !keepSameFile(w.approval.active, active) {
			return ErrSnapshot
		}
		return nil
	}
	if err := guard(); err != nil {
		return false, err
	}
	if keepMissing(approval) {
		err := undoManualKeepBoot(etc, held, func() error {
			if !keepMissing(approval) {
				return ErrSnapshot
			}
			return guard()
		})
		if err != nil {
			return false, err
		}
		w.CloseManualInstall()
		return false, nil
	}
	if !keepSameFile(w.approval.pending, approval) || !keepMissing(filepath.Join(etc, ManualStartupPending)) || !keepMissing(filepath.Join(etc, "wellboard/.startup-pending")) {
		return false, ErrSnapshot
	}
	if err := checkManualKeepBoot(etc, held); err != nil {
		return false, err
	}
	if err := errors.Join(syncDir(key), syncDir(etc)); err != nil {
		return false, ErrSnapshotPublished
	}
	if err := guard(); err != nil {
		return false, err
	}
	if !keepSameFile(w.approval.pending, approval) || !keepMissing(filepath.Join(etc, ManualStartupPending)) || checkManualKeepBoot(etc, held) != nil {
		return false, ErrSnapshot
	}
	if unix.Renameat2(unix.AT_FDCWD, active, unix.AT_FDCWD, installed, unix.RENAME_NOREPLACE) != nil {
		return false, ErrSnapshotPublished
	}
	if syncDir(control) != nil || !keepSameFile(w.approval.active, installed) {
		return false, ErrSnapshotPublished
	}
	return true, nil
}

func ManualInstalledSHA(id string) (string, error) {
	if !validManualBackupID(id) || os.Getuid() != 0 || os.Geteuid() != 0 || os.Getgid() != os.Getegid() {
		return "", ErrSnapshot
	}
	if _, _, err := manualBuildPins(); err != nil {
		return "", err
	}
	control, err := manualWorkspace("/root", false)
	if err != nil {
		return "", err
	}
	key := filepath.Join(filepath.Dir(control), "wb-keys-"+id)
	rec, err := readManualMarker(control, manualInstalled)
	if err != nil || rec.KeyDir != key || checkManualKeepBoot("/etc", filepath.Join(key, "keep-boot")) != nil {
		return "", ErrSnapshot
	}
	for _, path := range []string{filepath.Join("/etc", ManualStartupPending), "/etc/wellboard/.startup-pending", manualClosedPath(control, key), filepath.Join(control, "active.json"), filepath.Join(control, "stopping.json"), filepath.Join(control, "restored.json"), filepath.Join(control, "starting.json"), filepath.Join(control, "resuming.json"), filepath.Join(control, "checking.json")} {
		if !keepMissing(path) {
			return "", ErrSnapshot
		}
	}
	f, err := keepFile(filepath.Join(key, ManualApproval))
	if err != nil {
		return "", err
	}
	defer f.Close()
	j, err := manualKeepJournal("/", control, id, key)
	if err != nil {
		return "", err
	}
	identity, err := pinTrialHWID("/etc/wellboard")
	if err != nil {
		return "", err
	}
	var sha string
	if err := verifyRunningTrial("/", key, j.Pin, &sha); err != nil {
		return "", err
	}
	if _, err := readKeepApproval(f, rec, j.Pin, sha, identity.digest, false); err != nil {
		return "", err
	}
	if !identity.valid() {
		return "", ErrManualTreeChanged
	}
	return sha, CheckTrialUCI(false)
}
