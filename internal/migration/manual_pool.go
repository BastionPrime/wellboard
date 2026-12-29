package migration

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

type ManualPoolReport struct {
	Rule              int  `json:"rule"`
	Members           int  `json:"members"`
	Selectors         int  `json:"selectors"`
	SavedChoices      int  `json:"saved_choices"`
	Automatic         bool `json:"automatic"`
	Attempted         bool `json:"attempted"`
	Acknowledged      bool `json:"acknowledged"`
	Verified          bool `json:"verified"`
	InstallAuthorized bool `json:"install_authorized"`
}

// Only the separate recovery executable dispatches this operation, under the
// installer, migration and service locks. It never advances the installer.
func ManualPool(id string, rule, members int, action string, read func() (ServicePIDs104, error), guard func() error) (report ManualPoolReport, result error) {
	var fs unix.Statfs_t
	if !validManualBackupID(id) || rule < 1 || rule > 4096 || members < 2 || members > 64 || read == nil || guard == nil ||
		(action != "preview" && action != "enable-auto" && action != "restore-fixed") || os.Getuid() != 0 || os.Geteuid() != 0 || os.Getgid() != os.Getegid() ||
		unix.Statfs("/tmp", &fs) != nil || fs.Type != unix.TMPFS_MAGIC || guard() != nil {
		return report, ErrSnapshot
	}
	if _, _, err := manualBuildPins(); err != nil {
		return report, err
	}
	control, err := manualWorkspace("/root", false)
	if err != nil {
		return report, err
	}
	lock, err := keepBootOpen(control, true)
	if err != nil {
		return report, err
	}
	defer lock.Close()
	if unix.Flock(keepBootFD(lock), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return report, ErrRollbackExists
	}
	archive, key, err := preparedManualPaths(control, id)
	if err != nil {
		return report, err
	}
	window, err := pinPoolBackup(lock, id)
	if err != nil {
		return report, err
	}
	defer window.prepared.Close()
	plan, err := savedManualServices(key)
	if err != nil {
		return report, err
	}
	first, stable, err := pinAbortServices(plan, read)
	if err != nil {
		return report, err
	}
	proc, err := pinSelectorProcess(first.Nikki)
	if err != nil || stable() != nil {
		return report, ErrManualStopServices
	}
	scratch, err := os.MkdirTemp("/tmp", "wb-restore-")
	if err != nil {
		return report, ErrSnapshot
	}
	defer func() {
		if os.RemoveAll(scratch) != nil || guard() != nil || stable() != nil {
			report.Verified = false
			result = ErrSnapshot
		}
	}()
	pair, err := RestoreManualOffline(archive, key, scratch)
	if err != nil || !pair.RestoreVerified || pair.InstallAuthorized || !window.validFiles() {
		return report, ErrSnapshot
	}
	root := filepath.Join(scratch, "restored")
	feeds, err := readManualSources(context.Background(), root)
	if err != nil {
		return report, err
	}
	target, err := preparedPool(root, feeds, rule, members)
	if err != nil {
		return report, err
	}
	saved, err := scanManualTree(root)
	if err != nil {
		return report, err
	}
	config, err := manualConfigDigest(filepath.Join(root, "config"))
	if err != nil {
		return report, err
	}
	settings, err := selectorSettings(target.policy.digest)
	if err != nil || settings.Profile.Store == nil || !*settings.Profile.Store {
		return report, ErrNikkiRules104
	}
	addr, ok := selectorEndpoint(settings.Endpoint)
	if !ok {
		return report, ErrNikkiRules104
	}
	check := func() bool {
		if guard() != nil || stable() != nil || window.checkReservation("", false, false) != nil || !window.sources.files.valid() || !proc.valid() || !proc.ownsCache() {
			return false
		}
		_, err := selectorSettings(target.policy.digest)
		return err == nil
	}
	if err := pinPoolLive(window, "/etc", saved, config, action == "enable-auto"); err != nil || !check() {
		return report, ErrManualTreeChanged
	}
	observe := func(raw []byte) (poolReading, error) {
		var empty poolReading
		if !check() {
			return empty, ErrSnapshot
		}
		if raw == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			var reason string
			raw, reason = readSelectorGroups(ctx, addr, settings.Secret, proc.confirmPeer)
			defer clear(raw)
			if reason != "" {
				return empty, ErrNikkiRules104
			}
		}
		live, err := poolLiveChoices("/etc", scratch, window.sources.tree[shutdownCachePath])
		if err != nil {
			return empty, err
		}
		reading, err := target.match(raw, live)
		if err != nil || !check() {
			return empty, ErrNikkiRules104
		}
		return reading, nil
	}
	change := func(restore string, allow func([]byte) bool) (bool, bool) {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		return changePoolSelection(ctx, addr, settings.Secret, proc.confirmPeer, target.group, restore, func(body []byte) bool {
			return allow(body) && window.check("", false, false) == nil && check()
		})
	}
	refresh := func() error {
		if err := pinPoolLive(window, "/etc", saved, config, false); err != nil || !check() {
			return ErrManualTreeChanged
		}
		return nil
	}
	report = ManualPoolReport{Rule: rule, Members: members, Selectors: len(target.selectors), SavedChoices: len(target.saved)}
	if err := report.transition(action, target.saved[target.group], observe, change, refresh); err != nil {
		return report, err
	}
	if window.check("", false, false) != nil || !check() {
		return report, ErrManualTreeChanged
	}
	report.Verified = true
	return report, nil
}

func (r *ManualPoolReport) transition(action, saved string, observe func([]byte) (poolReading, error), change func(string, func([]byte) bool) (bool, bool), refresh func() error) error {
	before, err := observe(nil)
	if err != nil || before.now == "" {
		return ErrNikkiRules104
	}
	r.Automatic = before.automatic
	if action == "preview" {
		if after, err := observe(nil); err != nil || after != before {
			return ErrNikkiRules104
		}
		return nil
	}
	if !validPoolMember(saved) || (action != "enable-auto" && action != "restore-fixed") || before.automatic != (action == "restore-fixed") || !before.automatic && before.now != saved {
		return ErrNikkiRules104
	}
	restore := ""
	if action == "restore-fixed" {
		restore = saved
	}
	allowed := false
	r.Attempted, r.Acknowledged = change(restore, func(body []byte) bool {
		if allowed || len(body) == 0 {
			return false
		}
		current, err := observe(body)
		allowed = err == nil && current == before
		return allowed
	})
	// Never retry a write with an unknown outcome. Preview remains available
	// against this preparation until it is explicitly refreshed.
	if !allowed || !r.Attempted || !r.Acknowledged || refresh() != nil {
		return ErrNikkiRules104
	}
	after, err := observe(nil)
	if err != nil || after.now == "" || after.automatic == before.automatic || !after.automatic && after.now != saved {
		return ErrNikkiRules104
	}
	if last, err := observe(nil); err != nil || last != after {
		return ErrNikkiRules104
	}
	r.Automatic = after.automatic
	return nil
}

func pinPoolBackup(lock *os.File, id string) (*manualRefresh, error) {
	if lock == nil || !keepBootSameDir(lock, true) || !validManualBackupID(id) {
		return nil, ErrSnapshot
	}
	if _, _, err := preparedManualPaths(lock.Name(), id); err != nil {
		return nil, err
	}
	prepared, err := keepFile(filepath.Join(lock.Name(), "prepared"))
	if err != nil {
		return nil, err
	}
	r := &manualRefresh{control: lock, prepared: prepared, old: id, files: refreshPins{}}
	r.marker, err = refreshStamp(prepared.Name())
	if err != nil || r.pinHistory("") != nil || r.pinEmpty(id) != nil || r.pinPair(id) != nil || !keepSameFile(prepared, prepared.Name()) || !refreshMarker(prepared.Name(), id) {
		prepared.Close()
		return nil, ErrRollbackExists
	}
	return r, nil
}

func pinPoolLive(r *manualRefresh, etc string, saved manualTree, config string, exact bool) error {
	stamps, err := manualUCIStamps(filepath.Join(etc, "config"))
	if err != nil {
		return err
	}
	previous := r.sources
	r.sources = manualSourcePins{}
	if err := r.pinLive(etc, stamps); err != nil {
		return err
	}
	live := r.sources.tree
	if config == "" || r.sources.config != config || (!maps.Equal(saved, live) && (exact || !manualCacheOnly(saved, live))) {
		return ErrManualTreeChanged
	}
	if previous.etc != "" {
		if previous.etc != etc || previous.uci != stamps || !manualCacheOnly(previous.tree, live) {
			return ErrManualTreeChanged
		}
		cache := filepath.Join(etc, shutdownCachePath)
		for path, stamp := range previous.files {
			current, ok := r.sources.files[path]
			if !ok || (path != cache && stamp != current) || stamp.dev != current.dev || stamp.ino != current.ino {
				return ErrManualTreeChanged
			}
		}
	}
	return r.check("", false, false)
}

func poolLiveChoices(etc, scratch string, entry manualTreeEntry) (values map[string]string, result error) {
	data, err := stopRuntimeFile(etc, shutdownCachePath, entry, manualSelectorCacheMax)
	if err != nil {
		return nil, err
	}
	defer clear(data)
	tmp, err := os.MkdirTemp(scratch, "pool-")
	if err != nil {
		return nil, ErrSnapshot
	}
	defer func() {
		if os.RemoveAll(tmp) != nil {
			values, result = nil, ErrSnapshot
		}
	}()
	root := filepath.Join(tmp, "restored")
	if os.MkdirAll(filepath.Join(root, "nikki/run"), 0700) != nil || write104(filepath.Join(root, shutdownCachePath), data) != nil {
		return nil, ErrSnapshot
	}
	return poolChoices(root)
}
