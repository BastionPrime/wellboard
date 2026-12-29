package migration

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/store"
)

func TestManualAbortEvidence(t *testing.T) {
	entry := func(value string) manualTreeEntry {
		return manualTreeEntry{Mode: 0600, Size: int64(len(value)), Digest: store.Digest([]byte(value))}
	}
	const cache = "nikki/run/cache.db"
	const geo = "nikki/run/GeoIP.dat"
	const subscription = "nikki/subscriptions/feed.yaml"
	saved := manualTree{legacyManagerLog: entry("start"), cache: entry("past"), geo: entry("past"), subscription: entry("same")}
	for _, tc := range []string{"ok", "unrelated change", "missing", "new", "mode", "log absent", "log unchanged", "missing proof", "owner", "prefix", "order", "new startup", "extra log", "listener", "wildcard", "no geo", "other geo", "invalid tags", "no choices", "different choice", "lost fallback", "lost udp"} {
		t.Run(tc, func(t *testing.T) {
			live := maps.Clone(saved)
			live[legacyManagerLog], live[cache], live[geo] = entry("start-stop-start"), entry("live"), entry("live")
			pin := live[geo].Digest
			e := &ManualStopEvidence{
				LogOwned: true, LogPrefix: true, LogShutdown: true, LogReplay: true, LogRecords: 4,
				LogAuthDisabled: true, LogLocalOrder: true, LocalLogReplay: true, LocalListener: true,
				LogListen: true, LogMonitor: true, LogNumeric: true, LogLocalIP: true, LogDefaultPort: true,
				GeoIPReference: 1, GeoIPTags: 7, ChoicesVerified: true, SelectorCount: 4, SavedChoices: 4,
				MatchingChoices: 4, AutomaticGroups: 1, AutomaticServers: 14, MenuChoices: 4, MenuTCPUDP: true,
			}
			switch tc {
			case "unrelated change":
				live[subscription] = entry("edit")
			case "missing":
				delete(live, subscription)
			case "new":
				live["nikki/run/new"] = entry("edit")
			case "mode":
				c := live[cache]
				c.Mode = 0644
				live[cache] = c
			case "log absent":
				delete(live, legacyManagerLog)
			case "log unchanged":
				live[legacyManagerLog] = saved[legacyManagerLog]
			case "missing proof":
				e = nil
			case "owner":
				e.LogOwned = false
			case "prefix":
				e.LogPrefix = false
			case "order":
				e.LogLocalOrder = false
			case "new startup":
				e.LocalLogReplay = false
			case "extra log":
				e.LogRecords++
			case "listener":
				e.LocalListener = false
			case "wildcard":
				e.LogWildcard = true
			case "no geo":
				e.GeoIPReference = 0
			case "other geo":
				pin = saved[geo].Digest
			case "invalid tags":
				e.GeoIPTags = 0
			case "no choices":
				e.ChoicesVerified = false
			case "different choice":
				e.MatchingChoices--
			case "lost fallback":
				e.AutomaticGroups = 0
			case "lost udp":
				e.MenuTCPUDP = false
			}
			if manualAbortEvidence(saved, live, e, pin) != (tc == "ok") {
				t.Fatal("wrong evidence decision")
			}
		})
	}
}

func TestManualAbortWindow(t *testing.T) {
	for _, kind := range []string{"valid", "no first", "no second", "router", "lan", "late change", "moved pid", "last guard"} {
		t.Run(kind, func(t *testing.T) {
			reads, probes, checks := 0, 0, 0
			e := &ManualStopEvidence{MatchingChoices: 4}
			err := checkAbortWindow(func() error {
				checks++
				if checks == 3 && kind == "moved pid" || checks == 4 && kind == "last guard" {
					return ErrManualStopServices
				}
				return nil
			}, func() (*ManualStopEvidence, error) {
				reads++
				if reads == 1 && kind == "no first" || reads == 2 && kind == "no second" {
					return nil, nil
				}
				return e, nil
			}, func() error {
				probes++
				if reads != 1 || probes != 1 {
					t.Fatal("unexpected probe order")
				}
				if kind == "router" || kind == "lan" {
					return ErrSnapshot
				}
				if kind == "late change" {
					e.MatchingChoices--
				}
				return nil
			})
			if (err == nil) != (kind == "valid") || err == nil && (reads != 2 || probes != 1 || checks != 4) {
				t.Fatal("incomplete checks")
			}
		})
	}
	if checkAbortWindow(nil, nil, nil) == nil {
		t.Fatal("missing observers accepted")
	}
}

func TestManualAbortPins(t *testing.T) {
	for _, kind := range []string{"file", "config", "services"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			etc, _ := manualTreeFixture(t)
			manualUCIMust(t, os.Rename(etc, filepath.Join(root, "etc")))
			etc = filepath.Join(root, "etc")
			tree, err := scanManualTree(etc)
			manualUCIMust(t, err)
			var lost error
			w := manualAbortWindow{stable: func() error { return lost }}
			manualUCIMust(t, w.pin(manualJournal{Root: root}, tree))
			switch kind {
			case "file":
				manualUCIMust(t, os.WriteFile(filepath.Join(etc, "wellboard/state.json"), []byte("changed"), 0600))
			case "config":
				manualUCIMust(t, os.WriteFile(filepath.Join(etc, "config/nikki"), []byte("changed"), 0600))
			case "services":
				lost = ErrManualStopServices
			}
			if w.check() == nil {
				t.Fatal("allowed drift after probe")
			}
		})
	}
}

func TestManualAbortCommit(t *testing.T) {
	for _, kind := range []string{"check only", "approved", "probe fails", "conflict", "replace", "sync failure", "postcondition", "wrong ID"} {
		t.Run(kind, func(t *testing.T) {
			root, control, id, key, j := manualInspectStopFixture(t)
			mark := filepath.Join(control, "stopping.json")
			closed := manualClosedPath(control, key)
			before, err := os.Lstat(mark)
			manualUCIMust(t, err)
			if kind == "wrong ID" {
				id = strings.Repeat("b", 32)
			}
			lost := false
			check := func() error {
				if lost {
					return ErrManualStopServices
				}
				return nil
			}
			calls, syncs := 0, 0
			inspect := func(got manualJournal, k string, guard func() error) error {
				calls++
				if got != j || k != key || guard() != nil || !keepMissing(closed) {
					t.Fatal("unexpected inspection inputs")
				}
				switch kind {
				case "probe fails":
					return ErrSnapshot
				case "conflict":
					manualUCIMust(t, write104(closed, []byte("foreign")))
				case "replace":
					raw, e := os.ReadFile(mark)
					manualUCIMust(t, e)
					manualUCIMust(t, write104(mark+".new", raw))
					manualUCIMust(t, os.Rename(mark+".new", mark))
				}
				return nil
			}
			syncDir := func(f *os.File) error {
				syncs++
				if f.Name() != control || !keepMissing(mark) {
					t.Fatal("invalid commit boundary")
				}
				if kind == "sync failure" {
					return ErrSnapshot
				}
				lost = kind == "postcondition"
				return f.Sync()
			}
			if kind == "check only" {
				syncDir = nil
			}
			err = withPinnedManualStop(root, control, id, check, inspect, syncDir)
			uncertain := kind == "sync failure" || kind == "postcondition"
			committed := kind == "approved" || uncertain
			if (err == nil) != (kind == "approved" || kind == "check only") || errors.Is(err, ErrSnapshotPublished) != uncertain || (syncs == 1) != committed || (calls == 0) != (kind == "wrong ID") {
				t.Fatalf("unexpected result %v calls=%d syncs=%d", err, calls, syncs)
			}
			if committed {
				after, e := os.Lstat(closed)
				manualUCIMust(t, e)
				if !os.SameFile(before, after) || !keepMissing(mark) || !refreshMarker(filepath.Join(control, "prepared"), id) {
					t.Fatal("lost marker identity")
				}
				lost = false
				if withPinnedManualStop(root, control, id, check, inspect, syncDir) == nil || calls != 1 || syncs != 1 {
					t.Fatal("committed operation replayed")
				}
				if kind == "approved" {
					etc, _ := manualTreeFixture(t)
					fresh, err := prepareManualBackup(filepath.Dir(filepath.Dir(control)), etc, func() (ServicePIDs104, error) { return ServicePIDs104{WellBoard: 44}, nil }, check)
					manualUCIMust(t, err)
					if !fresh.RestoreVerified || fresh.ID == id || !refreshMarker(filepath.Join(control, "retired-"+id), id) || keepMissing(closed) {
						t.Fatal("could not rotate closed preparation")
					}
				}
			} else if keepMissing(mark) || keepMissing(closed) != (kind != "conflict") {
				t.Fatal("unexpected marker change")
			}
			if got, e := readManualJournal(key); e != nil || got != j {
				t.Fatal("original journal lost")
			}
		})
	}
}
