package migration

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	bolt "github.com/metacubex/bbolt"
	"github.com/wellboard/wellboard/internal/store"
	"golang.org/x/sys/unix"
)

func TestManualRuntimeLog(t *testing.T) {
	const auth = `auth: enabled, ubus login as "root" via http://127.0.0.1/ubus`
	const listen = "wellboard dev listening on 127.0.0.1:8090 (state=/etc/wellboard templates=/usr/share/wellboard/templates)"
	const monitor = "monitoring: mihomo API 127.0.0.1:9090 (proxied at /api/mihomo/*), metacubexd at /ui/metacubexd/"
	const record = `nikki: current profile "private-name" recorded as rollback target`
	const stop = "2026/12/29 02:10:17 wellboard dev shutting down\n"
	start := func(stamp string, profile bool) string {
		var s string
		if profile {
			s = stamp + record + "\n"
		}
		return s + stamp + auth + "\n" + stamp + listen + "\n" + stamp + monitor + "\n"
	}
	for _, kind := range []string{"normal", "profile", "bad prefix", "extra", "truncated", "invalid date", "changed version", "later stop", "auth disabled", "different endpoint", "two starts", "unknown", "wrong order"} {
		t.Run(kind, func(t *testing.T) {
			saved := start("2026/12/28 03:15:18 ", kind == "profile")
			next := start("2026/12/29 02:11:35 ", kind == "profile")
			suffix := stop + next
			entry := manualTreeEntry{Mode: 0644, Size: int64(len(saved)), Digest: store.Digest([]byte(saved))}
			switch kind {
			case "bad prefix":
				saved = "x" + saved[1:]
			case "extra":
				suffix += "extra\n"
			case "truncated":
				suffix = strings.TrimSuffix(suffix, "\n")
			case "invalid date":
				suffix = strings.Replace(suffix, "12/29", "02/30", 1)
			case "changed version":
				suffix = strings.Replace(suffix, "dev", "new", 1)
			case "later stop":
				suffix = strings.Replace(suffix, "02:10", "02:12", 1)
			case "auth disabled":
				suffix = strings.Replace(suffix, "enabled", "disabled", 1)
			case "different endpoint":
				suffix = strings.Replace(suffix, "9090", "9999", 1)
			case "two starts":
				suffix += next
			case "unknown":
				suffix = strings.Replace(suffix, monitor, "unexpected", 1)
			case "wrong order":
				suffix = strings.NewReplacer(auth, listen, listen, auth).Replace(suffix)
			}
			var r ManualStopEvidence
			r.inspectRestartLog([]byte(saved+suffix), entry)
			if r.LogSequence != (kind == "normal" || kind == "profile") || r.LogSequence && (!r.LogReplay || !r.LogPrefix || !r.LogMonitor || !r.LogShutdown || !r.LogListen || !r.LogAuth || r.LogProfile != (kind == "profile")) {
				t.Fatalf("bad evidence %+v", r)
			}
			data, err := json.Marshal(ManualStopReport{ManualStopEvidence: &r})
			if err != nil || strings.Contains(string(data), "127.0.") || strings.Contains(string(data), "private-name") || strings.Contains(string(data), "dev") || !strings.Contains(string(data), `"log_sequence":`) {
				t.Fatal("runtime evidence contains sensitive diagnostics")
			}
		})
	}
}

func TestManualRuntimeLogIndependent(t *testing.T) {
	const auth = `auth: enabled, ubus login as "root" via http://127.0.0.1/ubus`
	const disabled = "auth: DISABLED (dev mode or --no-auth) — do not expose this port"
	const listen = "wellboard dev listening on 127.0.0.1:8090 (state=/etc/wellboard templates=/usr/share/wellboard/templates)"
	const monitor = "monitoring: mihomo API 127.0.0.1:9090 (proxied at /api/mihomo/*), metacubexd at /ui/metacubexd/"
	const stop = "2026/12/29 02:10:17 wellboard dev shutting down\n"
	for _, tc := range []struct {
		name   string
		bodies []string
		want   ManualStopEvidence
	}{
		{"same startup", []string{auth, listen, monitor}, ManualStopEvidence{LogAuth: true, LogListen: true, LogMonitor: true, LogSequence: true}},
		{"disabled", []string{disabled, listen, monitor}, ManualStopEvidence{LogAuthDisabled: true, LogListen: true, LogMonitor: true, LocalLogReplay: true}},
		{"disabled wildcard", []string{disabled, strings.Replace(listen, legacyManagerLocal, "0.0.0.0:8090", 1), monitor}, ManualStopEvidence{LogAuthDisabled: true, LogListen: true, LogMonitor: true}},
		{"disabled other port", []string{disabled, strings.Replace(listen, ":8090", ":8091", 1), monitor}, ManualStopEvidence{LogAuthDisabled: true, LogListen: true, LogMonitor: true}},
		{"disabled missing monitor", []string{disabled, listen}, ManualStopEvidence{LogAuthDisabled: true, LogListen: true}},
		{"disabled reordered", []string{listen, disabled, monitor}, ManualStopEvidence{LogAuthDisabled: true, LogListen: true, LogMonitor: true}},
		{"changed ubus", []string{auth + "-other", listen, monitor}, ManualStopEvidence{LogAuthOther: true, LogListen: true, LogMonitor: true, LogUnknown: 1}},
		{"warning", []string{"warning: private-name", listen, monitor}, ManualStopEvidence{LogWarning: true, LogListen: true, LogMonitor: true, LogUnknown: 1}},
		{"unrecognized", []string{"private-name", listen, monitor}, ManualStopEvidence{LogListen: true, LogMonitor: true, LogUnknown: 1}},
		{"legacy", []string{"nikki: private-name", "wellboard other", "monitoring: other"}, ManualStopEvidence{LogNikkiOther: true, LogManagerOther: true, LogMonitorOther: true, LogUnknown: 3}},
		{"duplicate", []string{auth, auth, listen, monitor}, ManualStopEvidence{LogAuth: true, LogListen: true, LogMonitor: true}},
		{"reordered", []string{listen, auth, monitor}, ManualStopEvidence{LogAuth: true, LogListen: true, LogMonitor: true}},
		{"missing auth", []string{listen, monitor}, ManualStopEvidence{LogListen: true, LogMonitor: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := func(stamp string) string { return stamp + strings.Join(tc.bodies, "\n"+stamp) + "\n" }
			saved := start("2026/12/28 03:15:18 ")
			text := saved + stop + start("2026/12/29 02:11:35 ")
			var r ManualStopEvidence
			r.inspectRestartLog([]byte(text), manualTreeEntry{Mode: 0644, Size: int64(len(saved)), Digest: store.Digest([]byte(saved))})
			want := tc.want
			want.LogPrefix, want.LogShutdown, want.LogReplay, want.LogRecords = true, true, true, len(tc.bodies)+1
			want.LogLocalOrder = tc.name == "disabled" || tc.name == "disabled wildcard" || tc.name == "disabled other port"
			want.LogNumeric = want.LogListen
			want.LogDefaultPort = want.LogListen && tc.name != "disabled other port"
			want.LogLocalIP = want.LogListen && tc.name != "disabled wildcard"
			want.LogWildcard = tc.name == "disabled wildcard"
			if r != want {
				t.Fatalf("got %+v, want %+v", r, want)
			}
			data, err := json.Marshal(r)
			if err != nil || strings.Contains(string(data), "127.0.") || strings.Contains(string(data), "private-name") {
				t.Fatal("leaked log material")
			}
		})
	}
}

func TestManualRuntimeLogEndpoint(t *testing.T) {
	const disabled = "auth: DISABLED (dev mode or --no-auth) — do not expose this port"
	const monitor = "monitoring: mihomo API 127.0.0.1:9090 (proxied at /api/mihomo/*), metacubexd at /ui/metacubexd/"
	const stop = "2026/12/29 02:10:17 wellboard dev shutting down\n"
	start := func(stamp, endpoint string) string {
		return stamp + disabled + "\n" + stamp + "wellboard dev listening on " + endpoint + " (state=/etc/wellboard templates=/usr/share/wellboard/templates)\n" + stamp + monitor + "\n"
	}
	for _, tc := range []struct {
		label, endpoint string
		want            ManualStopEvidence
	}{
		{"literal", legacyManagerLocal, ManualStopEvidence{LogNumeric: true, LogLocalIP: true, LogDefaultPort: true, LocalLogReplay: true}},
		{"hostname", "localhost:8090", ManualStopEvidence{LogLocalName: true, LogDefaultPort: true}},
		{"hostname suffix", "localhost.invalid:8090", ManualStopEvidence{LogDefaultPort: true}},
		{"dev flag", legacyManagerLocal + " (dev mode)", ManualStopEvidence{LogNumeric: true, LogLocalIP: true, LogDefaultPort: true, LogDevMode: true, LocalLogReplay: true}},
		{"dev wildcard", "0.0.0.0:8090 (dev mode)", ManualStopEvidence{LogNumeric: true, LogDefaultPort: true, LogDevMode: true, LogWildcard: true}},
		{"dev wrong port", "127.0.0.1:8091 (dev mode)", ManualStopEvidence{LogNumeric: true, LogLocalIP: true, LogDevMode: true}},
		{"dev hostname", "localhost:8090 (dev mode)", ManualStopEvidence{LogLocalName: true, LogDefaultPort: true, LogDevMode: true}},
		{"repeated suffix", legacyManagerLocal + " (dev mode) (dev mode)", ManualStopEvidence{LogNumeric: true, LogLocalIP: true, LogDevMode: true}},
		{"foreign suffix", legacyManagerLocal + " (dev mode) extra", ManualStopEvidence{LogNumeric: true, LogLocalIP: true}},
		{"ipv6", "[::1]:8090", ManualStopEvidence{LogNumeric: true, LogLocalIP: true, LogDefaultPort: true}},
		{"wildcard", ":8090", ManualStopEvidence{LogDefaultPort: true, LogWildcard: true}},
		{"empty", "", ManualStopEvidence{}},
	} {
		t.Run(tc.label, func(t *testing.T) {
			saved := start("2026/12/28 03:15:18 ", tc.endpoint)
			entry := manualTreeEntry{Mode: 0644, Size: int64(len(saved)), Digest: store.Digest([]byte(saved))}
			var r ManualStopEvidence
			r.inspectRestartLog([]byte(saved+stop+start("2026/12/29 02:11:35 ", tc.endpoint)), entry)
			want := tc.want
			want.LogShutdown, want.LogAuthDisabled, want.LogListen, want.LogMonitor = true, true, true, true
			want.LogPrefix, want.LogReplay, want.LogLocalOrder, want.LogRecords = true, true, true, 4
			if r != want {
				t.Fatalf("got %+v, want %+v", r, want)
			}
			if tc.endpoint != legacyManagerLocal {
				var changed ManualStopEvidence
				changed.inspectRestartLog([]byte(saved+stop+start("2026/12/29 02:11:35 ", legacyManagerLocal)), entry)
				if changed.LocalLogReplay || changed.LogReplay || changed.LocalListener {
					t.Fatal("accepted changed address")
				}
			}
		})
	}
}

func TestManualRuntimeFile(t *testing.T) {
	for _, kind := range []string{"valid", "size", "bad digest", "permission", "writable", "symlink", "hardlink", "parent symlink", "limit"} {
		t.Run(kind, func(t *testing.T) {
			etc, _ := manualTreeFixture(t)
			file := filepath.Join(etc, legacyManagerLog)
			data := []byte("synthetic\n")
			manualUCIMust(t, os.WriteFile(file, data, 0600))
			entry := manualTreeEntry{Mode: 0600, Size: int64(len(data)), Digest: store.Digest(data)}
			limit := entry.Size
			switch kind {
			case "size":
				entry.Size--
			case "bad digest":
				entry.Digest = store.Digest(nil)
			case "permission":
				manualUCIMust(t, os.Chmod(file, 0644))
			case "writable":
				manualUCIMust(t, os.Chmod(file, 0664))
				entry.Mode = 0664
			case "symlink":
				manualUCIMust(t, os.Rename(file, file+".old"))
				manualUCIMust(t, os.Symlink(file+".old", file))
			case "hardlink":
				manualUCIMust(t, os.Link(file, file+".other"))
			case "parent symlink":
				parent := filepath.Dir(file)
				manualUCIMust(t, os.Rename(parent, parent+".other"))
				manualUCIMust(t, os.Symlink(parent+".other", parent))
			case "limit":
				limit--
			}
			got, err := stopRuntimeFile(etc, legacyManagerLog, entry, limit)
			if (err == nil) != (kind == "valid") || err == nil && string(got) != string(data) || err != nil && got != nil {
				t.Fatal("unexpected file result")
			}
		})
	}
}

func TestManualRuntimeCache(t *testing.T) {
	for _, kind := range []string{"same", "changed inactive", "direct", "missing", "late drift", "bad digest", "changed fallback"} {
		t.Run(kind, func(t *testing.T) {
			f := makeMenuFixture(t)
			selection := &manualSelection{read: func() ([]nikkiSelector104, string) { return f.entries, "" }}
			manualUCIMust(t, selection.record(f.bind(t), f.entries, f.proof))
			selection.projection = ManualProjection{PreservedChoices: 4, FirstMatch: "tcp_udp"}
			values := maps.Clone(f.proof)
			switch kind {
			case "changed inactive":
				values["Manual"] = "Edge03"
			case "direct":
				values["Menu"] = "DIRECT"
			case "missing":
				delete(values, "Other")
			case "late drift":
				f.entries[1].now = "DIRECT"
			case "changed fallback":
				f.entries[0].automatic = false
			}
			const path = "nikki/run/cache.db"
			manualSelectorFixtureDB(t, filepath.Join(f.root, path), func(tx *bolt.Tx) error {
				bucket, err := tx.CreateBucket([]byte("selected"))
				if err != nil {
					return err
				}
				for k, v := range values {
					if err := bucket.Put([]byte(k), []byte(v)); err != nil {
						return err
					}
				}
				return nil
			})
			tree, err := scanManualTree(f.root)
			manualUCIMust(t, err)
			entry := tree[path]
			if kind == "bad digest" {
				entry.Digest = store.Digest(nil)
			}
			tmp := t.TempDir()
			manualUCIMust(t, os.Chmod(tmp, 0700))
			var r ManualStopEvidence
			err = r.checkCache(f.root, tmp, selection, entry)
			denied := kind == "bad digest" || kind == "late drift" || kind == "changed fallback"
			if (err != nil) != denied || r.ChoicesVerified != (kind == "same") {
				t.Fatalf("wrong cache decision: %+v %v", r, err)
			}
			if kind == "same" && (r.MatchingChoices != 4 || r.SavedChoices != 4 || r.SelectorCount != 4 || r.AutomaticGroups != 1 || r.AutomaticServers != 14 || !r.MenuTCPUDP || r.MenuChoices != 4) {
				t.Fatal("incomplete menu evidence")
			}
			if after, err := scanManualTree(f.root); err != nil || !maps.Equal(tree, after) {
				t.Fatal("live cache modified")
			}
		})
	}
}

func TestManualRuntimeArchive(t *testing.T) {
	etc, _ := manualTreeFixture(t)
	base := t.TempDir()
	manualUCIMust(t, os.Chmod(base, 0700))
	j := manualJournal{Archive: base + "/archives", Scratch: base + "/scratch"}
	key := base + "/key"
	for _, dir := range []string{j.Archive, j.Scratch, key} {
		manualUCIMust(t, os.Mkdir(dir, 0700))
	}
	_, err := runManualUCI(etc, j.Archive, key, true)
	manualUCIMust(t, err)
	_, err = runManualPair(etc, j.Archive, key, true)
	manualUCIMust(t, err)
	lock, err := keepBootOpen(j.Archive, true)
	manualUCIMust(t, err)
	defer lock.Close()
	manualUCIMust(t, unix.Flock(int(lock.Fd()), unix.LOCK_SH|unix.LOCK_NB))
	saved, err := manualStopManifest(j, key)
	manualUCIMust(t, err)
	manualUCIMust(t, stopRestoreProfile(j, key, base+"/restored", saved))
	if err := stopRestoreProfile(j, key, base+"/restored", saved); err == nil {
		t.Fatal("reused a previous destination")
	}
	delete(saved, "wellboard/state.json")
	if err := stopRestoreProfile(j, key, base+"/other", saved); !errors.Is(err, ErrManualStopArchive) {
		t.Fatal("accepted a different manifest")
	}
}
