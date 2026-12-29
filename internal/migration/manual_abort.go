package migration

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func manualAbortEvidence(saved, live manualTree, evidence *ManualStopEvidence, digest string) bool {
	if evidence == nil || !validReceiptHash(digest) {
		return false
	}
	diff := manualStopDiff(saved, live)
	if diff.Added != 0 || diff.Missing != 0 || diff.ModeChanges != 0 || diff.ManagerLog != 1 ||
		diff.Changed != diff.ManagerLog+diff.NikkiCache+diff.GeoIP || diff.SameDirs != diff.SavedDirs {
		return false
	}
	for _, name := range []string{legacyManagerLog, "nikki/run/cache.db", "nikki/run/GeoIP.dat"} {
		for _, tree := range []manualTree{saved, live} {
			item := tree[name]
			if item.Mode != 0600 && item.Mode != 0644 || item.Size <= 0 || !validReceiptHash(item.Digest) {
				return false
			}
		}
	}
	e := evidence
	return e.LogOwned && e.LogPrefix && e.LogShutdown && e.LogReplay && e.LogRecords == 4 && e.LogUnknown == 0 &&
		e.LogAuthDisabled && !e.LogAuth && e.LogLocalOrder && e.LocalLogReplay && e.LocalListener &&
		e.LogListen && e.LogMonitor && e.LogNumeric && e.LogLocalIP && e.LogDefaultPort && !e.LogWildcard &&
		live["nikki/run/GeoIP.dat"].Digest == digest && e.GeoIPReference == 1 && e.GeoIPTags > 0 &&
		e.ChoicesVerified && e.SelectorCount > 0 && e.SelectorCount == e.SavedChoices && e.SavedChoices == e.MatchingChoices &&
		e.AutomaticGroups > 0 && e.AutomaticServers >= 2 && e.MenuChoices > 0 && e.MenuTCPUDP
}

type manualAbortWindow struct {
	stable func() error
	manualSourcePins
}

func (w *manualAbortWindow) check() error {
	if w.stable != nil {
		if err := w.stable(); err != nil {
			return err
		}
	}
	if w.etc == "" {
		return nil
	}
	return w.checkSources()
}

func (w *manualAbortWindow) pin(j manualJournal, tree manualTree) error {
	etc := filepath.Join(j.Root, "etc")
	stamps, err := manualUCIStamps(filepath.Join(etc, "config"))
	if err != nil {
		return ErrManualUCIChanged
	}
	if err := w.pinSources(etc, tree, stamps); err != nil {
		return err
	}
	return w.check()
}

func pinAbortServices(want ManualServicePlan, read func() (ServicePIDs104, error)) (ServicePIDs104, func() error, error) {
	var empty ServicePIDs104
	first, err := read()
	if err != nil {
		return empty, nil, ErrManualStopServices
	}
	plan, err := first.ManualPlan()
	if err != nil || plan != want || !plan.WellBoard || !plan.Nikki || plan.NikkiPolicy == "core-only" || plan.NikkiLAN == "router-only:" {
		return empty, nil, ErrManualStopServices
	}
	proc, err := pinSelectorProcess(first.Nikki)
	manager := pinLocalManager(first.WellBoard)
	if err != nil || !proc.ownsCache() || manager == nil {
		return empty, nil, ErrManualStopServices
	}
	return first, func() error {
		current, err := read()
		if err != nil || current != first || !proc.valid() || !proc.ownsCache() || !manager.valid() {
			return ErrManualStopServices
		}
		return nil
	}, nil
}

func checkAbortWindow(guard func() error, evidence func() (*ManualStopEvidence, error), paths func() error) error {
	if guard == nil || evidence == nil || paths == nil {
		return ErrSnapshot
	}
	if err := guard(); err != nil {
		return err
	}
	before, err := evidence()
	if err != nil {
		return err
	}
	if before == nil {
		return ErrSnapshot
	}
	want := *before
	if err := guard(); err != nil {
		return err
	}
	if err := paths(); err != nil {
		return err
	}
	if err := guard(); err != nil {
		return err
	}
	after, err := evidence()
	if err != nil {
		return err
	}
	if after == nil || *after != want {
		return ErrManualTreeChanged
	}
	return guard()
}

// VerifyManualAbort is only for a pre-APK stop with both legacy services
// already running. The caller holds all five outer locks and supplies an
// independently verified GeoIP digest and both connectivity probes.
func VerifyManualAbort(id, digest string, read func() (ServicePIDs104, error), check func() error, tags ManualIPCheck, observe func(ManualServicePlan, func() error) error, commit bool) error {
	var fs unix.Statfs_t
	if !validManualBackupID(id) || !validReceiptHash(digest) || read == nil || check == nil || tags == nil || observe == nil ||
		os.Getuid() != 0 || os.Geteuid() != 0 || os.Getgid() != os.Getegid() || unix.Statfs("/tmp", &fs) != nil || fs.Type != unix.TMPFS_MAGIC {
		return ErrSnapshot
	}
	if _, _, err := manualBuildPins(); err != nil {
		return err
	}
	control, err := manualWorkspace("/root", false)
	if err != nil {
		return err
	}
	var window manualAbortWindow
	var syncDir func(*os.File) error
	if commit {
		syncDir = (*os.File).Sync
	}
	ready := func() error {
		if err := check(); err != nil {
			return err
		}
		return window.check()
	}
	return withPinnedManualStop("/", control, id, ready, func(j manualJournal, key string, guard func() error) error {
		first, stable, err := pinAbortServices(j.Services, read)
		if err != nil {
			return err
		}
		window.stable = stable
		verify := func() error {
			if err := guard(); err != nil {
				return err
			}
			return verifyManualStopOrigin(j, key)
		}
		if err := verify(); err != nil {
			return err
		}
		_, err = inspectStopTrees(j, key, verify, func(saved, live manualTree) (*ManualStopEvidence, error) {
			if err := window.pin(j, live); err != nil {
				return nil, err
			}
			if saved["nikki/run/config.yaml"] != live["nikki/run/config.yaml"] || live["nikki/run/GeoIP.dat"].Digest != digest {
				return nil, ErrManualTreeChanged
			}
			var result *ManualStopEvidence
			err := checkAbortWindow(guard, func() (*ManualStopEvidence, error) {
				evidence, err := stopRuntimeEvidence(j, key, first, guard, saved, live, []string{digest}, tags)
				if err != nil {
					return nil, err
				}
				if !manualAbortEvidence(saved, live, evidence, digest) {
					return nil, ErrManualTreeChanged
				}
				result = evidence
				return evidence, nil
			}, func() error { return observe(j.Services, guard) })
			return result, err
		})
		return err
	}, syncDir)
}
