package migration

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/wellboard/wellboard/internal/store"
	"golang.org/x/sys/unix"
)

const resumeKeepProduct = "wellboard-manual-resume-install-v1"

// A fresh decision for a running, sealed first revision. Never recreate the
// startup inhibitor or infer approval from the existence of rc.d anchors.
type resumeKeepDecision struct {
	Journal, Pin, Core string
	HWID               string `json:",omitempty"`
}

func (d resumeKeepDecision) validRecord(_ string, product string) bool {
	return product == resumeKeepProduct && validReceiptHash(d.Journal) && validReceiptHash(d.Pin) && validReceiptHash(d.Core) && (d.HWID == "" || validReceiptHash(d.HWID))
}

func manualKeepJournal(root, control, id, key string) (manualJournal, error) {
	base := filepath.Dir(control)
	j, err := readManualJournal(key)
	slot, scratch := manualInstallDirs(control, id)
	if err != nil || j.Root != root || j.Archive != filepath.Join(base, "wb-archive-"+id) || j.Receipt != filepath.Join(base, "wb-receipt-"+id) || j.Slot != slot || j.Scratch != scratch || !j.Services.Nikki || j.Candidate == "" ||
		!manualReceiptLayout(root, j.Receipt, j.Backup, j.Slot, j.Archive, key, j.Scratch, j.Kit, j.Candidate) ||
		!manualReceiptPath(root, control, j.Receipt, j.Backup, j.Slot, j.Archive, key, j.Scratch, j.Kit, j.Candidate) {
		return manualJournal{}, ErrSnapshot
	}
	if root == "/" {
		for _, dir := range []string{j.Backup, j.Kit, j.Candidate} {
			if filepath.Dir(dir) != "/root" || !manualBackupPath("/root", dir) {
				return manualJournal{}, ErrSnapshot
			}
		}
	}
	return j, nil
}

func keepApprovalDigest(f *os.File) (string, error) {
	raw, err := io.ReadAll(io.NewSectionReader(f, 0, journalLimit+1))
	defer clear(raw)
	if err != nil || len(raw) == 0 || len(raw) > journalLimit {
		return "", ErrSnapshot
	}
	return store.Digest(raw), nil
}

func sameKeepApproval(f *os.File, want string) bool {
	got, err := keepApprovalDigest(f)
	return err == nil && got == want
}

func readKeepApproval(f *os.File, rec manualActive, pin, sha, identity string, resumedOnly bool) (string, error) {
	if f == nil || filepath.Dir(f.Name()) != rec.KeyDir || !keepSameFile(f, f.Name()) {
		return "", ErrSnapshot
	}
	digest, err := keepApprovalDigest(f)
	if err != nil {
		return "", err
	}
	if _, e := manualKeepReturnApproval(f); e != nil || resumedOnly {
		got, err := readManualRecord[resumeKeepDecision](rec.KeyDir, resumeKeepProduct, filepath.Base(f.Name()))
		if err != nil || got.Journal != rec.Journal || got.Pin != pin || got.Core != sha || (got.HWID != "" && got.HWID != identity) {
			return "", ErrSnapshot
		}
	}
	if !keepSameFile(f, f.Name()) || !sameKeepApproval(f, digest) {
		return "", ErrSnapshot
	}
	return digest, nil
}

// ResumeManualInstall requires the watcher and service locks. The caller must
// pin the live processes and network plan in check, and probe both paths,
// primary exits and RPC in probe. No package or service transition is allowed.
func ResumeManualInstall(input ManualInstallInput, liveSHA string, check, probe func() error, commit bool) error {
	req, err := manualInstallRequest(input.ID, input.Backup, input.ProgramSHA, input.ControllerSHA, input.Kit, input.Candidate)
	if err != nil {
		return err
	}
	return resumeManualInstall(req.root, req.control, input, liveSHA, check, probe, commit, verifyManualInstalledReturn, sync104)
}

func resumeManualInstall(root, control string, input ManualInstallInput, liveSHA string, check, probe func() error, commit bool, verify func(manualJournal, string, func(string) error) error, syncDir func(string) error) (result error) {
	if !validManualBackupID(input.ID) || !validReceiptHash(liveSHA) || check == nil || probe == nil || verify == nil || syncDir == nil {
		return ErrSnapshot
	}
	if err := check(); err != nil {
		return err
	}
	ctl, err := keepBootOpen(control, true)
	if err != nil {
		return err
	}
	defer ctl.Close()
	if unix.Flock(keepBootFD(ctl), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return ErrRollbackExists
	}
	archive, key, err := preparedManualPaths(control, input.ID)
	if err != nil {
		return err
	}
	parent, err := keepBootOpen(key, true)
	if err != nil {
		return err
	}
	defer parent.Close()
	if unix.Flock(keepBootFD(parent), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return ErrRollbackExists
	}
	const active = "active.json"
	mark, err := keepFile(filepath.Join(control, active))
	if err != nil {
		return err
	}
	defer mark.Close()
	rec, err := currentManualRecord(control)
	if err != nil || rec.KeyDir != key {
		return ErrSnapshot
	}
	j, err := manualKeepJournal(root, control, input.ID, key)
	if err != nil || j.Archive != archive || j.Candidate != input.Candidate || j.Backup != input.Backup || j.Kit != input.Kit || j.ProgramSHA != input.ProgramSHA || j.ControllerSHA != input.ControllerSHA {
		return ErrSnapshot
	}
	etc := filepath.Join(root, "etc")
	live, err := keepBootOpen(filepath.Join(etc, "rc.d"), false)
	if err != nil {
		return err
	}
	defer live.Close()
	held, err := keepBootOpen(filepath.Join(key, "keep-boot"), true)
	if err != nil {
		return err
	}
	defer held.Close()
	if !keepBootSameFS(live, parent) || !manualUCIDir(filepath.Join(etc, "config")) {
		return ErrAPKConfigConflict
	}
	for _, dir := range []string{j.Slot, j.Scratch} {
		var st, fs unix.Stat_t
		if unix.Lstat(dir, &st) != nil || unix.Lstat(etc, &fs) != nil || st.Dev != fs.Dev {
			return ErrSnapshot
		}
	}
	if files, err := os.ReadDir(j.Slot); err != nil || len(files) != len(manualMoveOrder()) {
		return ErrSnapshot
	}
	pins := refreshPins{}
	for _, path := range []string{filepath.Join(control, "prepared"), filepath.Join(key, "journal.wbk"), filepath.Join(key, "services.wbk"), filepath.Join(key, "uci.key"), filepath.Join(key, keepNikkiProof), filepath.Join(held.Name(), keepBootReadyName), filepath.Join(etc, "config/wellboard"), filepath.Join(etc, "wellboard/profiles/journal.json"), filepath.Join(etc, "wellboard/baseline.json")} {
		if err := pins.add(path); err != nil {
			return err
		}
	}
	if j.TrackShutdown && pins.add(filepath.Join(key, shutdownFile)) != nil {
		return ErrSnapshot
	}
	anchors := make(map[string]os.FileInfo)
	for _, name := range candidateBootOrder104 {
		a, err := keepBootLink(held, name)
		if err != nil || a == nil {
			return ErrAPKConfigConflict
		}
		anchors[name] = a
	}
	identity, err := pinTrialHWID(filepath.Join(etc, "wellboard"))
	if err != nil {
		return err
	}
	approval := filepath.Join(key, ManualApproval)
	var proof *os.File
	var digest string
	defer func() {
		if proof != nil {
			proof.Close()
		}
	}()
	readDecision := func() error {
		var err error
		proof, err = keepFile(approval)
		if err != nil {
			return err
		}
		digest, err = readKeepApproval(proof, rec, j.Pin, liveSHA, identity.digest, true)
		return err
	}
	if !keepMissing(approval) {
		if err := readDecision(); err != nil {
			return err
		}
	}
	// Use the reverse return order. Only the last link can start the daemons.
	state := func() (int, error) {
		if !identity.valid() {
			return 0, ErrManualTreeChanged
		}
		if !keepBootSameDir(ctl, true) || !keepSameFile(mark, mark.Name()) || !pins.valid() || !refreshMarker(filepath.Join(control, "prepared"), input.ID) || !keepMissing(filepath.Join(control, "retired-"+input.ID)) {
			return 0, ErrSnapshot
		}
		if pending, err := pendingManualRefresh(control); err != nil || pending != "" {
			return 0, ErrManualRefreshInterrupted
		}
		if got, err := currentManualRecord(control); err != nil || got != rec {
			return 0, ErrSnapshot
		}
		if proof == nil && !keepMissing(approval) || proof != nil && (!keepSameFile(proof, approval) || !sameKeepApproval(proof, digest)) {
			return 0, ErrSnapshot
		}
		items, err := os.ReadDir(key)
		if err != nil {
			return 0, err
		}
		for _, item := range items {
			if strings.HasPrefix(item.Name(), manualKeepReturnReceipt) {
				return 0, ErrRollbackExists
			}
		}
		for _, path := range []string{ManualStartupPending, "wellboard/.startup-pending", ".wellboard-uci104", ".wellboard-recovery104", "config/nikki", "config/nikki.apk-new", "config/wellboard.apk-new", "init.d/nikki"} {
			if !keepMissing(filepath.Join(etc, path)) {
				return 0, ErrAPKConfigConflict
			}
		}
		if !manualFactorySlotsFree(etc, archive) {
			return 0, ErrAPKConfigConflict
		}
		links, ready, err := keepBootState(etc, live, parent, held)
		if err != nil || !ready || proof == nil && len(links) != 0 {
			return 0, ErrAPKConfigConflict
		}
		for i, name := range manualKeepReturnOrder {
			a, err := keepBootLink(held, name)
			if err != nil || a == nil || !os.SameFile(a, anchors[name]) || links[name] != (i >= len(manualKeepReturnOrder)-len(links)) {
				return 0, ErrAPKConfigConflict
			}
		}
		return len(links), nil
	}
	guard := func(expected int) error {
		if err := check(); err != nil {
			return err
		}
		if n, err := state(); err != nil {
			return err
		} else if n != expected {
			return ErrAPKConfigConflict
		}
		return nil
	}
	profile := func() error {
		config, err := manualReturnState(filepath.Join(etc, "config/wellboard"))
		if err != nil || config != (uciState104{Digest: activeClient104, Mode: 0644}) {
			return ErrAPKConfigConflict
		}
		var sha string
		if err := verifyRunningTrial(root, key, j.Pin, &sha); err != nil || sha != liveSHA {
			return ErrManualTreeChanged
		}
		return nil
	}
	count, err := state()
	if err != nil {
		return err
	}
	if err := profile(); err != nil {
		return err
	}
	if err := verify(j, key, func(path string) error {
		if path != root {
			return ErrSnapshot
		}
		return guard(count)
	}); err != nil {
		return err
	}
	if err := guard(count); err != nil {
		return err
	}
	if err := probe(); err != nil {
		return err
	}
	if err := profile(); err != nil {
		return err
	}
	if err := guard(count); err != nil || !commit {
		return err
	}
	changed := proof != nil
	defer func() {
		if changed && result != nil && !errors.Is(result, ErrSnapshotPublished) {
			result = errors.Join(ErrSnapshotPublished, result)
		}
	}()
	if proof == nil {
		decision := resumeKeepDecision{Journal: rec.Journal, Pin: j.Pin, Core: liveSHA, HWID: identity.digest}
		if err := writeManualRecord(key, decision, resumeKeepProduct, ManualApproval, syncDir, func() error { return guard(0) }); err != nil {
			return err
		}
		changed = true
		if err := readDecision(); err != nil {
			return err
		}
	}
	if err := syncDir(key); err != nil {
		return err
	}
	for ; count < len(manualKeepReturnOrder); count++ {
		if err := guard(count); err != nil {
			return err
		}
		name := manualKeepReturnOrder[len(manualKeepReturnOrder)-1-count]
		if err := unix.Linkat(keepBootFD(held), name, keepBootFD(live), name, 0); err != nil {
			return err
		}
		if err := syncDir(live.Name()); err != nil {
			return err
		}
	}
	if err := errors.Join(syncDir(held.Name()), syncDir(live.Name())); err != nil {
		return err
	}
	if err := profile(); err != nil {
		return err
	}
	if err := guard(count); err != nil {
		return err
	}
	if unix.Renameat2(keepBootFD(ctl), active, keepBootFD(ctl), manualInstalled, unix.RENAME_NOREPLACE) != nil {
		return ErrSnapshotPublished
	}
	if err := syncDir(control); err != nil || !keepSameFile(mark, filepath.Join(control, manualInstalled)) || !keepSameFile(proof, approval) || !sameKeepApproval(proof, digest) {
		return ErrSnapshotPublished
	}
	if got, err := readManualMarker(control, manualInstalled); err != nil || got != rec || !keepMissing(mark.Name()) || checkManualKeepBoot(etc, held.Name()) != nil {
		return ErrSnapshotPublished
	}
	return check()
}
