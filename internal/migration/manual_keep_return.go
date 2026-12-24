package migration

import (
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const manualKeepReturnReceipt = "keep-returned-"

// Remove the link that starts the daemons first. After any durable unlink,
// reboot must not start them while the journal transition is incomplete.
var manualKeepReturnOrder = [...]string{"S99wellboard-core", "S18wellboard", "K88wellboard-core", "K89wellboard"}

// BeginManualInstalledReturn requires explicit owner authorization and the five
// service locks. check must revalidate their guard; liveSHA must be the settled
// SHA of the live revision-1 Core read under those locks.
func BeginManualInstalledReturn(id string, check func() error, liveSHA string) (*ManualStopWatch, error) {
	if os.Geteuid() != 0 || os.Getuid() != 0 || os.Getegid() != os.Getgid() || check == nil || !validManualBackupID(id) || !validReceiptHash(liveSHA) {
		return nil, ErrSnapshot
	}
	control, err := manualWorkspace("/root", false)
	if err != nil {
		return nil, err
	}
	return beginManualInstalledReturn("/", control, id, check, liveSHA, verifyManualInstalledReturn, sync104)
}

// ResumeManualInstalledReturn only continues a durable, consented return
// after the daemon startup link was removed. The caller must prove that
// the daemons are idle under all five locks, including on each guard call.
func ResumeManualInstalledReturn(id string, check func() error) (*ManualStopWatch, error) {
	if os.Geteuid() != 0 || os.Getuid() != 0 || os.Getegid() != os.Getgid() || check == nil || !validManualBackupID(id) {
		return nil, ErrSnapshot
	}
	control, err := manualWorkspace("/root", false)
	if err != nil {
		return nil, err
	}
	return beginManualInstalledReturn("/", control, id, check, "", verifyManualInstalledReturn, sync104)
}

func verifyManualInstalledReturn(j manualJournal, key string, boot func(string) error) error {
	pkgs, records, err := manualBuildPins()
	if err != nil {
		return err
	}
	report, err := inspectManualJournalInventory(key, j, pkgs, records, boot)
	if err != nil {
		return err
	}
	if report.PackagePhase != "candidate" || !report.InventoryOnly || report.InstallAuthorized {
		return ErrAPKInventory
	}
	if err := verifyParkedSettings(j, key); err != nil {
		return err
	}
	if err := VerifyManualCandidateKit(j.Candidate); err != nil {
		return err
	}
	// Use the pinned payload check without the ordinary no-candidate-links check.
	paths := maps.Clone(candidatePaths104)
	for _, path := range []string{"lib/apk/packages/flock.alternatives", "lib/apk/packages/flock.list", "usr/bin/util-linux-flock"} {
		if _, ok := paths[path]; ok {
			return ErrAPKKit
		}
		paths[path] = "flock"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	config, err := manualReturnState(filepath.Join(j.Root, "etc/config/wellboard"))
	if err != nil || config.Mode != 0644 || (config.Digest != activeClient104 && config.Digest != committedClient104) {
		return ErrAPKConfigConflict
	}
	// This verifier uses apk adbdump only; it performs no package transaction.
	if err := checkPackageFiles104(ctx, j.Root, j.Candidate, pkgs, paths, config.Digest == activeClient104, false); err != nil {
		return err
	}
	bin := filepath.Join(j.Root, "bin")
	if !bootDir104(bin) {
		return ErrAPKConfigConflict
	}
	busybox, err := os.Lstat(filepath.Join(bin, "busybox"))
	if err != nil || !busybox.Mode().IsRegular() || busybox.Size() == 0 || busybox.Mode().Perm()&0122 != 0100 || busybox.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return ErrAPKConfigConflict
	}
	if target, err := os.Readlink(filepath.Join(j.Root, "usr/bin/flock")); err != nil || target != "../../bin/busybox" {
		return ErrAPKConfigConflict
	}
	return VerifyManualCandidateKit(j.Candidate)
}

func manualKeepReturnApproval(f *os.File) (string, error) {
	const tail1, tail2 = "  original\n", "  expected\n"
	const size = 128 + len(tail1) + len(tail2)
	raw, err := io.ReadAll(io.NewSectionReader(f, 0, int64(size)+1))
	if err != nil || len(raw) != size {
		return "", ErrSnapshot
	}
	a, b := string(raw[:64]), string(raw[64+len(tail1):size-len(tail2)])
	if !validReceiptHash(a) || !validReceiptHash(b) || a == b || string(raw) != a+tail1+b+tail2 {
		return "", ErrSnapshot
	}
	return string(raw), nil
}

func beginManualInstalledReturn(root, control, id string, check func() error, liveSHA string, verify func(manualJournal, string, func(string) error) error, syncDir func(string) error) (_ *ManualStopWatch, result error) {
	cold := liveSHA == ""
	if check == nil || verify == nil || syncDir == nil || !validManualBackupID(id) || (!cold && !validReceiptHash(liveSHA)) {
		return nil, ErrSnapshot
	}
	if err := check(); err != nil {
		return nil, err
	}
	base := filepath.Dir(control)
	key := filepath.Join(base, "wb-keys-"+id)
	etc := filepath.Join(root, "etc")
	ctl, err := keepBootOpen(control, true)
	if err != nil {
		return nil, err
	}
	defer ctl.Close()
	if unix.Flock(keepBootFD(ctl), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return nil, ErrRollbackExists
	}
	parent, err := keepBootOpen(key, true)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	if unix.Flock(keepBootFD(parent), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return nil, ErrRollbackExists
	}
	live, err := keepBootOpen(filepath.Join(etc, "rc.d"), false)
	if err != nil {
		return nil, err
	}
	defer live.Close()
	held, err := keepBootOpen(filepath.Join(key, "keep-boot"), true)
	if err != nil {
		return nil, err
	}
	defer held.Close()

	const active = "active.json"
	marker := manualInstalled
	if keepMissing(filepath.Join(control, marker)) {
		marker = active
	}
	rec, err := readManualMarker(control, marker)
	if err != nil || rec.KeyDir != key {
		return nil, ErrSnapshot
	}
	mark, err := keepFile(filepath.Join(control, marker))
	if err != nil {
		return nil, err
	}
	defer mark.Close()
	if cold {
		// No runtime manifest survives reboot. This value is only a lookup
		// hint: require the matching prior decision and verify the sealed
		// profile below before touching any link or marker.
		if !privateDir(filepath.Join(etc, "wellboard")) || !keepMissing(filepath.Join(key, ManualApproval)) || !keepMissing(filepath.Join(live.Name(), manualKeepReturnOrder[0])) {
			return nil, ErrSnapshot
		}
		raw, err := readLegacy(filepath.Join(etc, "wellboard", trialCore), 64, true)
		if err != nil || !validReceiptHash(string(raw)) {
			return nil, ErrSnapshot
		}
		liveSHA = string(raw)
	}
	receipt := manualKeepReturnReceipt + rec.Journal + "-" + liveSHA
	approval := ManualApproval
	if keepMissing(filepath.Join(key, approval)) {
		approval = receipt
	}
	proof, err := keepFile(filepath.Join(key, approval))
	if err != nil {
		return nil, err
	}
	defer proof.Close()
	proofBytes, err := manualKeepReturnApproval(proof)
	if err != nil {
		return nil, err
	}
	j, err := readManualJournal(key)
	slot, scratch := manualInstallDirs(control, id)
	if err != nil || j.Root != root || j.Archive != filepath.Join(base, "wb-archive-"+id) || j.Receipt != filepath.Join(base, "wb-receipt-"+id) || j.Slot != slot || j.Scratch != scratch || !j.Services.Nikki || j.Candidate == "" ||
		!manualReceiptLayout(root, j.Receipt, j.Backup, j.Slot, j.Archive, key, j.Scratch, j.Kit, j.Candidate) ||
		!manualReceiptPath(root, control, j.Receipt, j.Backup, j.Slot, j.Archive, key, j.Scratch, j.Kit, j.Candidate) {
		return nil, ErrSnapshot
	}
	if root == "/" {
		for _, dir := range []string{j.Backup, j.Kit, j.Candidate} {
			if filepath.Dir(dir) != "/root" || !manualBackupPath("/root", dir) {
				return nil, ErrSnapshot
			}
		}
	}
	changed := approval == receipt
	defer func() {
		if changed && result != nil && !errors.Is(result, ErrSnapshotPublished) {
			result = errors.Join(ErrSnapshotPublished, result)
		}
	}()

	state := func() (int, error) {
		if !keepBootSameDir(ctl, true) || !keepBootSameDir(parent, true) || !keepBootSameDir(live, false) || !keepBootSameDir(held, true) ||
			!keepSameFile(mark, filepath.Join(control, marker)) || !keepSameFile(proof, filepath.Join(key, approval)) {
			return 0, ErrSnapshot
		}
		if raw, err := manualKeepReturnApproval(proof); err != nil || raw != proofBytes {
			return 0, ErrSnapshot
		}
		if cur, err := readManualMarker(control, marker); err != nil || cur != rec {
			return 0, ErrSnapshot
		}
		for _, name := range []string{manualInstalled, active, "stopping.json", "restored.json", "starting.json", "resuming.json", "checking.json", filepath.Base(manualClosedPath(control, key))} {
			if name != marker && !keepMissing(filepath.Join(control, name)) {
				return 0, ErrRollbackExists
			}
		}
		entries, err := os.ReadDir(key)
		if err != nil {
			return 0, err
		}
		for _, e := range entries {
			name := e.Name()
			if (name == ManualApproval || strings.HasPrefix(name, manualKeepReturnReceipt)) && name != approval {
				return 0, ErrSnapshot
			}
		}
		for _, p := range []string{ManualStartupPending, "wellboard/.startup-pending", ".wellboard-uci104", ".wellboard-recovery104", "config/nikki", "config/nikki.apk-new", "config/wellboard.apk-new", "init.d/nikki"} {
			if !keepMissing(filepath.Join(etc, p)) {
				return 0, ErrAPKConfigConflict
			}
		}
		if !manualFactorySlotsFree(etc, j.Archive) {
			return 0, ErrAPKConfigConflict
		}
		published, ready, err := keepBootState(etc, live, parent, held)
		if err != nil || !ready || len(candidateBootOrder104) != len(manualKeepReturnOrder) {
			return 0, ErrAPKConfigConflict
		}
		removed := len(manualKeepReturnOrder) - len(published)
		for i, name := range manualKeepReturnOrder {
			if !keepBootCandidate(name) || published[name] != (i >= removed) {
				return 0, ErrAPKConfigConflict
			}
		}
		if cold && (approval != receipt || removed == 0) {
			return 0, ErrSnapshot
		}
		if (approval == ManualApproval && removed != 0) || (marker == active && (approval != receipt || removed != len(manualKeepReturnOrder))) {
			return 0, ErrSnapshot
		}
		return removed, nil
	}
	guard := func() (int, error) {
		if err := check(); err != nil {
			return 0, err
		}
		return state()
	}
	if _, err := guard(); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(j.Slot)
	if err != nil || len(entries) != len(manualMoveOrder()) {
		return nil, ErrSnapshot
	}
	var etcStat, slotStat, scratchStat unix.Stat_t
	if unix.Lstat(etc, &etcStat) != nil || unix.Lstat(j.Slot, &slotStat) != nil || unix.Lstat(j.Scratch, &scratchStat) != nil ||
		etcStat.Dev != slotStat.Dev || etcStat.Dev != scratchStat.Dev {
		return nil, ErrSnapshot
	}
	expectedConfig := activeClient104
	if cold && marker == active {
		config, err := manualReturnState(filepath.Join(etc, "config/wellboard"))
		if err != nil {
			return nil, err
		}
		if config.Digest == committedClient104 {
			expectedConfig = committedClient104
		}
	}
	profile := func() error {
		if !manualUCIDir(filepath.Join(etc, "config")) {
			return ErrAPKConfigConflict
		}
		config, err := manualReturnState(filepath.Join(etc, "config/wellboard"))
		if err != nil || config != (uciState104{Digest: expectedConfig, Mode: 0644}) {
			return ErrAPKConfigConflict
		}
		var sha string
		if err := verifyRunningTrial(root, key, j.Pin, &sha); err != nil {
			return err
		}
		if sha != liveSHA {
			return ErrSnapshot
		}
		return nil
	}
	if err := profile(); err != nil {
		return nil, err
	}
	if err := verify(j, key, func(verifyRoot string) error {
		if verifyRoot != root {
			return ErrSnapshot
		}
		_, err := state()
		return err
	}); err != nil {
		return nil, err
	}
	if err := profile(); err != nil {
		return nil, err
	}
	removed, err := guard()
	if err != nil {
		return nil, err
	}
	if approval == ManualApproval {
		if unix.Renameat2(keepBootFD(parent), ManualApproval, keepBootFD(parent), receipt, unix.RENAME_NOREPLACE) != nil {
			return nil, ErrSnapshot
		}
		approval, changed = receipt, true
	}
	// Make the decision durable before removing the first link, even on retry.
	if err := syncDir(key); err != nil {
		return nil, err
	}
	for ; removed < len(manualKeepReturnOrder); removed++ {
		got, err := guard()
		if err != nil {
			return nil, err
		}
		if got != removed {
			return nil, ErrAPKConfigConflict
		}
		if err := unix.Unlinkat(keepBootFD(live), manualKeepReturnOrder[removed], 0); err != nil {
			return nil, err
		}
		if err := syncDir(live.Name()); err != nil {
			return nil, err
		}
	}
	if err := errors.Join(syncDir(live.Name()), syncDir(held.Name())); err != nil {
		return nil, err
	}
	if err := profile(); err != nil {
		return nil, err
	}
	if got, err := guard(); err != nil {
		return nil, err
	} else if got != len(manualKeepReturnOrder) {
		return nil, ErrAPKConfigConflict
	}
	if marker == manualInstalled {
		if err := unix.Renameat2(keepBootFD(ctl), marker, keepBootFD(ctl), active, unix.RENAME_NOREPLACE); err != nil {
			return nil, err
		}
		marker = active
	}
	if err := syncDir(control); err != nil {
		return nil, err
	}
	if _, err := guard(); err != nil {
		return nil, err
	}
	w := &ManualStopWatch{observedStopping: true, active: true}
	if stage, err := w.watchStage(root, control, id); err != nil || stage != active || w.pinned != rec {
		return nil, ErrSnapshotPublished
	}
	return w, nil
}
