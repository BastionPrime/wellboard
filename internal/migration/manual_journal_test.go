package migration

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixtureServicePlan(t *testing.T, keyDir string) ManualServicePlan {
	t.Helper()
	plan, err := captureManualServices(keyDir, func() (ServicePIDs104, error) {
		return ServicePIDs104{Nikki: 43, NikkiSupervisor: 42, WellBoard: 45, NikkiPolicy: strings.Repeat("a", 64), NikkiLAN: "br-lan"}, nil
	}, func() error { return nil })
	manualUCIMust(t, err)
	return plan
}

func TestManualJournal(t *testing.T) {
	for _, scenario := range []string{"round trip and no overwrite", "retry unconfirmed publication", "replaced key", "damaged journal", "journal symlink", "key symlink", "key directory symlink", "public journal", "public key", "public key directory", "invalid pin", "same directories", "nested directories"} {
		t.Run(scenario, func(t *testing.T) {
			parent := t.TempDir()
			manualUCIMust(t, os.Chmod(parent, 0700))
			private := func(name string) string {
				t.Helper()
				path := filepath.Join(parent, name)
				manualUCIMust(t, os.Mkdir(path, 0700))
				return path
			}
			keyDir := private("keys")
			key := filepath.Join(keyDir, "uci.key")
			journal := filepath.Join(keyDir, "journal.wbk")
			manualUCIMust(t, os.WriteFile(key, []byte(strings.Repeat("d", 64)), 0600))
			j := manualJournal{Services: fixtureServicePlan(t, keyDir),
				Root: private("live"), Backup: private("backup"), Slot: private("slot"), Archive: private("archives"),
				Scratch: private("scratch"), Kit: private("kit"), Receipt: private("receipt"),
				ProgramSHA: strings.Repeat("a", 64), ControllerSHA: strings.Repeat("b", 64), Pin: strings.Repeat("c", 64),
			}
			switch scenario {
			case "invalid pin":
				j.Pin = "invalid"
			case "same directories":
				j.Scratch = j.Archive
			case "nested directories":
				j.Scratch = private("archives/nested")
			}
			switch scenario {
			case "invalid pin", "same directories", "nested directories":
				if writeManualJournal(keyDir, j) == nil {
					t.Fatal("accepted invalid journal metadata")
				}
				manualUCINotCreated(t, journal)
				return
			}
			if scenario == "retry unconfirmed publication" {
				fail := func(dir string) error {
					if dir == keyDir {
						return ErrSnapshot
					}
					return sync104(dir)
				}
				for i := 0; i < 2; i++ {
					if err := writeManualJournalWithSync(keyDir, j, fail); !errors.Is(err, ErrSnapshotPublished) {
						t.Fatalf("attempt %d failed to report sync error: %v", i+1, err)
					}
				}
				before, err := os.Lstat(journal)
				manualUCIMust(t, err)
				manualUCIMust(t, writeManualJournal(keyDir, j))
				after, err := os.Lstat(journal)
				manualUCIMust(t, err)
				if !os.SameFile(before, after) {
					t.Fatal("replaced existing journal")
				}
				return
			}
			if writeManualJournal(keyDir, j) != nil {
				t.Fatal("could not write synthetic journal")
			}
			st, err := os.Lstat(journal)
			if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 {
				t.Fatal("expected a regular private journal")
			}
			raw, err := os.ReadFile(journal)
			manualUCIMust(t, err)
			if len(raw) == 0 || bytes.Contains(raw, []byte(j.Root)) || bytes.Contains(raw, []byte(j.Pin)) {
				t.Fatal("empty journal or exposed metadata")
			}
			switch scenario {
			case "round trip and no overwrite":
				check := func() {
					t.Helper()
					if got, err := readManualJournal(keyDir); err != nil || got != j {
						t.Fatal("journal did not round-trip exactly")
					}
				}
				check()
				serviceFile := filepath.Join(keyDir, "services.wbk")
				manualUCIMust(t, os.Rename(serviceFile, serviceFile+".saved"))
				if _, err := readManualJournal(keyDir); err == nil {
					t.Fatal("accepted journal without service plan")
				}
				manualUCIMust(t, os.Rename(serviceFile+".saved", serviceFile))
				wrong := j
				wrong.Services.WellBoard = false
				if writeManualJournal(keyDir, wrong) == nil {
					t.Fatal("changed saved plan")
				}
				changed := j
				changed.Pin = strings.Repeat("e", 64)
				if writeManualJournal(keyDir, changed) == nil {
					t.Fatal("overwrote the existing journal")
				}
				after, err := os.ReadFile(journal)
				if err != nil || !bytes.Equal(raw, after) {
					t.Fatal("existing journal bytes changed")
				}
				now, err := os.Lstat(journal)
				if err != nil || !os.SameFile(st, now) {
					t.Fatal("existing journal inode changed")
				}
				check()
				return
			case "replaced key":
				manualUCIMust(t, os.WriteFile(key, []byte(strings.Repeat("e", 64)), 0600))
			case "damaged journal":
				raw[len(raw)-1] ^= 1
				manualUCIMust(t, os.WriteFile(journal, raw, 0600))
			case "journal symlink", "key symlink":
				path := journal
				if scenario == "key symlink" {
					path = key
				}
				target := filepath.Join(parent, "linked-fixture")
				manualUCIMust(t, os.Rename(path, target))
				manualUCIMust(t, os.Symlink(target, path))
			case "key directory symlink":
				link := filepath.Join(parent, "keys-link")
				manualUCIMust(t, os.Symlink(keyDir, link))
				keyDir = link
			case "public journal":
				manualUCIMust(t, os.Chmod(journal, 0644))
			case "public key":
				manualUCIMust(t, os.Chmod(key, 0644))
			case "public key directory":
				manualUCIMust(t, os.Chmod(keyDir, 0755))
			}
			if _, err := readManualJournal(keyDir); err == nil {
				t.Fatal("accepted unsafe journal input")
			} else if errors.Is(err, errManualJournalOpen) != (scenario == "replaced key" || scenario == "damaged journal") {
				t.Fatalf("wrong rejection stage for %s: %v", scenario, err)
			}
		})
	}
}

func TestManualServiceCapture(t *testing.T) {
	for _, scenario := range []string{"disabled", "policy", "pid changed", "supervisor missing", "guard fails", "different plan", "record type"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			manualUCIMust(t, os.Chmod(dir, 0700))
			manualUCIMust(t, os.WriteFile(filepath.Join(dir, "uci.key"), []byte(strings.Repeat("d", 64)), 0600))
			state := ServicePIDs104{Nikki: 43, NikkiSupervisor: 42, WellBoard: 44, NikkiPolicy: strings.Repeat("b", 64), NikkiLAN: "br-lan"}
			if scenario == "disabled" {
				state = ServicePIDs104{}
			}
			if scenario == "supervisor missing" {
				state.NikkiSupervisor = 0
			}
			reads := 0
			read := func() (ServicePIDs104, error) {
				reads++
				if scenario == "pid changed" && reads == 2 {
					state.Nikki++
				}
				return state, nil
			}
			guard := func() error {
				if scenario == "guard fails" && reads > 0 {
					return ErrSnapshot
				}
				return nil
			}
			plan, err := captureManualServices(dir, read, guard)
			switch scenario {
			case "pid changed", "guard fails", "supervisor missing":
				if err == nil || plan.Recorded {
					t.Fatal("accepted unstable capture")
				}
				manualUCINotCreated(t, filepath.Join(dir, "services.wbk"))
				return
			}
			manualUCIMust(t, err)
			if reads != 2 || !plan.Valid() || plan.Nikki != (state.Nikki > 0) || plan.WellBoard != (state.WellBoard > 0) || plan.NikkiLAN != state.NikkiLAN || plan.NikkiPolicy != state.NikkiPolicy {
				t.Fatal("wrong service plan")
			}
			if scenario == "different plan" {
				state.WellBoard = 0
				if _, err := captureManualServices(dir, read, guard); err == nil {
					t.Fatal("overwrote initial plan")
				}
			}
			if saved, err := savedManualServices(dir); err != nil || saved != plan {
				t.Fatal("saved plan differs")
			}
			if scenario == "record type" {
				manualUCIMust(t, os.Rename(filepath.Join(dir, "services.wbk"), filepath.Join(dir, "journal.wbk")))
				if _, err := readManualJournal(dir); err == nil {
					t.Fatal("plan accepted as rollback journal")
				}
			}
		})
	}
}
