package migration

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"github.com/wellboard/wellboard/internal/store"
	"golang.org/x/sys/unix"
)

var ErrManualStopIdentity = errors.New("stopping journal identity unverified")
var ErrManualStopServices = errors.New("legacy processes unverified")
var ErrManualStopArchive = errors.New("stopping archive unverified")

// A difference is counted once per path. ModeChanges is a subset of Changed.
type ManualStopReport struct {
	SavedFiles        int  `json:"saved_files"`
	LiveFiles         int  `json:"live_files"`
	SavedDirs         int  `json:"saved_dirs"`
	LiveDirs          int  `json:"live_dirs"`
	SameFiles         int  `json:"same_files"`
	SameDirs          int  `json:"same_dirs"`
	Added             int  `json:"added"`
	Missing           int  `json:"missing"`
	Changed           int  `json:"changed"`
	ModeChanges       int  `json:"mode_changes"`
	ManagerLog        int  `json:"manager_log"`
	NikkiCache        int  `json:"nikki_cache"`
	GeoIP             int  `json:"geoip"`
	GeoSite           int  `json:"geosite"`
	GeneratedConfig   int  `json:"generated_config"`
	State             int  `json:"state"`
	Profiles          int  `json:"profiles"`
	Subscriptions     int  `json:"subscriptions"`
	Other             int  `json:"other"`
	UCIFiles          int  `json:"uci_files"`
	OriginalPackages  bool `json:"original_packages"`
	OriginalProgram   bool `json:"original_program"`
	ServicesMatch     bool `json:"services_match"`
	PolicyMatch       bool `json:"policy_match"`
	LANMatch          bool `json:"lan_match"`
	CacheOwned        bool `json:"cache_owned"`
	InventoryOnly     bool `json:"inventory_only"`
	ReturnVerified    bool `json:"return_verified"`
	InstallAuthorized bool `json:"install_authorized"`
	*ManualStopEvidence
}

func manualStopDiff(saved, live manualTree) ManualStopReport {
	r := ManualStopReport{InventoryOnly: true}
	count := func(name string) {
		switch name {
		case legacyManagerLog:
			r.ManagerLog++
		case "nikki/run/cache.db":
			r.NikkiCache++
		case "nikki/run/GeoIP.dat":
			r.GeoIP++
		case "nikki/run/GeoSite.dat":
			r.GeoSite++
		case "nikki/run/config.yaml":
			r.GeneratedConfig++
		case "wellboard/state.json":
			r.State++
		default:
			switch {
			case strings.HasPrefix(name, "nikki/profiles/"), strings.HasPrefix(name, "wellboard/profiles/"):
				r.Profiles++
			case strings.HasPrefix(name, "nikki/subscriptions/"), strings.HasPrefix(name, "wellboard/subscriptions/"):
				r.Subscriptions++
			default:
				r.Other++
			}
		}
	}
	for name, old := range saved {
		if old.Mode.IsDir() {
			r.SavedDirs++
		} else {
			r.SavedFiles++
		}
		now, ok := live[name]
		switch {
		case !ok:
			r.Missing++
		case old != now:
			r.Changed++
			if old.Mode != now.Mode {
				r.ModeChanges++
			}
		case old.Mode.IsDir():
			r.SameDirs++
			continue
		default:
			r.SameFiles++
			continue
		}
		count(name)
	}
	for name, now := range live {
		if now.Mode.IsDir() {
			r.LiveDirs++
		} else {
			r.LiveFiles++
		}
		if _, ok := saved[name]; !ok {
			r.Added++
			count(name)
		}
	}
	return r
}

// No roots selected: verify every block against the sealed manifest without
// extracting any user data. The existing destination must stay empty.
func manualStopManifest(j manualJournal, keyDir string) (manualTree, error) {
	key, err := manualKey(filepath.Join(keyDir, "uci.key"))
	if err != nil {
		return nil, ErrManualStopArchive
	}
	defer clear(key)
	binding, err := manualDataKey(j.Archive, key)
	if err != nil {
		return nil, ErrManualStopArchive
	}
	defer clear(binding)
	var saved manualTree
	err = processManualTree(filepath.Join(j.Archive, "data.wbk"), j.Scratch, binding, func(tree manualTree) (map[string]bool, error) {
		saved = tree
		return nil, nil
	}, true)
	if err != nil || len(saved) == 0 || !sameManualPair(j.Archive, keyDir, binding) {
		return nil, ErrManualStopArchive
	}
	return saved, nil
}

func withManualStopInventory(root, control, id string, check func() error, inspect func(manualJournal, string, func() error) error) error {
	return withPinnedManualStop(root, control, id, check, inspect, nil)
}

func withPinnedManualStop(root, control, id string, check func() error, inspect func(manualJournal, string, func() error) error, commitSync func(*os.File) error) error {
	return withStopMarker(root, control, id, check, inspect, false, commitSync)
}

func withStopMarker(root, control, id string, check func() error, inspect func(manualJournal, string, func() error) error, closedOnly bool, commitSync func(*os.File) error) error {
	if closedOnly && commitSync != nil || !validManualBackupID(id) || check == nil || inspect == nil || check() != nil {
		return ErrManualStopIdentity
	}
	ctl, err := keepBootOpen(control, true)
	if err != nil {
		return ErrManualStopIdentity
	}
	defer ctl.Close()
	if unix.Flock(int(ctl.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return ErrRollbackExists
	}
	stage := "stopping.json"
	if closedOnly {
		key := filepath.Join(filepath.Dir(control), "wb-keys-"+id)
		stage = filepath.Base(manualClosedPath(control, key))
	}
	mark, err := keepFile(filepath.Join(control, stage))
	if err != nil {
		return ErrManualStopIdentity
	}
	defer mark.Close()
	prepared, err := keepFile(filepath.Join(control, "prepared"))
	if err != nil {
		return ErrManualStopIdentity
	}
	defer prepared.Close()
	pins := manualRefresh{control: ctl, old: id, files: refreshPins{}}
	for _, path := range []string{filepath.Dir(control), control, mark.Name(), prepared.Name()} {
		if pins.files.add(path) != nil {
			return ErrManualStopIdentity
		}
	}
	archive, key, err := preparedManualPaths(control, id)
	if err != nil || pins.pinHistory(stage) != nil || pins.pinEmpty(id) != nil ||
		pins.pinDir(key, "journal.wbk", "services.wbk", "uci.key") != nil || pins.pinDir(archive, "data.wbk", "uci.wbk") != nil {
		return ErrManualStopIdentity
	}
	for _, path := range []string{key, archive} {
		dir, err := keepBootOpen(path, true)
		if err != nil {
			return ErrManualStopIdentity
		}
		defer dir.Close()
		if unix.Flock(int(dir.Fd()), unix.LOCK_SH|unix.LOCK_NB) != nil {
			return ErrRollbackExists
		}
	}
	var rec manualActive
	if closedOnly {
		rec, err = readManualMarker(control, stage)
	} else {
		rec, err = stoppingManualRecord(control)
	}
	if err != nil || rec.KeyDir != key {
		return ErrManualStopIdentity
	}
	j, err := readManualJournal(key)
	slot, scratch := manualInstallDirs(control, id)
	if err != nil || closedOnly && !j.TrackShutdown || j.Root != root || j.Archive != archive || j.Receipt != filepath.Join(filepath.Dir(control), "wb-receipt-"+id) || j.Slot != slot || j.Scratch != scratch || !j.Services.Nikki || j.Candidate == "" ||
		!manualReceiptLayout(root, j.Receipt, j.Backup, slot, archive, key, scratch, j.Kit, j.Candidate) ||
		!manualReceiptPath(root, control, j.Receipt, j.Backup, slot, archive, key, scratch, j.Kit, j.Candidate) ||
		pins.pinDir(j.Receipt, "arch", "installed", "receipt.json", "world") != nil {
		return ErrManualStopIdentity
	}
	for _, dir := range []string{j.Backup, j.Kit, j.Candidate} {
		if root == "/" && (filepath.Dir(dir) != "/root" || !manualBackupPath("/root", dir)) || pins.files.add(dir) != nil {
			return ErrManualStopIdentity
		}
	}
	info, err := mark.Stat()
	if err != nil {
		return ErrManualStopIdentity
	}
	name := stage
	guard := manualStartGuard(control, &name, rec, info, slot, func() error {
		if check() != nil || !keepBootSameDir(ctl, true) || !keepSameFile(mark, filepath.Join(control, name)) || !keepSameFile(prepared, prepared.Name()) || !pins.validFiles() || !refreshMarker(prepared.Name(), id) {
			return ErrManualStopIdentity
		}
		return nil
	})
	if guard() != nil {
		return ErrManualStopIdentity
	}
	if err := inspect(j, key, guard); err != nil {
		return err
	}
	if guard() != nil {
		return ErrManualStopIdentity
	}
	if commitSync == nil {
		return nil
	}
	closed := manualClosedPath(control, key)
	fd := int(ctl.Fd())
	if unix.Renameat2(fd, stage, fd, filepath.Base(closed), unix.RENAME_NOREPLACE) != nil {
		if guard() != nil {
			return ErrSnapshotPublished
		}
		return ErrRollbackExists
	}
	// Rename changes the ctime of exactly the marker and its parent. Keep
	// both descriptors open, and retain every other pin across the commit.
	name = filepath.Base(closed)
	delete(pins.files, mark.Name())
	delete(pins.files, control)
	if commitSync(ctl) != nil || guard() != nil || !keepMissing(mark.Name()) {
		return ErrSnapshotPublished
	}
	return nil
}

func verifyManualStopOrigin(j manualJournal, key string) error {
	if VerifyManualCandidateKit(j.Candidate) != nil {
		return ErrAPKKit
	}
	info, err := InspectManualJournal(key)
	if err != nil || info.PackagePhase != "original" || !info.InventoryOnly || info.InstallAuthorized {
		return ErrAPKInventory
	}
	binding, err := manualReceiptBinding(j.Archive, key, j.ProgramSHA, j.ControllerSHA)
	if err != nil {
		return ErrManualStopArchive
	}
	state, err := readManualState(j.Root)
	if err != nil {
		return ErrAPKInventory
	}
	raw, err := encodeManualReceipt(state, binding)
	if err != nil || store.Digest(raw) != j.Pin {
		return ErrAPKInventory
	}
	program, err := inspectManualProgram(j.Root, j.Backup, j.ProgramSHA, j.ControllerSHA)
	if err != nil || !program.InventoryOnly || program.InstallAuthorized {
		return ErrAPKConfigConflict
	}
	return nil
}

func inspectManualStopData(j manualJournal, key string, verify func() error) (ManualStopReport, error) {
	return inspectStopTrees(j, key, verify, nil)
}

func inspectStopTrees(j manualJournal, key string, verify func() error, runtime func(manualTree, manualTree) (*ManualStopEvidence, error)) (ManualStopReport, error) {
	var empty ManualStopReport
	etc := filepath.Join(j.Root, "etc")
	config := filepath.Join(etc, "config")
	stamps, err := manualUCIStamps(config)
	if err != nil {
		return empty, ErrManualUCIChanged
	}
	before, err := runManualUCI(etc, j.Archive, key, false)
	if err != nil || !before.RestoreVerified || before.InstallAuthorized {
		return empty, ErrManualUCIChanged
	}
	saved, err := manualStopManifest(j, key)
	if err != nil {
		return empty, err
	}
	first, err := scanManualTree(etc)
	if err != nil {
		return empty, err
	}
	var evidence *ManualStopEvidence
	if runtime != nil {
		evidence, err = runtime(saved, first)
		if err != nil {
			return empty, err
		}
		if evidence == nil {
			return empty, ErrSnapshot
		}
	}
	if err := verify(); err != nil {
		return empty, err
	}
	after, err := runManualUCI(etc, j.Archive, key, false)
	if err != nil || before != after {
		return empty, ErrManualUCIChanged
	}
	second, err := scanManualTree(etc)
	if err != nil || !maps.Equal(first, second) {
		return empty, ErrManualTreeChanged
	}
	if now, e := manualUCIStamps(config); e != nil || now != stamps {
		return empty, ErrManualUCIChanged
	}
	r := manualStopDiff(saved, second)
	r.UCIFiles = before.Files
	r.ManualStopEvidence = evidence
	return r, nil
}

// InspectManualStop requires the installer, migration and procd locks throughout.
func InspectManualStop(id string, read func() (ServicePIDs104, error), check func() error) (ManualStopReport, error) {
	return inspectStopInventory(id, read, check, nil, nil)
}

func inspectStopInventory(id string, read func() (ServicePIDs104, error), check func() error, refs []string, tags ManualIPCheck) (ManualStopReport, error) {
	return inspectStopStage(id, read, check, refs, tags, false)
}

func inspectStopStage(id string, read func() (ServicePIDs104, error), check func() error, refs []string, tags ManualIPCheck, closedOnly bool) (ManualStopReport, error) {
	var empty, report ManualStopReport
	var fs unix.Statfs_t
	if os.Geteuid() != 0 || os.Getuid() != 0 || os.Getgid() != os.Getegid() || read == nil || unix.Statfs("/tmp", &fs) != nil || fs.Type != unix.TMPFS_MAGIC {
		return empty, ErrSnapshot
	}
	control, err := manualWorkspace("/root", false)
	if err != nil {
		return empty, err
	}
	err = withStopMarker("/", control, id, check, func(j manualJournal, key string, guard func() error) error {
		first, err := read()
		if err != nil {
			return ErrManualStopServices
		}
		plan, err := first.ManualPlan()
		if err != nil || !plan.Nikki || !plan.WellBoard {
			return ErrManualStopServices
		}
		proc, err := pinSelectorProcess(first.Nikki)
		if err != nil {
			return ErrManualStopServices
		}
		owned := proc.ownsCache()
		stable := func() error {
			if err := guard(); err != nil {
				return err
			}
			now, e := read()
			if e != nil || now != first || !proc.valid() || owned != proc.ownsCache() {
				return ErrManualStopServices
			}
			return nil
		}
		verify := func() error {
			if err := stable(); err != nil {
				return err
			}
			return verifyManualStopOrigin(j, key)
		}
		if err := verify(); err != nil {
			return err
		}
		if !closedOnly && tags == nil {
			report, err = inspectManualStopData(j, key, verify)
		} else {
			report, err = inspectStopTrees(j, key, verify, func(saved, live manualTree) (*ManualStopEvidence, error) {
				if !owned || plan != j.Services || saved["nikki/run/config.yaml"] != live["nikki/run/config.yaml"] {
					return nil, ErrManualStopServices
				}
				return collectStopEvidence(j, key, first, stable, saved, live, refs, tags)
			})
		}
		if err != nil {
			return err
		}
		report.OriginalPackages = true
		report.OriginalProgram = true
		report.ServicesMatch = j.Services.Nikki == plan.Nikki && j.Services.WellBoard == plan.WellBoard
		report.PolicyMatch = j.Services.NikkiPolicy == plan.NikkiPolicy
		report.LANMatch = j.Services.NikkiLAN == plan.NikkiLAN
		report.CacheOwned = owned
		return stable()
	}, closedOnly, nil)
	if err != nil {
		return empty, err
	}
	return report, nil
}
