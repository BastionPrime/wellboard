package migration

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/wellboard/wellboard/internal/model"
)

type ManualIPCheck func([]byte, model.Profile) int

type ManualStopEvidence struct {
	LogOwned         bool `json:"log_owned"`
	LogPrefix        bool `json:"log_prefix"`
	LogRecords       int  `json:"log_records"`
	LogShutdown      bool `json:"log_shutdown"`
	LogProfile       bool `json:"log_profile"`
	LogAuth          bool `json:"log_auth"`
	LogListen        bool `json:"log_listen"`
	LogMonitor       bool `json:"log_monitor"`
	LogAuthDisabled  bool `json:"log_auth_disabled"`
	LogAuthOther     bool `json:"log_auth_other"`
	LogManagerOther  bool `json:"log_manager_other"`
	LogMonitorOther  bool `json:"log_monitor_other"`
	LogWarning       bool `json:"log_warning"`
	LogNikkiOther    bool `json:"log_nikki_other"`
	LogUnknown       int  `json:"log_unknown"`
	LogReplay        bool `json:"log_replay"`
	LogSequence      bool `json:"log_sequence"`
	LocalLogReplay   bool `json:"local_log_replay"`
	LocalListener    bool `json:"local_listener"`
	LogLocalOrder    bool `json:"log_local_order"`
	LogLocalIP       bool `json:"log_local_ip"`
	LogLocalName     bool `json:"log_local_name"`
	LogDefaultPort   bool `json:"log_default_port"`
	LogDevMode       bool `json:"log_nonproduction"`
	LogWildcard      bool `json:"log_wildcard"`
	LogNumeric       bool `json:"log_numeric"`
	GeoIPReference   int  `json:"geoip_reference"`
	GeoIPTags        int  `json:"geoip_tags"`
	SelectorCount    int  `json:"selector_count"`
	SavedChoices     int  `json:"saved_choices"`
	MatchingChoices  int  `json:"matching_choices"`
	ChoicesVerified  bool `json:"choices_verified"`
	AutomaticGroups  int  `json:"automatic_groups"`
	AutomaticServers int  `json:"automatic_servers"`
	MenuChoices      int  `json:"menu_choices"`
	MenuTCPUDP       bool `json:"menu_tcp_udp"`
	ManualCacheDiff
}

func InspectManualRuntime(id string, read func() (ServicePIDs104, error), check func() error, refs []string, tags ManualIPCheck) (ManualStopReport, error) {
	if tags == nil || len(refs) == 0 || len(refs) > 4 {
		return ManualStopReport{}, ErrSnapshot
	}
	for i, digest := range refs {
		if !validReceiptHash(digest) || slices.Contains(refs[:i], digest) {
			return ManualStopReport{}, ErrSnapshot
		}
	}
	return inspectStopInventory(id, read, check, slices.Clone(refs), tags)
}

// The caller holds shared locks on the archive and key directories. Do not
// attempt the offline command's exclusive lock on a second descriptor.
func stopRestoreProfile(j manualJournal, keyDir, dest string, saved manualTree) error {
	key, err := manualKey(filepath.Join(keyDir, "uci.key"))
	if err != nil {
		return ErrManualStopArchive
	}
	defer clear(key)
	binding, err := manualDataKey(j.Archive, key)
	if err != nil {
		return ErrManualStopArchive
	}
	defer clear(binding)
	if err := restoreManualTree(filepath.Join(j.Archive, "data.wbk"), dest, binding); err != nil {
		return err
	}
	if restoreManualUCI(filepath.Join(j.Archive, "uci.wbk"), filepath.Join(dest, "config"), key) != nil || !sameManualPair(j.Archive, keyDir, binding) {
		return ErrManualStopArchive
	}
	if tree, e := scanManualTree(dest); e != nil || !maps.Equal(tree, saved) {
		return ErrManualStopArchive
	}
	return nil
}

func (r *ManualStopEvidence) compareChoices(selection *manualSelection, current map[string]string) error {
	if selection == nil || selection.captured == nil || selection.verify() != nil {
		return ErrNikkiRules104
	}
	for _, row := range selection.captured.selectors {
		switch row.kind {
		case "Selector":
			r.SelectorCount++
			if row.explicit != "" && row.explicit == row.now {
				r.SavedChoices++
				if current[row.name] == row.explicit {
					r.MatchingChoices++
				}
			}
		case "Fallback":
			if !row.automatic || row.explicit != "" || len(row.all) < 2 || !slices.Contains(row.all, row.now) {
				return ErrNikkiRules104
			}
			r.AutomaticGroups++
			r.AutomaticServers += len(row.all)
		default:
			return ErrNikkiRules104
		}
	}
	r.ChoicesVerified = r.SelectorCount > 0 && r.MatchingChoices == r.SelectorCount && len(current) == r.SelectorCount
	r.MenuChoices = selection.projection.PreservedChoices
	r.MenuTCPUDP = selection.projection.FirstMatch == "tcp_udp"
	return nil
}

func (r *ManualStopEvidence) checkCache(etc, temp string, selection *manualSelection, entry manualTreeEntry) error {
	if selection == nil || selection.captured == nil {
		return ErrNikkiRules104
	}
	var names []string
	for _, row := range selection.captured.selectors {
		if row.kind == "Selector" {
			names = append(names, row.name)
		}
	}
	// Never open the running daemon's Bolt database with a second database
	// handle. Read the bounded, digest-checked snapshot on tmpfs instead.
	const cache = "nikki/run/cache.db"
	data, err := stopRuntimeFile(etc, cache, entry, manualSelectorCacheMax)
	if err != nil {
		return err
	}
	defer clear(data)
	current := filepath.Join(temp, "current", "restored")
	if !privateDir(temp) || !keepMissing(filepath.Join(temp, "current")) || os.MkdirAll(filepath.Join(current, "nikki/run"), 0700) != nil || write104(filepath.Join(current, cache), data) != nil {
		return ErrSnapshot
	}
	choices, err := readManualSelectorCache(current, names)
	if err != nil {
		return err
	}
	return r.compareChoices(selection, choices)
}

func stopRuntimeEvidence(j manualJournal, keyDir string, pids ServicePIDs104, guard func() error, saved, live manualTree, refs []string, tags ManualIPCheck) (result *ManualStopEvidence, resultErr error) {
	if tags == nil {
		return nil, ErrManualStopIdentity
	}
	return collectStopEvidence(j, keyDir, pids, guard, saved, live, refs, tags)
}

func collectStopEvidence(j manualJournal, keyDir string, pids ServicePIDs104, guard func() error, saved, live manualTree, refs []string, tags ManualIPCheck) (result *ManualStopEvidence, resultErr error) {
	if guard == nil || guard() != nil || j.Root != "/" || !manualLocalDirs(j.Archive, keyDir) {
		return nil, ErrManualStopIdentity
	}
	tmp, err := os.MkdirTemp("/tmp", "wb-restore-")
	if err != nil {
		return nil, ErrSnapshot
	}
	defer func() {
		if os.RemoveAll(tmp) != nil {
			result, resultErr = nil, ErrSnapshot
		}
	}()
	root := filepath.Join(tmp, "restored")
	if err := stopRestoreProfile(j, keyDir, root, saved); err != nil {
		return nil, err
	}
	if err := guard(); err != nil {
		return nil, err
	}
	feeds, err := readManualSources(context.Background(), root)
	if err != nil {
		return nil, ErrNikkiSources104
	}
	r := &ManualStopEvidence{}
	const etc = "/etc"
	log, err := stopRuntimeFile(etc, legacyManagerLog, live[legacyManagerLog], 8<<20)
	if err != nil {
		return nil, err
	}
	r.LogOwned = managerOwnsLog(pids.WellBoard, etc)
	r.inspectRestartLog(log, saved[legacyManagerLog])
	clear(log)
	listener := pinLocalManager(pids.WellBoard)
	selection := &manualSelection{pid: pids.Nikki}
	compile := func(_, _ string, profile model.Profile) error {
		if tags == nil {
			return nil
		}
		const path = "nikki/run/GeoIP.dat"
		if !keepMissing(filepath.Join(etc, "nikki/run/geoip.dat")) {
			return ErrManualTreeChanged
		}
		entry := live[path]
		data, err := stopRuntimeFile(etc, path, entry, 128<<20)
		if err != nil {
			return err
		}
		defer clear(data)
		r.GeoIPReference = slices.Index(refs, entry.Digest) + 1
		if r.GeoIPReference > 0 {
			r.GeoIPTags = tags(data, profile)
		}
		return nil
	}
	if err := compileManualRoutesWithSelection(root, feeds, compile, guard, selection); err != nil {
		return nil, err
	}
	if err := r.checkCache(etc, tmp, selection, live["nikki/run/cache.db"]); err != nil {
		return nil, err
	}
	if tags == nil {
		r.ManualCacheDiff, err = compareCacheCopies(tmp)
		if err != nil {
			return nil, err
		}
	}
	if guard() != nil || r.LogOwned != managerOwnsLog(pids.WellBoard, etc) {
		return nil, ErrManualStopServices
	}
	if listener != nil {
		if !listener.valid() {
			return nil, ErrManualStopServices
		}
		r.LocalListener = true
	}
	return r, nil
}
