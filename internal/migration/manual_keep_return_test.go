package migration

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
)

func keepReturnFixture(t *testing.T) (root, control, id, key, sha string) {
	return keepReturnWithLinks(t, nil)
}

func keepReturnWithLinks(t *testing.T, links map[string]string) (root, control, id, key, sha string) {
	t.Helper()
	return keepReturnWithProfile(t, links, nil)
}

func keepReturnWithProfile(t *testing.T, links map[string]string, prepare func(string, *model.Profile)) (root, control, id, key, sha string) {
	t.Helper()
	root, control, id, key, j := manualConfirmFixture(t, "")
	j.Candidate = filepath.Join(filepath.Dir(control), "candidate")
	manualUCIMust(t, os.Mkdir(j.Candidate, 0700))
	manualUCIMust(t, os.Remove(filepath.Join(key, "journal.wbk")))
	manualUCIMust(t, writeManualJournal(key, j))
	rec, err := manualRecordIdentity(control, key)
	manualUCIMust(t, err)
	marker, err := json.Marshal(rec)
	manualUCIMust(t, err)
	manualUCIMust(t, os.Remove(filepath.Join(control, "checking.json")))
	manualUCIMust(t, write104(filepath.Join(control, manualInstalled), marker))
	for _, name := range manualMoveOrder() {
		manualUCIMust(t, write104(filepath.Join(j.Slot, manualSlotName(name)), []byte("synthetic")))
	}
	etc := filepath.Join(root, "etc")
	live := filepath.Join(etc, "wellboard")
	source := filepath.Join(root, "candidate-routes")
	for _, dir := range []string{live, source + "/profiles", source + "/sources", etc + "/rc.d", etc + "/config"} {
		manualUCIMust(t, os.MkdirAll(dir, 0700))
	}
	p := model.Profile{ID: "initial", SchemaVersion: 1, Revision: 1, DefaultAction: model.RouteAction{Kind: "DIRECT"}}
	if prepare != nil {
		prepare(source, &p)
	}
	raw, err := json.Marshal(p)
	manualUCIMust(t, err)
	var fields map[string]json.RawMessage
	manualUCIMust(t, json.Unmarshal(raw, &fields))
	object, err := json.Marshal(fields)
	manualUCIMust(t, err)
	manualUCIMust(t, write104(source+"/baseline.json", raw))
	manualUCIMust(t, write104(source+"/network.json", []byte("{}")))
	manualUCIMust(t, write104(source+"/network-site.json", []byte("{}")))
	sha = strings.Repeat("e", 64)
	pins := map[string]string{}
	manualUCIMust(t, RecordTrialSources(source, pins))
	manualUCIMust(t, RecordTrialCore(source, sha))
	ok := func() error { return nil }
	manualUCIMust(t, stageTrialProfile(source, key, j.Pin, ok))
	manualUCIMust(t, exchangeManualTrial(root, key, j.Pin, true, ok))
	vault := store.Vault{Root: live + "/profiles"}
	snap := store.Snapshot{ID: p.ID, Schema: 1, Revision: 1, At: time.Now().UTC(), Reason: "apply", Initiator: "rpcd", Digest: store.Digest(object), Sources: pins}
	manualUCIMust(t, vault.Stage(snap, object, nil, nil))
	manualUCIMust(t, vault.Write(store.Journal{Result: "COMMITTED", History: []store.Snapshot{snap}}))
	cfg := strings.Replace(disabledTrialFixture, "enabled '0'", "enabled '1'", 1)
	manualUCIMust(t, os.WriteFile(etc+"/config/wellboard", []byte(cfg), 0644))
	manualUCIMust(t, os.Chmod(etc+"/config/wellboard", 0644))
	for name, target := range links {
		manualUCIMust(t, os.Symlink(target, filepath.Join(etc, "rc.d", name)))
	}
	manualUCIMust(t, stageManualKeepBoot(etc, filepath.Join(key, "keep-boot"), ok))
	manualUCIMust(t, os.Symlink("../init.d/firewall", filepath.Join(etc, "rc.d/S19firewall")))
	proof := strings.Repeat("1", 64) + "  original\n" + strings.Repeat("2", 64) + "  expected\n"
	manualUCIMust(t, write104(filepath.Join(key, ManualApproval), []byte(proof)))
	return
}

func keepReturnVerifyFixture(j manualJournal, _ string, boot func(string) error) error {
	return boot(j.Root)
}

func TestManualReturnOriginalNikkiLinks(t *testing.T) {
	links := map[string]string{"S99nikki": "../init.d/nikki", "K10nikki": "/etc/init.d/nikki"}
	root, control, id, _, sha := keepReturnWithLinks(t, links)
	prior := map[string]os.FileInfo{}
	for name := range links {
		info, err := os.Lstat(filepath.Join(root, "etc/rc.d", name))
		manualUCIMust(t, err)
		prior[name] = info
	}
	w, err := beginManualInstalledReturn(root, control, id, keepBootOK, sha, keepReturnVerifyFixture, sync104)
	if err != nil || !w.Armed() {
		t.Fatalf("install allowed original Nikki links but return failed: %v", err)
	}
	for name, target := range links {
		path := filepath.Join(root, "etc/rc.d", name)
		info, err := os.Lstat(path)
		manualUCIMust(t, err)
		if got, err := os.Readlink(path); err != nil || got != target || !os.SameFile(info, prior[name]) {
			t.Fatal("changed original link", name)
		}
	}
}

func TestManualReturnRejectsOccupiedFactorySlots(t *testing.T) {
	root, control, id, key, sha := keepReturnFixture(t)
	etc := filepath.Join(root, "etc")
	archive := filepath.Join(filepath.Dir(control), "wb-archive-"+id)
	uci, data := manualFactorySlots(etc, archive)
	for _, path := range []string{uci, data, filepath.Join(etc, ".wb-return-factory"), filepath.Join(etc, ".wb-return-data-factory")} {
		manualUCIMust(t, os.Symlink("missing", path))
		if w, err := beginManualInstalledReturn(root, control, id, keepBootOK, sha, keepReturnVerifyFixture, sync104); w != nil || !errors.Is(err, ErrAPKConfigConflict) {
			t.Fatal("accepted occupied factory path", err)
		}
		if value, err := os.Readlink(path); err != nil || value != "missing" {
			t.Fatal("foreign path changed")
		}
		if _, err := os.Lstat(filepath.Join(key, ManualApproval)); err != nil {
			t.Fatal("approval changed")
		}
		manualUCIMust(t, checkManualKeepBoot(etc, filepath.Join(key, "keep-boot")))
		manualUCIMust(t, os.Remove(path))
	}
}

func TestManualReturnRejectsChangedNikkiLinks(t *testing.T) {
	root, control, id, key, sha := keepReturnWithLinks(t, map[string]string{"S99nikki": "../init.d/nikki"})
	path := filepath.Join(root, "etc/rc.d/S99nikki")
	manualUCIMust(t, os.Remove(path))
	for _, target := range []string{"", "../init.d/other", "/etc/init.d/nikki", "../init.d/nikki"} {
		if target != "" {
			manualUCIMust(t, os.Symlink(target, path))
		}
		if w, err := beginManualInstalledReturn(root, control, id, keepBootOK, sha, keepReturnVerifyFixture, sync104); w != nil || err == nil {
			t.Fatal("accepted missing or replaced link")
		}
		if _, err := os.Lstat(filepath.Join(key, ManualApproval)); err != nil {
			t.Fatal("approval changed")
		}
		if target != "" {
			manualUCIMust(t, os.Remove(path))
		}
	}
}

func TestManualInstalledReturnResume(t *testing.T) {
	for _, cut := range []int{0, 1, 2, 3, 4, 5, 6, 7, 8} {
		t.Run(string(rune('0'+cut)), func(t *testing.T) {
			root, control, id, key, sha := keepReturnFixture(t)
			orig, err := os.Lstat(filepath.Join(control, manualInstalled))
			manualUCIMust(t, err)
			approval, err := os.Lstat(filepath.Join(key, ManualApproval))
			manualUCIMust(t, err)
			ok := func() error { return nil }
			lost := errors.New("sync interrupted")
			calls := 0
			w, err := beginManualInstalledReturn(root, control, id, ok, sha, keepReturnVerifyFixture, func(dir string) error {
				calls++
				if calls == cut {
					return lost
				}
				return sync104(dir)
			})
			if cut != 0 {
				if w != nil || !errors.Is(err, ErrSnapshotPublished) || !errors.Is(err, lost) {
					t.Fatal(w, err)
				}
			} else {
				manualUCIMust(t, err)
			}
			if wrong, err := beginManualInstalledReturn(root, control, id, ok, strings.Repeat("f", 64), keepReturnVerifyFixture, sync104); wrong != nil || err == nil {
				t.Fatal("wrong live SHA accepted", err)
			}
			for i := 0; i < 2; i++ {
				w, err = beginManualInstalledReturn(root, control, id, ok, sha, keepReturnVerifyFixture, sync104)
				manualUCIMust(t, err)
				if !w.Armed() || w.approval != nil {
					t.Fatal("invalid return watcher")
				}
			}
			active := filepath.Join(control, "active.json")
			got, err := os.Lstat(active)
			manualUCIMust(t, err)
			if !os.SameFile(orig, got) {
				t.Fatal("journal marker replaced")
			}
			got, err = os.Lstat(filepath.Join(key, manualKeepReturnReceipt+w.pinned.Journal+"-"+sha))
			manualUCIMust(t, err)
			if !os.SameFile(approval, got) {
				t.Fatal("approval replaced")
			}
			for _, name := range candidateBootOrder104 {
				manualUCINotCreated(t, filepath.Join(root, "etc/rc.d", name))
			}
			if target, err := os.Readlink(filepath.Join(root, "etc/rc.d/S19firewall")); err != nil || target != "../init.d/firewall" {
				t.Fatal("unrelated boot link changed", target, err)
			}
			manualUCIMust(t, os.Rename(active, manualClosedPath(control, key)))
			if w, err := beginManualInstalledReturn(root, control, id, ok, sha, keepReturnVerifyFixture, sync104); w != nil || err == nil {
				t.Fatal("closed return reused", err)
			}
		})
	}
}

func TestManualColdReturnAfterLinkRemoval(t *testing.T) {
	for _, cut := range []int{2, 3, 4, 5, 6, 7, 8} {
		t.Run(string(rune('0'+cut)), func(t *testing.T) {
			root, control, id, key, sha := keepReturnWithLinks(t, map[string]string{"S99nikki": "../init.d/nikki", "K10nikki": "../init.d/nikki"})
			prior, err := os.Lstat(filepath.Join(control, manualInstalled))
			manualUCIMust(t, err)
			lost := errors.New("power cut after sync")
			calls := 0
			w, err := beginManualInstalledReturn(root, control, id, keepBootOK, sha, keepReturnVerifyFixture, func(dir string) error {
				manualUCIMust(t, sync104(dir))
				calls++
				if calls == cut {
					return lost
				}
				return nil
			})
			if w != nil || !errors.Is(err, lost) || !errors.Is(err, ErrSnapshotPublished) {
				t.Fatal(w, err)
			}
			manualUCINotCreated(t, filepath.Join(root, "etc/rc.d/S99wellboard-core"))
			manualUCINotCreated(t, filepath.Join(key, ManualApproval))
			w, err = beginManualInstalledReturn(root, control, id, keepBootOK, "", keepReturnVerifyFixture, sync104)
			if err != nil || !w.Armed() {
				t.Fatalf("no live Core after committed unlink: %v", err)
			}
			active, err := os.Lstat(filepath.Join(control, "active.json"))
			if err != nil || !os.SameFile(prior, active) {
				t.Fatal("marker replaced", err)
			}
			for _, name := range manualKeepReturnOrder {
				manualUCINotCreated(t, filepath.Join(root, "etc/rc.d", name))
			}
			for _, name := range []string{"K10nikki", "S99nikki"} {
				if target, e := os.Readlink(filepath.Join(root, "etc/rc.d", name)); e != nil || target != "../init.d/nikki" {
					t.Fatal(name, e)
				}
			}
		})
	}
}

func TestManualColdReturnRejects(t *testing.T) {
	for _, mode := range []string{"fresh", "receipt only", "missing receipt", "wrong digest", "wrong journal", "foreign link", "changed profile", "disabled while installed", "competing", "idle guard", "tampered approval"} {
		t.Run(mode, func(t *testing.T) {
			root, control, id, key, sha := keepReturnFixture(t)
			if mode != "fresh" {
				cut := 2
				if mode == "receipt only" {
					cut = 1
				}
				calls := 0
				lost := errors.New("power cut")
				_, err := beginManualInstalledReturn(root, control, id, keepBootOK, sha, keepReturnVerifyFixture, func(dir string) error {
					calls++
					if calls == cut {
						return lost
					}
					return sync104(dir)
				})
				if !errors.Is(err, lost) {
					t.Fatal(err)
				}
			}
			rec, err := readManualMarker(control, manualInstalled)
			manualUCIMust(t, err)
			receipt := filepath.Join(key, manualKeepReturnReceipt+rec.Journal+"-"+sha)
			guard := keepBootOK
			switch mode {
			case "missing receipt":
				manualUCIMust(t, os.Remove(receipt))
			case "wrong digest":
				manualUCIMust(t, os.Rename(receipt, strings.TrimSuffix(receipt, sha)+strings.Repeat("d", 64)))
			case "wrong journal":
				manualUCIMust(t, os.Rename(receipt, strings.Replace(receipt, rec.Journal, strings.Repeat("e", 64), 1)))
			case "foreign link":
				manualUCIMust(t, os.Symlink("../init.d/other", filepath.Join(root, "etc/rc.d/S99wellboard-core")))
			case "changed profile":
				manualUCIMust(t, os.WriteFile(filepath.Join(root, "etc/wellboard/profiles/journal.json"), []byte("{}"), 0600))
			case "disabled while installed":
				manualUCIMust(t, os.WriteFile(filepath.Join(root, "etc/config/wellboard"), []byte(disabledTrialFixture), 0644))
			case "competing":
				manualUCIMust(t, write104(filepath.Join(key, ManualApproval), []byte("other")))
			case "idle guard":
				guard = func() error { return ErrSnapshot }
			case "tampered approval":
				manualUCIMust(t, os.WriteFile(receipt, []byte("bad"), 0600))
			}
			if w, err := beginManualInstalledReturn(root, control, id, guard, "", keepReturnVerifyFixture, sync104); w != nil || err == nil {
				t.Fatal("cold return accepted", w, err)
			}
			if got, err := readManualMarker(control, manualInstalled); err != nil || got != rec {
				t.Fatal("changed marker", err)
			}
			if _, err := os.Readlink(filepath.Join(root, "etc/rc.d/S18wellboard")); err != nil {
				t.Fatal("removed startup link", err)
			}
			manualUCINotCreated(t, filepath.Join(control, "active.json"))
		})
	}
}

func TestManualColdReturnAlreadyDisabled(t *testing.T) {
	root, control, id, _, sha := keepReturnFixture(t)
	_, err := beginManualInstalledReturn(root, control, id, keepBootOK, sha, keepReturnVerifyFixture, sync104)
	manualUCIMust(t, err)
	manualUCIMust(t, os.WriteFile(filepath.Join(root, "etc/config/wellboard"), []byte(disabledTrialFixture), 0644))
	if w, err := beginManualInstalledReturn(root, control, id, keepBootOK, sha, keepReturnVerifyFixture, sync104); w != nil || err == nil {
		t.Fatal("live return accepted disabled config")
	}
	w, err := beginManualInstalledReturn(root, control, id, keepBootOK, "", keepReturnVerifyFixture, sync104)
	if err != nil || !w.Armed() {
		t.Fatal("disabled interrupted return refused", err)
	}
}

func TestManualInstalledReturnRefusesBeforeMutation(t *testing.T) {
	for _, mode := range []string{"guard", "guard after inventory", "inventory", "wrong ID", "wrong SHA", "incomplete boot", "replaced boot", "Nikki boot", "foreign active", "approval", "competing receipt", "journal", "profile", "closed"} {
		t.Run(mode, func(t *testing.T) {
			root, control, id, key, sha := keepReturnFixture(t)
			approval := filepath.Join(key, ManualApproval)
			installed := filepath.Join(control, manualInstalled)
			link := filepath.Join(root, "etc/rc.d", manualKeepReturnOrder[0])
			denied := errors.New("rejected")
			checks := 0
			guard := func() error {
				checks++
				if mode == "guard" || mode == "guard after inventory" && checks == 3 {
					return denied
				}
				return nil
			}
			verify := keepReturnVerifyFixture
			switch mode {
			case "inventory":
				verify = func(manualJournal, string, func(string) error) error { return denied }
			case "wrong ID":
				id = strings.Repeat("f", 32)
			case "wrong SHA":
				sha = strings.Repeat("f", 64)
			case "incomplete boot":
				manualUCIMust(t, os.Remove(link))
			case "replaced boot":
				manualUCIMust(t, os.Remove(link))
				manualUCIMust(t, os.Symlink(keepBootTarget(manualKeepReturnOrder[0]), link))
			case "Nikki boot":
				manualUCIMust(t, os.Symlink("../init.d/nikki", filepath.Join(root, "etc/rc.d/S99nikki")))
			case "foreign active":
				manualUCIMust(t, os.Rename(installed, filepath.Join(control, "active.json")))
			case "approval":
				manualUCIMust(t, os.WriteFile(approval, []byte("foreign"), 0600))
			case "competing receipt":
				manualUCIMust(t, write104(filepath.Join(key, manualKeepReturnReceipt+"foreign"), []byte("foreign")))
			case "journal":
				manualUCIMust(t, os.WriteFile(filepath.Join(key, "journal.wbk"), []byte("foreign"), 0600))
			case "profile":
				manualUCIMust(t, os.WriteFile(filepath.Join(root, "etc/wellboard/profiles/journal.json"), []byte("{}"), 0600))
			case "closed":
				manualUCIMust(t, write104(manualClosedPath(control, key), []byte("closed")))
			}
			w, err := beginManualInstalledReturn(root, control, id, guard, sha, verify, sync104)
			if err == nil || w != nil || errors.Is(err, ErrSnapshotPublished) {
				t.Fatal("accepted invalid return", w, err)
			}
			if _, err := os.Lstat(approval); err != nil {
				t.Fatal("approval consumed on rejected return", err)
			}
			for _, name := range candidateBootOrder104 {
				if mode == "incomplete boot" && name == manualKeepReturnOrder[0] {
					continue
				}
				if _, err := os.Readlink(filepath.Join(root, "etc/rc.d", name)); err != nil {
					t.Fatal("boot link changed on rejected return", name, err)
				}
			}
		})
	}
}
