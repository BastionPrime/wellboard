package migration

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Uses the same pinned package inputs as testManualInstallCycle, but creates
// independent roots and recovery workspaces. No system service or APK transaction runs.
func TestManualShutdownCycle(t *testing.T) {
	if os.Getenv("WB_TEST_INDEXED_CYCLE") == "" {
		t.Skip("requires indexed package fixture and recovery build pins")
	}
	if os.Geteuid() != 65534 || !privateDir("/tmp") || !privateDir("/tmp/kit") {
		t.Fatal("not a disposable indexed fixture")
	}
	packages, _, err := manualBuildPins()
	manualUCIMust(t, err)
	manualUCIMust(t, checkManualKit("/tmp/kit", manualKit()))
	candidate := t.TempDir()
	manualUCIMust(t, os.Chmod(candidate, 0700))
	for _, pkg := range packages {
		source := filepath.Join("/new", pkg.filename())
		if pkg.name == "flock" {
			source = "/flock.apk"
		}
		data, err := os.ReadFile(source)
		manualUCIMust(t, err)
		manualUCIMust(t, os.WriteFile(filepath.Join(candidate, pkg.filename()), data, 0600))
	}
	manualUCIMust(t, VerifyManualCandidateKit(candidate))

	for _, tc := range []struct {
		name, suffix string
		valid        bool
	}{
		{"duplicate", legacyLogStop + legacyLogStop, false},
		{"foreign", "2026/12/29 01:02:03 wellboard dev starting up\n", false},
		{"single shutdown", legacyLogStop, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			manualUCIMust(t, os.Chmod(home, 0700))
			control, err := manualWorkspace(home, true)
			manualUCIMust(t, err)
			base := filepath.Dir(control)
			id := strings.Repeat("a", 32)
			archive, key := filepath.Join(base, "wb-archive-"+id), filepath.Join(base, "wb-keys-"+id)
			slot, scratch := manualInstallDirs(control, id)
			root, backup := filepath.Join(home, "live"), filepath.Join(home, "program")
			for _, dir := range []string{archive, key, slot, scratch, root, backup} {
				manualUCIMust(t, os.Mkdir(dir, 0700))
			}
			ok := func() error { return nil }
			psha, csha := manualShutdownCycleProgram(t, backup)
			manualUCIMust(t, returnManualProgram(root, backup, psha, csha, ok))
			fixture, _ := manualTreeFixture(t)
			etc := filepath.Join(root, "etc")
			for _, name := range []string{"config", "nikki", "wellboard"} {
				manualUCIMust(t, os.Rename(filepath.Join(fixture, name), filepath.Join(etc, name)))
			}
			baseline := manualCrashBaseline()
			for name, data := range map[string][]byte{"etc/apk/arch": baseline.arch, "etc/apk/world": baseline.world, "lib/apk/db/installed": baseline.db} {
				path := filepath.Join(root, name)
				manualUCIMust(t, os.MkdirAll(filepath.Dir(path), 0700))
				manualUCIMust(t, os.WriteFile(path, data, 0600))
			}
			nikkiPage := filepath.Join(root, "www/luci-static/resources/view/nikki/app.js")
			manualUCIMust(t, os.MkdirAll(filepath.Dir(nikkiPage), 0755))
			manualUCIMust(t, os.WriteFile(nikkiPage, []byte("// Synthetic Nikki LuCI page.\n"), 0644))
			manualUCIMust(t, os.Chmod(nikkiPage, 0644))
			log := filepath.Join(etc, legacyManagerLog)
			manualUCIMust(t, os.WriteFile(log, []byte(legacyLogStart), 0644))
			manualUCIMust(t, os.Chmod(log, 0644))
			fileBytes := func(path string) []byte {
				t.Helper()
				data, err := os.ReadFile(path)
				manualUCIMust(t, err)
				return data
			}
			_, err = runManualUCI(etc, archive, key, true)
			manualUCIMust(t, err)
			plan := fixtureServicePlan(t, key)
			_, err = runManualPair(etc, archive, key, true)
			manualUCIMust(t, err)
			manualUCIMust(t, os.WriteFile(filepath.Join(control, "prepared"), []byte(id), 0600))
			request := manualBindRequest{root: root, control: control, id: id, backup: backup, slot: slot, scratch: scratch, kit: "/tmp/kit", candidate: candidate, programSHA: psha, controllerSHA: csha, services: plan}
			journal, err := stageManualStop(request, ok)
			manualUCIMust(t, err)
			record, err := stoppingManualRecord(control)
			manualUCIMust(t, err)
			sealed := map[string][]byte{}
			for _, path := range []string{filepath.Join(archive, "data.wbk"), filepath.Join(archive, "uci.wbk"), filepath.Join(key, "journal.wbk")} {
				sealed[path] = fileBytes(path)
			}
			checkSealed := func() {
				t.Helper()
				for path, want := range sealed {
					if !bytes.Equal(fileBytes(path), want) {
						t.Fatalf("changed sealed input: %s", filepath.Base(path))
					}
				}
			}
			var watch ManualStopWatch
			manualUCIMust(t, watch.observeStage(control, id))
			manualUCINotCreated(t, filepath.Join(control, "active.json"))
			f, err := os.OpenFile(log, os.O_APPEND|os.O_WRONLY, 0)
			manualUCIMust(t, err)
			_, err = f.WriteString(tc.suffix)
			manualUCIMust(t, errors.Join(err, f.Close()))
			err = activateManualStop(control, candidate, journal, ok, nil)
			if !tc.valid {
				manualUCINotCreated(t, filepath.Join(key, shutdownFile))
				if !errors.Is(err, ErrManualTreeChanged) {
					t.Fatalf("invalid append: expected tree refusal, got %v", err)
				}
				manualUCINotCreated(t, filepath.Join(control, "active.json"))
				if got, err := stoppingManualRecord(control); err != nil || got != record {
					t.Fatalf("lost stopping marker: %v", err)
				}
				if string(fileBytes(log)) != legacyLogStart+tc.suffix {
					t.Fatal("refusal changed the log")
				}
				checkSealed()
				return
			}
			if err != nil {
				t.Fatalf("activate after one shutdown line: %v", err)
			}
			manualUCINotCreated(t, filepath.Join(control, "stopping.json"))
			if got, err := currentManualRecord(control); err != nil || got != record {
				t.Fatalf("wrong active marker: %v", err)
			}
			manualUCIMust(t, watch.observeStage(control, id))
			wantTree, err := scanManualTree(etc)
			manualUCIMust(t, err)
			wantUCI := fileBytes(filepath.Join(etc, "config/nikki"))
			manualUCIMust(t, parkActiveProgram(control, record, journal, ok))
			manualUCIMust(t, parkActiveSettings(control, record, journal, ok))
			manualUCINotCreated(t, log)
			manualUCIMust(t, verifyParkedSettings(journal, key))
			parked, err := filepath.Glob(filepath.Join(scratch, ".wb-return-*", legacyManagerLog))
			manualUCIMust(t, err)
			if len(parked) != 1 || string(fileBytes(parked[0])) != legacyLogStart+legacyLogStop {
				t.Fatal("parking did not retain the exact stopped log")
			}
			altered := strings.Replace(legacyLogStart+legacyLogStop, "01:02:03", "01:02:04", 1)
			manualUCIMust(t, os.WriteFile(parked[0], []byte(altered), 0644))
			if verifyParkedSettings(journal, key) == nil || string(fileBytes(parked[0])) != altered {
				t.Fatal("accepted or rewrote a substituted shutdown line")
			}
			manualUCIMust(t, os.WriteFile(parked[0], []byte(legacyLogStart+legacyLogStop), 0644))
			checkSealed()

			// Simulate disconnect before the first APK change. The watcher runs
			// the normal recovery path, including settings and program return.
			manualUCIMust(t, watch.restoreIfActive(root, control, id, ok, checkFixtureFirewall, ok))
			manualUCINotCreated(t, filepath.Join(control, "active.json"))
			if got, err := readManualMarker(control, "restored.json"); err != nil || got != record {
				t.Fatalf("wrong restored marker: %v", err)
			}
			checkReturned := func() {
				t.Helper()
				got := fileBytes(log)
				if !bytes.Equal(got, []byte(legacyLogStart+legacyLogStop)) || bytes.Count(got, []byte(legacyLogStop)) != 1 {
					t.Fatal("returned log lost or duplicated the shutdown bytes")
				}
				actual, err := scanManualTree(etc)
				manualUCIMust(t, err)
				if !maps.Equal(actual, wantTree) || !bytes.Equal(fileBytes(filepath.Join(etc, "config/nikki")), wantUCI) {
					t.Fatal("returned settings differ from stopped origin")
				}
				for _, dir := range []string{slot, scratch} {
					entries, err := os.ReadDir(dir)
					manualUCIMust(t, err)
					if len(entries) != 0 {
						t.Fatalf("return left staged files in %s", dir)
					}
				}
				checkSealed()
			}
			checkReturned()
			// Retry the real journal rollback and the pre-start verification.
			manualUCIMust(t, rollbackManualJournal(root, key, ok, checkFixtureFirewall))
			checkReturned()
			if got, err := verifyRestoredManual(root, control, ok); err != nil || got != key {
				t.Fatalf("restored verification: %v", err)
			}
			checkReturned()
			started, observed := 0, 0
			start := func(want ManualServicePlan, guard, verifyOff func() error) error {
				if want != plan || guard() != nil || verifyOff() != nil {
					return ErrSnapshot
				}
				started++
				return nil
			}
			observe := func(want ManualServicePlan, guard func() error) error {
				if want != plan || guard() != nil || started != 1 {
					return ErrSnapshot
				}
				observed++
				return nil
			}
			manualUCIMust(t, watch.resumeToChecking(root, control, id, ok, ok, start, observe))
			manualUCIMust(t, confirmRestoredManual(root, control, id, ok, observe))
			if got, e := readManualMarker(control, filepath.Base(manualClosedPath(control, key))); e != nil || got != record || observed != 2 || started != 1 {
				t.Fatal("wrong completion record or duplicate restart", e)
			}
			checkReturned()
		})
	}
}

func manualShutdownCycleProgram(t *testing.T, backup string) (string, string) {
	t.Helper()
	var program []manualProgramFixtureEntry
	add := func(name string, mode int64) {
		program = append(program, manualProgramFixtureEntry{name: name, mode: mode, kind: tar.TypeReg, data: "synthetic fixture " + name + "\n"})
	}
	for name, mode := range manualProgramFiles {
		if name != manualController {
			add(name, int64(mode))
		}
	}
	for _, dir := range manualProgramDirs {
		program = append(program, manualProgramFixtureEntry{name: dir + "/", mode: 0755, kind: tar.TypeDir})
	}
	for i := 0; i < 6; i++ {
		program = append(program, manualProgramFixtureEntry{name: fmt.Sprintf("www/wellboard/assets%d/", i), mode: 0755, kind: tar.TypeDir})
	}
	for i := 0; i < 18; i++ {
		add(fmt.Sprintf("usr/share/wellboard/templates/fixture%d.yaml", i), 0644)
		name := fmt.Sprintf("www/luci-static/resources/view/wellboard/fixture%d.js", i)
		if i == 0 {
			name = "www/luci-static/resources/view/wellboard/redirect.js"
		}
		add(name, 0644)
	}
	for i := 0; i < 19; i++ {
		add(fmt.Sprintf("www/wellboard/assets%d/fixture%d.html", i%6, i), 0644)
	}
	for _, name := range manualProgramLinks {
		program = append(program, manualProgramFixtureEntry{name: name, mode: 0777, kind: tar.TypeSymlink, link: manualInitTarget})
	}
	controller := []manualProgramFixtureEntry{{name: manualController, mode: 0644, kind: tar.TypeReg, data: "// synthetic controller\n"}}
	return manualProgramArchive(t, filepath.Join(backup, "program.tar"), program), manualProgramArchive(t, filepath.Join(backup, "controller.tar"), controller)
}
