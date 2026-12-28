package migration

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

type manualRefreshCase struct {
	home, etc, base, control, cache, id string
	read                                func() (ServicePIDs104, error)
}

func refreshReady() error { return nil }

func refreshFixture(t *testing.T) manualRefreshCase {
	t.Helper()
	home := manualWorkspaceTestHome(t, 0750)
	etc, _ := manualTreeFixture(t)
	cache := filepath.Join(etc, "nikki/run/cache.db")
	manualUCIMust(t, write104(cache, []byte("old cache")))
	read := func() (ServicePIDs104, error) {
		return ServicePIDs104{Nikki: 43, NikkiSupervisor: 42, NikkiPolicy: strings.Repeat("a", 64), NikkiLAN: "br-lan", WellBoard: 44}, nil
	}
	first, err := prepareManualBackup(home, etc, read, refreshReady)
	if err != nil || !first.RestoreVerified || first.InstallAuthorized || !validManualBackupID(first.ID) {
		t.Fatal("fixture backup failed", err)
	}
	base := filepath.Join(home, manualWorkspaceName)
	manualUCIMust(t, os.WriteFile(cache, []byte("new cache"), 0600))
	return manualRefreshCase{home, etc, base, filepath.Join(base, "control"), cache, first.ID, read}
}

func (c manualRefreshCase) retry(id string, guard func() error) (ManualBackupReport, error) {
	return prepareManualBackupAt(c.home, c.etc, id, c.read, guard)
}

func (c manualRefreshCase) assertOld(t *testing.T) {
	t.Helper()
	if got, e := manualBackupID(c.control); e != nil || got != c.id {
		t.Fatal("old marker lost")
	}
	if items, e := os.ReadDir(c.base); e != nil || len(items) != 5 {
		t.Fatal("unexpected directories")
	}
	if items, e := os.ReadDir(c.control); e != nil || len(items) != 1 {
		t.Fatal("unexpected control evidence")
	}
}

func (c manualRefreshCase) checkRestore(t *testing.T, id, want string) {
	t.Helper()
	parent := t.TempDir()
	manualUCIMust(t, os.Chmod(parent, 0700))
	dest := filepath.Join(parent, "offline")
	report, err := restoreManualPair(filepath.Join(c.base, "wb-archive-"+id), filepath.Join(c.base, "wb-keys-"+id), dest)
	if err != nil || !report.RestoreVerified || report.InstallAuthorized || report.UCIFiles != 1 || report.DataFiles != 6 {
		t.Fatal("offline restore failed", report, err)
	}
	expected, err := scanManualTree(c.etc)
	manualUCIMust(t, err)
	expected["nikki/run/cache.db"] = manualTreeEntry{Mode: 0600, Size: int64(len(want)), Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(want)))}
	if got, e := scanManualTree(dest); e != nil || !maps.Equal(got, expected) || report != manualPairReport(expected, 1) {
		t.Fatal("restored file contents, types or modes differ", e)
	}
	if data, e := os.ReadFile(filepath.Join(dest, "config/nikki")); e != nil || string(data) != "# excluded fixture\n" {
		t.Fatal("restored wrong UCI")
	}
}

func TestManualRefreshRoundTrip(t *testing.T) {
	c := refreshFixture(t)
	prepared := filepath.Join(c.control, "prepared")
	old, err := keepFile(prepared)
	manualUCIMust(t, err)
	defer old.Close()
	if r, e := c.retry("", refreshReady); !errors.Is(e, ErrManualCacheChanged) || r != (ManualBackupReport{}) {
		t.Fatal("implicit refresh on ordinary retry", e)
	}
	c.assertOld(t)
	next, err := c.retry(c.id, refreshReady)
	if err != nil || !next.RestoreVerified || next.InstallAuthorized || !validManualBackupID(next.ID) || next.ID == c.id {
		t.Fatal("refresh failed", err)
	}
	retired := filepath.Join(c.control, "retired-"+c.id)
	if !keepSameFile(old, retired) || !refreshMarker(retired, c.id) || !refreshMarker(prepared, next.ID) {
		t.Fatal("lost original marker or wrong publication")
	}
	if items, e := os.ReadDir(c.control); e != nil || len(items) != 2 {
		t.Fatal("unexpected control entries")
	}
	if items, e := os.ReadDir(c.base); e != nil || len(items) != 9 {
		t.Fatal("unexpected recovery workspace")
	}
	for _, id := range []string{c.id, next.ID} {
		slot, scratch := manualInstallDirs(c.control, id)
		for _, path := range []string{slot, scratch} {
			if files, e := os.ReadDir(path); e != nil || !privateDir(path) || len(files) != 0 {
				t.Fatal("recovery directory occupied")
			}
		}
		if !keepMissing(filepath.Join(c.base, "wb-receipt-"+id)) || !keepMissing(filepath.Join(c.base, "wb-keys-"+id, "journal.wbk")) {
			t.Fatal("refresh armed an operation")
		}
		if r, e := c.retry(id, refreshReady); e == nil || r != (ManualBackupReport{}) {
			t.Fatal("stale or unchanged reservation accepted")
		}
	}
	if again, e := c.retry("", refreshReady); e != nil || again != next {
		t.Fatal("ordinary retry did not verify fresh backup", e)
	}
	c.checkRestore(t, c.id, "old cache")
	c.checkRestore(t, next.ID, "new cache")
	manualUCIMust(t, os.WriteFile(c.cache, []byte("another cache"), 0600))
	if r, e := c.retry(next.ID, refreshReady); e != nil || !r.RestoreVerified || r.InstallAuthorized || !keepSameFile(old, retired) || !refreshMarker(filepath.Join(c.control, "retired-"+next.ID), next.ID) {
		t.Fatal("lost history on a later refresh", e)
	}
}

func TestManualRefreshRejectsConflicts(t *testing.T) {
	c := refreshFixture(t)
	reject := func(id string) {
		t.Helper()
		if r, e := c.retry(id, refreshReady); e == nil || r != (ManualBackupReport{}) {
			t.Fatal("conflict accepted")
		}
	}
	if r, err := RefreshManualBackup("", c.read, refreshReady); err == nil || r != (ManualBackupReport{}) {
		t.Fatal("empty explicit id accepted")
	}
	for _, id := range []string{"../", strings.Repeat("0", 32), strings.Repeat("A", 32)} {
		reject(id)
	}
	lock, err := os.Open(c.control)
	manualUCIMust(t, err)
	manualUCIMust(t, unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB))
	reject(c.id)
	manualUCIMust(t, lock.Close())
	slot, scratch := manualInstallDirs(c.control, c.id)
	key := filepath.Join(c.base, "wb-keys-"+c.id)
	paths := []string{filepath.Join(slot, "busy"), filepath.Join(scratch, "busy"), filepath.Join(key, "journal.wbk"), filepath.Join(key, ManualApproval), filepath.Join(c.base, "wb-receipt-"+c.id), manualClosedPath(c.control, key), filepath.Join(c.etc, ManualStartupPending), filepath.Join(c.etc, "wellboard/.startup-pending")}
	for _, name := range []string{manualInstalled, "active.json", "stopping.json", "restored.json", "starting.json", "resuming.json", "checking.json", "foreign", "retired-" + c.id, "retired-" + strings.Repeat("1", 32), ".refresh-" + c.id} {
		paths = append(paths, filepath.Join(c.control, name))
	}
	for _, path := range paths {
		t.Run(filepath.Base(path), func(t *testing.T) {
			manualUCIMust(t, write104(path, []byte("occupied")))
			reject(c.id)
			if data, e := os.ReadFile(path); e != nil || string(data) != "occupied" {
				t.Fatal("conflicting evidence changed")
			}
			manualUCIMust(t, os.Remove(path))
			c.assertOld(t)
		})
	}
	manualUCIMust(t, os.Chmod(slot, 0755))
	reject(c.id)
	manualUCIMust(t, os.Chmod(slot, 0700))
	service := c.read
	c.read = func() (ServicePIDs104, error) { return ServicePIDs104{WellBoard: 44}, nil }
	reject(c.id)
	c.read = func() (ServicePIDs104, error) { p, _ := service(); p.NikkiLAN = "br-guest"; return p, nil }
	reject(c.id)
	reads := 0
	c.read = func() (ServicePIDs104, error) {
		p, _ := service()
		reads++
		if reads > 1 {
			p.Nikki++
			p.WellBoard++
		}
		return p, nil
	}
	reject(c.id)
	c.read = service
	manualUCIMust(t, os.WriteFile(filepath.Join(c.etc, "wellboard/state.json"), []byte("{}"), 0644))
	if r, err := c.retry(c.id, refreshReady); err != ErrManualTreeChanged || r != (ManualBackupReport{}) {
		t.Fatal("non-cache data drift", err)
	}
	manualUCIMust(t, os.WriteFile(filepath.Join(c.etc, "config/nikki"), []byte("# changed"), 0644))
	if r, err := c.retry(c.id, refreshReady); !errors.Is(err, ErrManualUCIChanged) || r != (ManualBackupReport{}) {
		t.Fatal("UCI drift", err)
	}
	manualUCIMust(t, os.Remove(filepath.Join(key, "services.wbk")))
	reject(c.id)
	c.assertOld(t)
}

func TestManualRefreshLateConflict(t *testing.T) {
	for _, cause := range []string{"cache", "uci", "data", "prepared", "old_pair", "new_pair", "late_receipt", "guard", "new_slot"} {
		t.Run(cause, func(t *testing.T) {
			c := refreshFixture(t)
			injected := false
			guard := func() error {
				stages, err := filepath.Glob(filepath.Join(c.control, ".refresh-*"))
				manualUCIMust(t, err)
				if len(stages) == 0 || injected {
					return nil
				}
				injected = true
				id := strings.TrimPrefix(filepath.Base(stages[0]), ".refresh-")
				if !validManualBackupID(id) || id == c.id || !refreshMarker(filepath.Join(c.control, "prepared"), c.id) {
					t.Fatal("bad staging or premature publication")
				}
				switch cause {
				case "cache":
					return os.WriteFile(c.cache, []byte("new again"), 0600)
				case "uci":
					return os.WriteFile(filepath.Join(c.etc, "config/nikki"), []byte("# late change"), 0644)
				case "data":
					return write104(filepath.Join(c.etc, "wellboard/new"), []byte("changed"))
				case "prepared":
					path := filepath.Join(c.control, "prepared")
					manualUCIMust(t, os.Remove(path))
					return write104(path, []byte(c.id))
				case "old_pair":
					path := filepath.Join(c.base, "wb-archive-"+c.id, "uci.wbk")
					saved, e := os.ReadFile(path)
					manualUCIMust(t, e)
					return os.WriteFile(path, saved, 0600)
				case "new_pair":
					return os.WriteFile(filepath.Join(c.base, "wb-archive-"+id, "data.wbk"), []byte("invalid"), 0600)
				case "late_receipt":
					return write104(filepath.Join(c.base, "wb-receipt-"+c.id), []byte("late receipt"))
				case "new_slot":
					slot, _ := manualInstallDirs(c.control, id)
					return write104(filepath.Join(slot, "foreign"), []byte("occupied"))
				default:
					return ErrSnapshot
				}
			}
			if r, e := c.retry(c.id, guard); e == nil || r != (ManualBackupReport{}) || !injected {
				t.Fatal("late conflict missed or not reached", e)
			}
			if cause == "late_receipt" {
				manualUCIMust(t, os.Remove(filepath.Join(c.base, "wb-receipt-"+c.id)))
			}
			if cause == "new_slot" {
				paths, err := filepath.Glob(filepath.Join(c.base, "wb-slot-*/foreign"))
				if err != nil || len(paths) != 1 {
					t.Fatal("lost foreign file")
				}
				manualUCIMust(t, os.Remove(paths[0]))
				manualUCIMust(t, os.Remove(filepath.Dir(paths[0])))
			}
			c.assertOld(t)
		})
	}
}

func TestManualRefreshLostConfirmation(t *testing.T) {
	c := refreshFixture(t)
	old, err := keepFile(filepath.Join(c.control, "prepared"))
	manualUCIMust(t, err)
	defer old.Close()
	retired := filepath.Join(c.control, "retired-"+c.id)
	report, err := c.retry(c.id, func() error {
		if !keepMissing(retired) {
			return ErrSnapshot
		}
		return nil
	})
	if !errors.Is(err, ErrManualBackupUnconfirmed) || !validManualBackupID(report.ID) || report.ID == c.id || report.ManualPairReport != (ManualPairReport{}) || !keepSameFile(old, retired) {
		t.Fatal("lost post-exchange uncertainty", err)
	}
	if got, e := c.retry("", refreshReady); e != nil || got.ID != report.ID || !got.RestoreVerified || got.InstallAuthorized {
		t.Fatal("failed to confirm published pair", e)
	}
	c.checkRestore(t, c.id, "old cache")
	c.checkRestore(t, report.ID, "new cache")
}
