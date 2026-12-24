package migration

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestPrepareManualBackup(t *testing.T) {
	home := manualWorkspaceTestHome(t, 0750)
	etc, tree := manualTreeFixture(t)
	read := func() (ServicePIDs104, error) { return ServicePIDs104{WellBoard: 44}, nil }
	guard := func() error { return nil }
	files := 0
	for _, entry := range tree {
		if entry.Digest != "" {
			files++
		}
	}
	first, err := prepareManualBackup(home, etc, read, guard)
	if err != nil || !filepath.IsLocal(first.ID) || filepath.Base(first.ID) != first.ID || first.ID == "." ||
		!first.RestoreVerified || first.InstallAuthorized || first.UCIFiles != 1 || first.DataFiles != files {
		t.Fatal("expected a verified backup without installation authorization")
	}
	workspace := filepath.Join(home, "wb-recovery")
	archive := filepath.Join(workspace, "wb-archive-"+first.ID)
	key := filepath.Join(workspace, "wb-keys-"+first.ID)
	paths := []string{archive, key, filepath.Join(archive, "uci.wbk"), filepath.Join(archive, "data.wbk"), filepath.Join(key, "uci.key")}
	var before []os.FileInfo
	for i, path := range paths {
		st, err := os.Lstat(path)
		manualUCIMust(t, err)
		if i < 2 && (!st.IsDir() || st.Mode().Perm() != 0700) || i >= 2 && (!st.Mode().IsRegular() || st.Mode().Perm() != 0600) {
			t.Fatalf("unexpected type or permissions: %s", filepath.Base(path))
		}
		before = append(before, st)
	}
	unchanged := func() {
		t.Helper()
		for i, path := range paths {
			st, err := os.Lstat(path)
			manualUCIMust(t, err)
			if !os.SameFile(before[i], st) || before[i].Mode() != st.Mode() || before[i].Size() != st.Size() || !before[i].ModTime().Equal(st.ModTime()) {
				t.Fatalf("existing backup entry changed: %s", filepath.Base(path))
			}
		}
		st, err := os.Lstat(home)
		manualUCIMust(t, err)
		if st.Mode().Perm() != 0750 {
			t.Fatal("backup changed home permissions")
		}
	}
	for _, prefix := range []string{"wb-slot-", "wb-scratch-"} {
		dir := filepath.Join(workspace, prefix+first.ID)
		if !privateDir(dir) {
			t.Fatal("missing private recovery directory")
		}
		path := filepath.Join(dir, "held")
		manualUCIMust(t, os.WriteFile(path, []byte("held"), 0600))
		if _, err := prepareManualBackup(home, etc, read, guard); err == nil {
			t.Fatal("occupied recovery directory accepted")
		}
		manualUCIMust(t, os.Remove(path))
		unchanged()
	}
	again, err := prepareManualBackup(home, etc, read, guard)
	if err != nil || again != first {
		t.Fatal("retry did not verify the same backup")
	}
	unchanged()
	manualUCIMust(t, os.WriteFile(filepath.Join(etc, "config", "nikki"), []byte("# changed synthetic UCI\n"), 0644))
	if report, err := prepareManualBackup(home, etc, read, guard); err == nil || report.RestoreVerified {
		t.Fatal("retry accepted changed UCI")
	}
	unchanged()
}

func TestPrepareManualBackupRejectsUnsafeState(t *testing.T) {
	failure := errors.New("synthetic guard refusal")
	for _, name := range []string{"active operation", "initial guard refusal", "PID changed"} {
		t.Run(name, func(t *testing.T) {
			home := manualWorkspaceTestHome(t, 0750)
			etc, _ := manualTreeFixture(t)
			active := filepath.Join(home, "wb-recovery", "control", "active.json")
			const marker = "{}\n"
			if name == "active operation" {
				manualUCIMust(t, os.MkdirAll(filepath.Dir(active), 0700))
				manualUCIMust(t, os.WriteFile(active, []byte(marker), 0600))
			}
			reads := 0
			read := func() (ServicePIDs104, error) {
				reads++
				pid := 44
				if name == "PID changed" && reads > 1 {
					pid++
				}
				return ServicePIDs104{WellBoard: pid}, nil
			}
			guard := func() error {
				if name == "initial guard refusal" {
					return failure
				}
				return nil
			}
			if report, err := prepareManualBackup(home, etc, read, guard); err == nil || report.RestoreVerified || report.InstallAuthorized {
				t.Fatal("unsafe backup reported success")
			}
			if name == "initial guard refusal" && reads != 0 {
				t.Fatal("service state read after initial guard refusal")
			}
			if name == "PID changed" && reads < 2 {
				t.Fatal("did not reach the second PID read")
			}
			if name == "active operation" {
				data, err := os.ReadFile(active)
				if err != nil || string(data) != marker {
					t.Fatal("existing active marker changed")
				}
			}
		})
	}
}

func TestManualBackupAfterClosedReturn(t *testing.T) {
	_, control, id, key, _ := manualConfirmFixture(t, "")
	home := filepath.Dir(filepath.Dir(control))
	etc, _ := manualTreeFixture(t)
	read := func() (ServicePIDs104, error) { return ServicePIDs104{WellBoard: 44}, nil }
	guard := func() error { return nil }
	prepared := filepath.Join(control, "prepared")
	manualUCIMust(t, write104(prepared, []byte(id)))
	if _, err := prepareManualBackup(home, etc, read, guard); err == nil {
		t.Fatal("rotated before confirmation")
	}
	manualUCIMust(t, finishManualJournal(control, key))
	before, err := os.Lstat(manualClosedPath(control, key))
	manualUCIMust(t, err)
	fresh, err := prepareManualBackup(home, etc, read, guard)
	if err != nil || fresh.ID == id || !validManualBackupID(fresh.ID) || !fresh.RestoreVerified || fresh.InstallAuthorized {
		t.Fatalf("fresh backup refused after closed return: %v", err)
	}
	if got, err := manualBackupID(control); err != nil || got != fresh.ID {
		t.Fatal("wrong new preparation")
	}
	after, err := os.Lstat(manualClosedPath(control, key))
	manualUCIMust(t, err)
	if !os.SameFile(before, after) || armManualJournal(control, key) == nil {
		t.Fatal("previous operation changed or reusable")
	}
	if next, err := prepareManualBackup(home, etc, read, guard); err != nil || next != fresh {
		t.Fatal("new preparation not reusable")
	}
}

func TestManualBackupKeepClosedEvidence(t *testing.T) {
	_, control, id, key, j := manualConfirmFixture(t, "")
	prepared := filepath.Join(control, "prepared")
	manualUCIMust(t, write104(prepared, []byte(id)))
	manualUCIMust(t, finishManualJournal(control, key))
	lock, err := os.Open(control)
	manualUCIMust(t, err)
	defer lock.Close()
	for _, path := range []string{filepath.Join(control, "active.json"), filepath.Join(control, manualInstalled), filepath.Join(control, "retired-"+id), filepath.Join(j.Scratch, "occupied"), filepath.Join(j.Slot, "occupied")} {
		manualUCIMust(t, write104(path, []byte("occupied")))
		if ok, err := retireClosedPreparation(control, id, lock, func() error { return nil }); err == nil || ok {
			t.Fatal("ignored conflict", filepath.Base(path))
		}
		if got, e := manualBackupID(control); e != nil || got != id {
			t.Fatal("changed preparation")
		}
		manualUCIMust(t, os.Remove(path))
	}
	if ok, err := retireClosedPreparation(control, id, lock, func() error { return ErrSnapshot }); err == nil || ok {
		t.Fatal("ignored guard")
	}
	if got, e := manualBackupID(control); e != nil || got != id {
		t.Fatal("retired preparation after refusal")
	}
	manualUCIMust(t, os.WriteFile(manualClosedPath(control, key), []byte("{}"), 0600))
	if ok, err := retireClosedPreparation(control, id, lock, func() error { return nil }); err == nil || ok {
		t.Fatal("accepted foreign marker")
	}
}

func TestManualBackupLostConfirmation(t *testing.T) {
	home := manualWorkspaceTestHome(t, 0750)
	etc, _ := manualTreeFixture(t)
	read := func() (ServicePIDs104, error) { return ServicePIDs104{WellBoard: 44}, nil }
	marker := filepath.Join(home, manualWorkspaceName, "control", "prepared")
	guard := func() error {
		if _, err := os.Lstat(marker); err == nil {
			return ErrSnapshot
		}
		return nil
	}
	report, err := prepareManualBackup(home, etc, read, guard)
	if !errors.Is(err, ErrManualBackupUnconfirmed) || len(report.ID) != 32 || report.RestoreVerified || report.InstallAuthorized {
		t.Fatal("missed unconfirmed publication")
	}
	retry, err := prepareManualBackup(home, etc, read, func() error { return nil })
	if err != nil || report.ID != retry.ID || !retry.RestoreVerified || retry.InstallAuthorized {
		t.Fatal("could not reverify published backup")
	}
}
