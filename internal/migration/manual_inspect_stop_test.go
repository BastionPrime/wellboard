package migration

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestManualInspectStopDiff(t *testing.T) {
	saved := manualTree{"unchanged": {Size: 1, Digest: "a", Mode: 0600}, "directory": {Mode: os.ModeDir | 0700}}
	for _, name := range []string{legacyManagerLog, "nikki/run/GeoIP.dat", "nikki/run/GeoSite.dat", "nikki/run/cache.db", "nikki/run/config.yaml", "wellboard/state.json", "wellboard/profiles/private-name", "nikki/subscriptions/private-name", "another/private-name"} {
		saved[name] = manualTreeEntry{Size: 3, Digest: "private-digest", Mode: 0600}
	}
	live := maps.Clone(saved)
	for name, entry := range live {
		if entry.Size == 3 {
			entry.Digest = "different-digest"
			live[name] = entry
		}
	}
	delete(live, "wellboard/profiles/private-name")
	live["wellboard/subscriptions/private-name"] = saved[legacyManagerLog]
	live["directory"] = manualTreeEntry{Mode: os.ModeDir | 0755}
	saved["same-dir"] = manualTreeEntry{Mode: os.ModeDir | 0700}
	live["same-dir"] = saved["same-dir"]
	got := manualStopDiff(saved, live)
	want := ManualStopReport{SavedFiles: 10, LiveFiles: 10, SameFiles: 1, SavedDirs: 2, LiveDirs: 2, SameDirs: 1,
		Changed: 9, Missing: 1, Added: 1, ModeChanges: 1, ManagerLog: 1, NikkiCache: 1, GeoIP: 1, GeoSite: 1,
		GeneratedConfig: 1, State: 1, Profiles: 1, Subscriptions: 2, Other: 2, InventoryOnly: true}
	if got != want {
		t.Fatalf("incorrect diff: %+v", got)
	}
	raw, err := json.Marshal(got)
	if err != nil || strings.Contains(string(raw), "private") || strings.Contains(string(raw), "digest") {
		t.Fatal("leaked paths or hashes")
	}
}

func manualInspectStopFixture(t *testing.T) (root, control, id, key string, j manualJournal) {
	t.Helper()
	return manualInspectionFixture(t, false)
}

func manualInspectionFixture(t *testing.T, tracked bool) (root, control, id, key string, j manualJournal) {
	t.Helper()
	home := t.TempDir()
	manualUCIMust(t, os.Chmod(home, 0700))
	control, err := manualWorkspace(home, true)
	manualUCIMust(t, err)
	base := filepath.Dir(control)
	id = strings.Repeat("a", 32)
	key = filepath.Join(base, "wb-keys-"+id)
	root = filepath.Join(base, "live")
	j = manualJournal{
		Root: root, Backup: base + "/backup", Kit: base + "/kit", Candidate: base + "/candidate", TrackShutdown: tracked,
		Archive: base + "/wb-archive-" + id, Receipt: base + "/wb-receipt-" + id,
		ProgramSHA: strings.Repeat("a", 64), ControllerSHA: strings.Repeat("b", 64), Pin: strings.Repeat("c", 64),
	}
	j.Slot, j.Scratch = manualInstallDirs(control, id)
	for _, dir := range []string{root, key, j.Backup, j.Kit, j.Candidate, j.Archive, j.Receipt, j.Slot, j.Scratch} {
		manualUCIMust(t, os.Mkdir(dir, 0700))
	}
	manualUCIMust(t, write104(filepath.Join(key, "uci.key"), []byte(strings.Repeat("d", 64))))
	j.Services = fixtureServicePlan(t, key)
	manualUCIMust(t, write104(filepath.Join(control, "prepared"), []byte(id)))
	for _, name := range []string{"arch", "installed", "receipt.json", "world"} {
		manualUCIMust(t, write104(filepath.Join(j.Receipt, name), []byte("synthetic")))
	}
	for _, name := range []string{"data.wbk", "uci.wbk"} {
		manualUCIMust(t, write104(filepath.Join(j.Archive, name), []byte("synthetic")))
	}
	manualUCIMust(t, writeManualJournal(key, j))
	manualUCIMust(t, publishManualMarker(control, key, "stopping.json", func() error { return nil }))
	return
}

func TestManualInspectStopGuard(t *testing.T) {
	for _, kind := range []string{"valid", "retired", "id", "prepared", "stage", "active", "closed", "installed", "approval", "refresh", "archive", "scratch", "slot", "receipt", "journal", "candidate alias", "locked", "lost guard", "replace prepared", "replace marker", "replace journal", "mutate scratch", "replace archive", "new marker"} {
		t.Run(kind, func(t *testing.T) {
			root, control, id, key, j := manualInspectStopFixture(t)
			marker := filepath.Join(control, "stopping.json")
			prep := filepath.Join(control, "prepared")
			journal := filepath.Join(key, "journal.wbk")
			other := strings.Repeat("b", 32)
			write := func(p string) { manualUCIMust(t, write104(p, []byte("synthetic"))) }
			replace := func(p string) {
				b, e := os.ReadFile(p)
				manualUCIMust(t, e)
				manualUCIMust(t, write104(p+".tmp", b))
				manualUCIMust(t, os.Rename(p+".tmp", p))
			}
			shouldInspect := false
			switch kind {
			case "retired":
				manualUCIMust(t, write104(filepath.Join(control, "retired-"+other), []byte(other)))
				shouldInspect = true
			case "id":
				id = other
			case "prepared":
				manualUCIMust(t, os.WriteFile(prep, []byte(other), 0600))
			case "stage":
				manualUCIMust(t, os.Rename(marker, filepath.Join(control, "checking.json")))
			case "active", "installed":
				write(filepath.Join(control, kind+".json"))
			case "closed":
				write(manualClosedPath(control, key))
			case "approval":
				write(filepath.Join(key, ManualApproval))
			case "refresh":
				write(filepath.Join(control, ".refresh-"+other))
			case "archive":
				manualUCIMust(t, os.Remove(filepath.Join(j.Archive, "uci.wbk")))
			case "scratch":
				write(filepath.Join(j.Scratch, "pending"))
			case "slot":
				write(filepath.Join(j.Slot, "pending"))
			case "receipt":
				manualUCIMust(t, os.Chmod(filepath.Join(j.Receipt, "arch"), 0644))
			case "journal":
				manualUCIMust(t, os.WriteFile(journal, []byte("damaged"), 0600))
			case "candidate alias":
				manualUCIMust(t, os.Remove(j.Candidate))
				manualUCIMust(t, os.Symlink(j.Kit, j.Candidate))
			case "locked":
				lock, err := os.Open(control)
				manualUCIMust(t, err)
				defer lock.Close()
				manualUCIMust(t, unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB))
			default:
				shouldInspect = true
			}
			before, _ := os.Lstat(marker)
			called := false
			check := func() error {
				if called && kind == "lost guard" {
					return ErrSnapshot
				}
				return nil
			}
			err := withManualStopInventory(root, control, id, check, func(got manualJournal, k string, guard func() error) error {
				if called || !shouldInspect || k != key || got != j || guard() != nil {
					t.Fatal("invalid journal entered inspection")
				}
				called = true
				switch kind {
				case "replace prepared":
					replace(prep)
				case "replace marker":
					replace(marker)
				case "replace journal":
					replace(journal)
				case "mutate scratch":
					write(filepath.Join(j.Scratch, "pending"))
				case "replace archive":
					replace(filepath.Join(j.Archive, "data.wbk"))
				case "new marker":
					write(filepath.Join(control, "checking.json"))
				}
				return nil
			})
			if called != shouldInspect || (err == nil) != (kind == "valid" || kind == "retired") {
				t.Fatalf("inspection called=%t err=%v", called, err)
			}
			if kind != "stage" && kind != "replace marker" {
				if after, err := os.Lstat(marker); err != nil || !os.SameFile(before, after) {
					t.Fatal("inspection advanced marker")
				}
			}
		})
	}
}

func TestManualInspectStopData(t *testing.T) {
	etc, _ := manualTreeFixture(t)
	base := t.TempDir()
	manualUCIMust(t, os.Chmod(base, 0700))
	j := manualJournal{Root: base, Archive: base + "/archive", Scratch: base + "/empty"}
	key := base + "/keys"
	for _, path := range []string{j.Archive, j.Scratch, key} {
		manualUCIMust(t, os.Mkdir(path, 0700))
	}
	manualUCIMust(t, os.Rename(etc, base+"/etc"))
	etc = base + "/etc"
	write := func(name, text string) { manualUCIMust(t, os.WriteFile(filepath.Join(etc, name), []byte(text), 0600)) }
	write(legacyManagerLog, "start\n")
	write("nikki/run/GeoIP.dat", "abc")
	write("nikki/run/cache.db", "xyz")
	_, err := runManualUCI(etc, j.Archive, key, true)
	manualUCIMust(t, err)
	_, err = runManualPair(etc, j.Archive, key, true)
	manualUCIMust(t, err)
	before, err := os.Stat(j.Scratch)
	manualUCIMust(t, err)
	verify := func() error { return nil }
	r, err := inspectManualStopData(j, key, verify)
	manualUCIMust(t, err)
	if r.SameFiles != 8 || r.SavedFiles != 8 || r.SameDirs != 7 || r.UCIFiles != 1 || !r.InventoryOnly || r.Changed+r.Missing+r.Added != 0 {
		t.Fatalf("baseline: %+v", r)
	}
	write(legacyManagerLog, "start\nstop\nrestart\n")
	write("nikki/run/GeoIP.dat", "abcd")
	write("nikki/run/cache.db", "zyx")
	r, err = inspectManualStopData(j, key, verify)
	manualUCIMust(t, err)
	if r.SameFiles != 5 || r.Changed != 3 || r.ManagerLog != 1 || r.GeoIP != 1 || r.NikkiCache != 1 || r.Other != 0 || r.ReturnVerified || r.InstallAuthorized {
		t.Fatalf("after restart: %+v", r)
	}
	checkDenied := func(want error, during func() error) {
		t.Helper()
		if r, err := inspectManualStopData(j, key, during); !errors.Is(err, want) || r != (ManualStopReport{}) {
			t.Fatalf("expected refusal %v, got %v", want, err)
		}
	}
	checkDenied(ErrManualTreeChanged, func() error { write("wellboard/state.json", "modified"); return nil })
	checkDenied(ErrManualUCIChanged, func() error { write("config/nikki", "modified"); return nil })
	write("config/nikki", "# excluded fixture\n")
	checkDenied(ErrManualStopIdentity, func() error { return ErrManualStopIdentity })
	data := j.Archive + "/data.wbk"
	b, err := os.ReadFile(data)
	manualUCIMust(t, err)
	b[len(b)-1] ^= 1
	manualUCIMust(t, os.WriteFile(data, b, 0600))
	checkDenied(ErrManualStopArchive, verify)
	after, err := os.Stat(j.Scratch)
	manualUCIMust(t, err)
	files, err := os.ReadDir(j.Scratch)
	if err != nil || len(files) != 0 || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("scratch modified during inventory")
	}
}
