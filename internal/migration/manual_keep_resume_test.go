package migration

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/model"
)

// Model the handoff guard having reverted the startup decision before the
// watcher removed the live links. The operator has enabled the same profile.
func interruptedKeepFixture(t *testing.T) (root, control, key, sha string, input ManualInstallInput) {
	t.Helper()
	return interruptedKeepProfile(t, nil)
}

func interruptedKeepProfile(t *testing.T, prepare func(string, *model.Profile)) (root, control, key, sha string, input ManualInstallInput) {
	t.Helper()
	links := map[string]string{"S99nikki": "../init.d/nikki", "K10nikki": "../init.d/nikki"}
	root, control, id, key, sha := keepReturnWithProfile(t, links, prepare)
	j, err := readManualJournal(key)
	manualUCIMust(t, err)
	input = ManualInstallInput{ID: id, Backup: j.Backup, ProgramSHA: j.ProgramSHA, ControllerSHA: j.ControllerSHA, Kit: j.Kit, Candidate: j.Candidate}
	manualUCIMust(t, write104(filepath.Join(control, "prepared"), []byte(id)))
	manualUCIMust(t, os.Rename(filepath.Join(control, manualInstalled), filepath.Join(control, "active.json")))
	manualUCIMust(t, os.Remove(filepath.Join(key, ManualApproval)))
	manualUCIMust(t, undoManualKeepBoot(filepath.Join(root, "etc"), filepath.Join(key, "keep-boot"), keepBootOK))
	return root, control, key, sha, input
}

func TestInterruptedKeepRequiresSeparateDecision(t *testing.T) {
	root, control, key, sha, input := interruptedKeepFixture(t)
	if _, err := currentManualRecord(control); err != nil {
		t.Fatal(err)
	}
	if err := watchCanRegister(control, key); !errors.Is(err, ErrRollbackExists) {
		t.Fatal("an unrelated watcher could register")
	}
	if w, err := beginManualInstalledReturn(root, control, input.ID, keepBootOK, sha, keepReturnVerifyFixture, sync104); w != nil || err == nil {
		t.Fatal("accepted an unapproved installed return")
	}
	if err := stageManualKeepBoot(filepath.Join(root, "etc"), filepath.Join(key, "keep-boot"), keepBootOK); err == nil {
		t.Fatal("reused a previous boot slot as a new installation")
	}
	manualUCIMust(t, manualKeepBootReady(filepath.Join(root, "etc")))
	manualUCINotCreated(t, filepath.Join(control, manualInstalled))
	manualUCINotCreated(t, filepath.Join(key, ManualApproval))
	if _, _, err := preparedManualPaths(control, strings.Repeat("d", 32)); err == nil {
		t.Fatal("accepted a different backup")
	}
}

func TestResumeKeepAndReturn(t *testing.T) {
	root, control, key, sha, input := interruptedKeepFixture(t)
	active, installed := filepath.Join(control, "active.json"), filepath.Join(control, manualInstalled)
	orig, err := os.Lstat(active)
	manualUCIMust(t, err)
	probes := 0
	probe := func() error {
		probes++
		manualUCINotCreated(t, filepath.Join(key, ManualApproval))
		manualUCIMust(t, manualKeepBootReady(filepath.Join(root, "etc")))
		return nil
	}
	manualUCIMust(t, resumeManualInstall(root, control, input, sha, keepBootOK, probe, false, keepReturnVerifyFixture, func(string) error {
		t.Fatal("a preview tried to sync a write")
		return nil
	}))
	manualUCINotCreated(t, filepath.Join(key, ManualApproval))
	manualUCINotCreated(t, installed)
	manualUCIMust(t, manualKeepBootReady(filepath.Join(root, "etc")))
	manualUCIMust(t, resumeManualInstall(root, control, input, sha, keepBootOK, probe, true, keepReturnVerifyFixture, sync104))
	if probes != 2 {
		t.Fatal("missing or duplicated checks")
	}
	got, err := os.Lstat(installed)
	if err != nil || !os.SameFile(orig, got) {
		t.Fatal("lost marker identity")
	}
	manualUCINotCreated(t, active)
	manualUCIMust(t, checkManualKeepBoot(filepath.Join(root, "etc"), filepath.Join(key, "keep-boot")))
	if err := resumeManualInstall(root, control, input, sha, keepBootOK, probe, true, keepReturnVerifyFixture, sync104); err == nil {
		t.Fatal("installed transaction accepted a second decision")
	}
	proof, err := keepFile(filepath.Join(key, ManualApproval))
	manualUCIMust(t, err)
	defer proof.Close()
	if _, err := manualKeepReturnApproval(proof); err == nil {
		t.Fatal("new decision masqueraded as an original startup approval")
	}
	rec, err := readManualMarker(control, manualInstalled)
	manualUCIMust(t, err)
	j, err := readManualJournal(key)
	manualUCIMust(t, err)
	if _, err := readKeepApproval(proof, rec, j.Pin, strings.Repeat("f", 64), "", false); err == nil {
		t.Fatal("approved different core")
	}
	w, err := beginManualInstalledReturn(root, control, input.ID, keepBootOK, sha, keepReturnVerifyFixture, sync104)
	if err != nil || !w.Armed() {
		t.Fatal("return rejected the new decision", err)
	}
	w, err = beginManualInstalledReturn(root, control, input.ID, keepBootOK, "", keepReturnVerifyFixture, sync104)
	if err != nil || !w.Armed() {
		t.Fatal("lost return after approval moved", err)
	}
	if err := resumeManualInstall(root, control, input, sha, keepBootOK, keepBootOK, true, keepReturnVerifyFixture, sync104); err == nil {
		t.Fatal("reactivated a return in progress")
	}
	manualUCIMust(t, manualKeepBootReady(filepath.Join(root, "etc")))
}

func TestResumeKeepPowerCuts(t *testing.T) {
	for _, cut := range []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10} {
		t.Run(strconv.Itoa(cut), func(t *testing.T) {
			root, control, key, sha, input := interruptedKeepFixture(t)
			calls := 0
			lost := errors.New("simulated interruption")
			err := resumeManualInstall(root, control, input, sha, keepBootOK, keepBootOK, true, keepReturnVerifyFixture, func(dir string) error {
				manualUCIMust(t, sync104(dir))
				calls++
				if calls == cut {
					return lost
				}
				return nil
			})
			if !errors.Is(err, ErrSnapshotPublished) || calls < cut {
				t.Fatal("lost durability reported as success", cut, calls, err)
			}
			approval, err := os.Lstat(filepath.Join(key, ManualApproval))
			manualUCIMust(t, err)
			if cut < 10 {
				manualUCINotCreated(t, filepath.Join(control, manualInstalled))
				if cut < 7 {
					manualUCINotCreated(t, filepath.Join(root, "etc/rc.d/S99wellboard-core"))
				}
				manualUCIMust(t, resumeManualInstall(root, control, input, sha, keepBootOK, keepBootOK, true, keepReturnVerifyFixture, sync104))
			}
			manualUCINotCreated(t, filepath.Join(control, "active.json"))
			got, err := os.Lstat(filepath.Join(key, ManualApproval))
			if err != nil || !os.SameFile(approval, got) {
				t.Fatal("decision replaced during recovery")
			}
			manualUCIMust(t, checkManualKeepBoot(filepath.Join(root, "etc"), filepath.Join(key, "keep-boot")))
			if _, err := readManualMarker(control, manualInstalled); err != nil {
				t.Fatal("lost durable installation", err)
			}
		})
	}
}

func TestResumeKeepRejectsDrift(t *testing.T) {
	for _, mode := range []string{"id", "program", "controller", "candidate", "core", "inventory", "probe", "guard", "pending", "closed", "refresh", "retired", "return", "legacy proof", "foreign link", "no ready", "profile", "config", "new marker", "nikki link"} {
		t.Run(mode, func(t *testing.T) {
			root, control, key, sha, input := interruptedKeepFixture(t)
			etc := filepath.Join(root, "etc")
			active := filepath.Join(control, "active.json")
			approval := filepath.Join(key, ManualApproval)
			errTest := errors.New("lost verification")
			guard, probe, inspect := keepBootOK, keepBootOK, keepReturnVerifyFixture
			switch mode {
			case "id":
				input.ID = strings.Repeat("e", 32)
			case "program":
				input.ProgramSHA = strings.Repeat("e", 64)
			case "controller":
				input.ControllerSHA = strings.Repeat("e", 64)
			case "candidate":
				input.Candidate = input.Backup
			case "core":
				sha = strings.Repeat("d", 64)
			case "inventory":
				inspect = func(manualJournal, string, func(string) error) error { return errTest }
			case "probe":
				probe = func() error { return errTest }
			case "guard":
				guard = func() error { return errTest }
			case "pending":
				manualUCIMust(t, write104(filepath.Join(etc, ManualStartupPending), []byte("pending")))
			case "closed":
				manualUCIMust(t, write104(manualClosedPath(control, key), []byte("closed")))
			case "refresh", "retired":
				prefix := map[string]string{"refresh": ".refresh-", "retired": "retired-"}[mode]
				manualUCIMust(t, write104(filepath.Join(control, prefix+input.ID), []byte(input.ID)))
			case "return":
				manualUCIMust(t, write104(filepath.Join(key, manualKeepReturnReceipt+"foreign"), []byte("return")))
			case "legacy proof":
				manualUCIMust(t, write104(approval, []byte(strings.Repeat("a", 64)+"  original\n"+strings.Repeat("b", 64)+"  expected\n")))
			case "foreign link":
				manualUCIMust(t, os.Symlink("../init.d/wellboard", filepath.Join(etc, "rc.d/S18wellboard")))
			case "no ready":
				manualUCIMust(t, os.Remove(filepath.Join(key, "keep-boot", keepBootReadyName)))
			case "profile":
				probe = func() error { return os.WriteFile(filepath.Join(etc, "wellboard/baseline.json"), []byte("{}"), 0600) }
			case "config":
				probe = func() error {
					return os.WriteFile(filepath.Join(etc, "config/wellboard"), []byte(disabledTrialFixture), 0644)
				}
			case "new marker":
				probe = func() error {
					data, err := os.ReadFile(active)
					manualUCIMust(t, err)
					manualUCIMust(t, write104(active+".new", data))
					return os.Rename(active+".new", active)
				}
			case "nikki link":
				probe = func() error { return os.Remove(filepath.Join(etc, "rc.d/S99nikki")) }
			}
			err := resumeManualInstall(root, control, input, sha, guard, probe, true, inspect, sync104)
			if err == nil || errors.Is(err, ErrSnapshotPublished) {
				t.Fatal("invalid state accepted", err)
			}
			manualUCINotCreated(t, filepath.Join(control, manualInstalled))
			if mode != "legacy proof" {
				manualUCINotCreated(t, approval)
			}
			for _, name := range candidateBootOrder104 {
				if mode != "foreign link" || name != "S18wellboard" {
					manualUCINotCreated(t, filepath.Join(etc, "rc.d", name))
				}
			}
		})
	}
}
