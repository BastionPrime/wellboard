package migration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
	"golang.org/x/sys/unix"
)

// The packaging test mounts a disposable, unprivileged APK root below /tmp.
func TestManualIndexedSettings(t *testing.T) {
	if os.Getenv("WB_TEST_APK_ROUNDTRIP") != "1" {
		t.Skip("requires isolated package fixture")
	}
	if os.Geteuid() != 65534 || !privateDir("/tmp") || !privateDir("/tmp/scratch") {
		t.Fatal("not in isolated fixture")
	}
	baseline, err := readManualState("/tmp/baseline")
	manualUCIMust(t, err)
	const root = "/tmp/root"
	if _, err := inspectManual(root, "/tmp/kit", manualKit()); err != nil {
		t.Fatal(err)
	}
	stopped := func() error {
		if _, err := os.Lstat("/tmp/test-services-off"); err != nil {
			return ErrSnapshot
		}
		return nil
	}
	for i := 1; i <= 2; i++ {
		if err := returnManualSettings(root, "/root/wb-save", "/root/wb-key", "/tmp/scratch", baseline, stopped); err != nil {
			t.Fatalf("pass %d: %v", i, err)
		}
		report, err := runManualPair(filepath.Join(root, "etc"), "/root/wb-save", "/root/wb-key", false)
		if err != nil || !report.RestoreVerified || report.UCIFiles != 3 || report.InstallAuthorized {
			t.Fatalf("verification %d: %v", i, err)
		}
		t.Logf("pass %d: verified %d UCI, %d data", i, report.UCIFiles, report.DataFiles)
	}
}

func testManualInstallCycle(t *testing.T, backup, psha, csha string) {
	t.Helper()
	if os.Getenv("WB_TEST_INDEXED_CYCLE") == "" {
		t.Skip("requires disposable OpenWrt package fixture")
	}
	if os.Geteuid() != 65534 || !privateDir("/tmp") || !privateDir("/tmp/root") || !privateDir("/tmp/kit") {
		t.Fatal("not a disposable fixture")
	}
	const root = "/tmp/root"
	const etc = "/tmp/root/etc"
	for _, dir := range []string{"/tmp/slot", "/tmp/scratch", "/tmp/saved", "/tmp/control"} {
		manualUCIMust(t, os.Mkdir(dir, 0700))
	}
	stopped := func() error {
		if !privateDir(root) {
			return ErrSnapshot
		}
		return nil
	}
	manualUCIMust(t, returnManualProgram(root, backup, psha, csha, stopped))
	if _, err := inspectManual(root, "/tmp/kit", manualKit()); err != nil {
		t.Fatal(err)
	}
	baseline, err := readManualState(root)
	manualUCIMust(t, err)
	withHolds := os.Getenv("WB_TEST_APK_HOLDS") == "1"
	baseline.hold, err = manualHoldFor(baseline)
	manualUCIMust(t, err)
	if (withHolds && baseline.hold != strings.Join(manualHoldNames(), " ")) || (!withHolds && baseline.hold != "") {
		t.Fatal("unexpected dependency fixture")
	}
	const nikkiPage = root + "/www/luci-static/resources/view/nikki/app.js"
	const factoryPageSHA = "9f0d53432f6f7ca7cc32e2709b429c291a90f92358c7a3c87e585cf7b2665e47"
	const neighborPage = root + "/www/luci-static/resources/view/nikki/wellboard-test-neighbor.js"
	const neighborText = "// Synthetic neighboring LuCI file.\n"
	readLuCIFile := func(path string) []byte {
		t.Helper()
		info, err := os.Lstat(path)
		manualUCIMust(t, err)
		if info.Mode() != 0644 {
			t.Fatalf("%s: expected a regular file with mode 0644, got %v", path, info.Mode())
		}
		data, err := os.ReadFile(path)
		manualUCIMust(t, err)
		return data
	}
	wantPage := readLuCIFile(nikkiPage)
	if got := store.Digest(wantPage); got != factoryPageSHA {
		t.Fatalf("unexpected factory Nikki LuCI page SHA256: %s", got)
	}
	if withHolds {
		wantPage = append(wantPage, "\n// Synthetic Nikki LuCI customization for rollback testing.\n"...)
		manualUCIMust(t, os.WriteFile(nikkiPage, wantPage, 0644))
		manualUCIMust(t, os.Chmod(nikkiPage, 0644))
		manualUCINotCreated(t, neighborPage)
		manualUCIMust(t, os.WriteFile(neighborPage, []byte(neighborText), 0644))
		manualUCIMust(t, os.Chmod(neighborPage, 0644))
	}
	checkNikkiPage := func(phase string) {
		t.Helper()
		if !bytes.Equal(readLuCIFile(nikkiPage), wantPage) {
			t.Fatalf("%s: Nikki LuCI page differs from the original fixture", phase)
		}
	}
	const firstSubscription = etc + "/nikki/subscriptions/first.yaml"
	const secondSubscription = etc + "/nikki/subscriptions/second.yaml"
	firstData, err := os.ReadFile(firstSubscription)
	manualUCIMust(t, err)
	secondData, err := os.ReadFile(secondSubscription)
	manualUCIMust(t, err)
	if len(firstData) == 0 || len(secondData) == 0 || bytes.Equal(firstData, secondData) {
		t.Fatal("expected two distinct subscription fixtures")
	}
	wellboardUCI, err := os.ReadFile(etc + "/config/wellboard")
	manualUCIMust(t, err)
	nikkiUCI, err := os.ReadFile(etc + "/config/nikki")
	manualUCIMust(t, err)
	checkSubscriptions := func() {
		t.Helper()
		for _, fixture := range []struct {
			path string
			want []byte
		}{
			{firstSubscription, firstData},
			{secondSubscription, secondData},
			{etc + "/config/nikki", nikkiUCI},
			{etc + "/config/wellboard", wellboardUCI},
		} {
			got, err := os.ReadFile(fixture.path)
			if err != nil || !bytes.Equal(got, fixture.want) {
				t.Fatalf("subscription did not return byte-for-byte: %s: %v", fixture.path, err)
			}
		}
	}
	const control = "/tmp/wb-recovery/control"
	cycle := os.Getenv("WB_TEST_INDEXED_CYCLE")
	logPath := filepath.Join(etc, legacyManagerLog)
	if cycle == "installed" {
		manualUCIMust(t, write104(logPath, []byte(legacyLogStart)))
	}
	cmd := exec.Command("/helper", "test-manual-backup")
	cmd.Dir = "/tmp"
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LC_ALL=C"}
	rawReport, e := cmd.CombinedOutput()
	var report ManualBackupReport
	if e != nil || !model.StrictJSON(rawReport, &report) || !report.RestoreVerified || report.InstallAuthorized || report.UCIFiles != 3 || report.DataFiles == 0 {
		t.Fatalf("backup failed: %v", e)
	}
	archive, keys, err := preparedManualPaths(control, report.ID)
	manualUCIMust(t, err)
	before := report.ManualPairReport
	plan, err := savedManualServices(keys)
	manualUCIMust(t, err)
	receipt := filepath.Join(filepath.Dir(control), "wb-receipt-"+report.ID)
	t.Log("verified helper backup")
	for _, dir := range []string{"/tmp/slot", "/tmp/scratch"} {
		bad := filepath.Join(dir, "receipt")
		if _, e := captureManualReceipt(root, bad, backup, "/tmp/slot", psha, csha, archive, keys, "/tmp/scratch", "/tmp/kit", stopped); e == nil {
			t.Fatalf("accepted overlap with %s", dir)
		}
		manualUCINotCreated(t, bad)
	}
	request := manualBindRequest{root: root, control: control, id: report.ID, backup: backup, slot: "/tmp/slot", scratch: "/tmp/scratch", kit: "/tmp/kit", programSHA: psha, controllerSHA: csha, services: plan}
	pids := ServicePIDs104{Nikki: 43, NikkiSupervisor: 42, WellBoard: 45, NikkiPolicy: strings.Repeat("a", 64), NikkiLAN: "br-lan"}
	func() {
		const parent = "/tmp/preflight-home"
		manualUCIMust(t, os.Mkdir(parent, 0700))
		manualUCIMust(t, os.Chmod(parent, 0750))

		const kit = parent + "/wb-candidate"
		manualUCIMust(t, os.Mkdir(kit, 0700))

		packages, _, err := manualBuildPins()
		manualUCIMust(t, err)
		for _, pkg := range packages {
			source := filepath.Join("/new", pkg.filename())
			if pkg.name == "flock" {
				source = "/flock.apk"
			}
			info, err := os.Lstat(source)
			if err != nil || !info.Mode().IsRegular() {
				t.Fatal("missing candidate package fixture")
			}
			data, err := os.ReadFile(source)
			manualUCIMust(t, err)
			manualUCIMust(t, os.WriteFile(filepath.Join(kit, pkg.filename()), data, 0600))
		}
		checkUnbound := func() {
			t.Helper()
			for _, path := range []string{receipt, filepath.Join(keys, "journal.wbk"), filepath.Join(control, "active.json")} {
				manualUCINotCreated(t, path)
			}
		}
		input := request
		input.services = ManualServicePlan{}
		read := func() (ServicePIDs104, error) { return pids, nil }
		totalReads := 0
		got, err := preflightManualInstall(input, kit, func() (ServicePIDs104, error) { totalReads++; return read() }, stopped)
		if err != nil || got != request {
			t.Fatalf("live preflight did not return the verified request: %v", err)
		}
		checkUnbound()
		reject := func(req manualBindRequest, read func() (ServicePIDs104, error), guard func() error) {
			t.Helper()
			if _, err := preflightManualInstall(req, kit, read, guard); err == nil {
				t.Fatal("unsafe live preflight accepted")
			}
			checkUnbound()
		}
		if _, err := preflightManualInstall(input, input.kit, read, stopped); err == nil {
			t.Fatal("accepted overlapping kits")
		}
		manualUCIMust(t, os.WriteFile(input.scratch+"/occupied", nil, 0600))
		reject(input, read, stopped)
		manualUCIMust(t, os.Remove(input.scratch+"/occupied"))
		flockPath := filepath.Join(kit, manualFlockPackage.filename())
		heldFlock := filepath.Join("/tmp/saved", "preflight-flock.apk")
		manualUCIMust(t, os.Rename(flockPath, heldFlock))
		reject(input, read, stopped)
		manualUCIMust(t, os.Rename(heldFlock, flockPath))
		badID := input
		badID.id = "0" + input.id[1:]
		if badID.id == input.id {
			badID.id = "1" + input.id[1:]
		}
		reject(badID, read, stopped)
		reads := 0
		reject(input, func() (ServicePIDs104, error) {
			reads++
			state := pids
			if reads == totalReads {
				state.WellBoard++
			}
			return state, nil
		}, stopped)
		if reads < 3 || reads != totalReads {
			t.Fatal("preflight did not reach the final service snapshot")
		}
		path := filepath.Join(etc, "wellboard", "state.json")
		heldState := filepath.Join("/tmp/saved", "preflight-state.json")
		manualUCIMust(t, os.Rename(path, heldState))
		manualUCIMust(t, os.WriteFile(path, []byte("{}\n"), 0600))
		if _, err := preflightManualInstall(input, kit, read, stopped); !errors.Is(err, ErrManualTreeChanged) {
			t.Fatalf("wrong error for changed data: %v", err)
		}
		checkUnbound()
		manualUCIMust(t, os.Remove(path))
		manualUCIMust(t, os.Rename(heldState, path))
		marker := filepath.Join(control, "active.json")
		manualUCIMust(t, os.WriteFile(marker, []byte("{}"), 0600))
		if _, err := preflightManualInstall(input, kit, read, stopped); err == nil {
			t.Fatal("preflight accepted a busy transaction")
		}
		data, err := os.ReadFile(marker)
		if err != nil || string(data) != "{}" {
			t.Fatal("preflight changed the existing active marker")
		}
		manualUCIMust(t, os.Remove(marker))
		checkUnbound()
		t.Log("verified live preflight and refused unsafe inputs")
	}()
	refuse := func(req manualBindRequest, check func() error) {
		t.Helper()
		if _, e := stageManualStop(req, check); e == nil {
			t.Fatal("unsafe rollback binding accepted")
		}
		for _, path := range []string{receipt, filepath.Join(keys, "journal.wbk"), filepath.Join(control, "active.json")} {
			manualUCINotCreated(t, path)
		}
	}
	refuse(request, func() error { return ErrSnapshot })
	badPlan := request
	badPlan.services.WellBoard = !badPlan.services.WellBoard
	refuse(badPlan, stopped)
	wrong := []byte(report.ID)
	wrong[0] = '0'
	if report.ID[0] == '0' {
		wrong[0] = '1'
	}
	for _, prefix := range []string{"wb-keys-", "wb-archive-"} {
		manualUCIMust(t, os.Mkdir(filepath.Join(filepath.Dir(control), prefix+string(wrong)), 0700))
	}
	marker := filepath.Join(control, "prepared")
	manualUCIMust(t, os.WriteFile(marker, wrong, 0600))
	refuse(request, stopped)
	manualUCIMust(t, os.WriteFile(marker, []byte(report.ID), 0600))
	manualUCIMust(t, os.Rename(etc+"/wellboard/state.json", "/tmp/held-state"))
	refuse(request, stopped)
	manualUCIMust(t, os.Rename("/tmp/held-state", etc+"/wellboard/state.json"))
	if os.Getenv("WB_TEST_INDEXED_CYCLE") == "interrupted" {
		journalFile := filepath.Join(keys, "journal.wbk")
		for _, stopAt := range []string{receipt, journalFile} {
			cut := errors.New("synthetic interruption before arm")
			_, err := stageManualStop(request, func() error {
				if _, e := os.Lstat(stopAt); e == nil {
					return cut
				}
				return stopped()
			})
			if !errors.Is(err, cut) {
				t.Fatalf("unexpected preparation interruption: %v", err)
			}
			manualUCINotCreated(t, control+"/active.json")
		}
		existing, e := os.Lstat(journalFile)
		manualUCIMust(t, e)
		changed := false
		_, err := stageManualStop(request, func() error {
			staging, e := filepath.Glob(control + "/.arm-*")
			manualUCIMust(t, e)
			if len(staging) > 0 && !changed {
				changed = true
				manualUCIMust(t, os.Rename(etc+"/config/nikki", "/tmp/late-uci"))
			}
			return stopped()
		})
		if !changed || err == nil {
			t.Fatal("late UCI change not caught")
		}
		manualUCINotCreated(t, control+"/active.json")
		manualUCIMust(t, os.Rename("/tmp/late-uci", etc+"/config/nikki"))
		after, e := os.Lstat(journalFile)
		manualUCIMust(t, e)
		if !os.SameFile(existing, after) {
			t.Fatal("replaced existing journal")
		}
		t.Log("recovered preparation cuts and rejected late change")
	}
	const newKit = "/tmp/preflight-home/wb-candidate"
	var journal manualJournal
	if cycle == "stopping" || cycle == "stopped-both" {
		input := request
		input.services = ManualServicePlan{}
		state := pids
		read := func() (ServicePIDs104, error) { return state, nil }
		readyLost := errors.New("synthetic loss of stop readiness")
		var readyErr error = readyLost
		readyCalls := 0
		ready := func(id string) error {
			if id != report.ID {
				t.Fatalf("ready called with wrong backup ID: %q", id)
			}
			readyCalls++
			return readyErr
		}
		if _, err := stopPreparedManual(input, newKit, nil, read, stopped, ready, func(ServicePIDs104, func() error) error {
			t.Fatal("stop called despite failed readiness")
			return readyLost
		}); err == nil || readyCalls == 0 {
			t.Fatalf("did not reject initial readiness failure: %v", err)
		}
		for _, path := range []string{receipt, filepath.Join(keys, "journal.wbk"), control + "/stopping.json", control + "/active.json"} {
			manualUCINotCreated(t, path)
		}

		readyErr = nil
		if cycle == "stopped-both" {
			for _, path := range []string{receipt, filepath.Join(keys, "journal.wbk")} {
				cut := func(id string) error {
					if _, e := os.Lstat(path); e == nil {
						return readyLost
					}
					return ready(id)
				}
				if _, err := stopPreparedManual(input, newKit, nil, read, stopped, cut, func(ServicePIDs104, func() error) error { t.Fatal("stopped after lost readiness"); return readyLost }); err == nil {
					t.Fatal("expected preparation interruption")
				}
				if _, err := os.Lstat(path); err != nil {
					t.Fatal("did not reach preparation cut")
				}
				manualUCINotCreated(t, control+"/stopping.json")
			}
			t.Log("retried two interrupted preparations")
		}
		stopCalls := 0
		journal, err = stopPreparedManual(input, newKit, nil, read, stopped, ready, func(got ServicePIDs104, guard func() error) error {
			stopCalls++
			if stopCalls != 1 || got != pids || guard == nil {
				t.Fatalf("unexpected stop call %d: service snapshot %+v, guard present: %t", stopCalls, got, guard != nil)
			}
			rec, err := stoppingManualRecord(control)
			if err != nil || rec.KeyDir != keys {
				t.Fatalf("stop started without its stopping marker: %v", err)
			}
			manualUCINotCreated(t, control+"/active.json")
			manualUCIMust(t, guard())
			readyErr = readyLost
			before := readyCalls
			if err := guard(); err == nil || readyCalls == before {
				t.Fatalf("stop guard did not reject lost readiness: %v", err)
			}
			readyErr = nil
			manualUCIMust(t, guard())
			state = ServicePIDs104{}
			before = readyCalls
			manualUCIMust(t, guard())
			if readyCalls == before {
				t.Fatal("stop guard did not recheck readiness after stop")
			}
			return nil
		})
		manualUCIMust(t, err)
		if stopCalls != 1 || journal.Archive != archive || journal.Receipt != receipt || journal.Services != plan {
			t.Fatal("guarded stop did not return the expected rollback journal")
		}
		t.Log("verified guarded stop")
	} else {
		if cycle == "installed" {
			request.candidate = newKit
		}
		journal, err = stageManualStop(request, stopped)
		manualUCIMust(t, err)
	}
	defer func() { manualUCIMust(t, os.RemoveAll("/tmp/preflight-home")) }()
	manualUCINotCreated(t, control+"/active.json")
	if _, err := stoppingManualRecord(control); err != nil {
		t.Fatal(err)
	}
	if err := activateManualStop(control, newKit, journal, func() error { return ErrSnapshot }, nil); err == nil {
		t.Fatal("activated before stop")
	}
	if err := activateManualStop(control, "/tmp/saved", journal, stopped, nil); err == nil {
		t.Fatal("accepted missing packages")
	}
	if cycle == "stopping" || cycle == "stopped-both" {
		manualUCIMust(t, os.Remove(marker))
		if cycle == "stopping" {
			manualUCIMust(t, os.WriteFile(control+"/nikki", nil, 0600))
		} else {
			manualUCINotCreated(t, control+"/nikki")
			manualUCINotCreated(t, control+"/wellboard")
		}
		cache := etc + "/nikki/run/cache.db"
		manualUCIMust(t, os.WriteFile(cache, []byte("new runtime cache"), 0600))
		if err := activateManualStop(control, newKit, journal, stopped, nil); !errors.Is(err, ErrManualTreeChanged) {
			t.Fatalf("unexpected result activating after cache change: %v", err)
		}
		var prior os.FileInfo
		if cycle == "stopping" {
			prior, err = os.Lstat(control + "/nikki")
			manualUCIMust(t, err)
		}
		confirm := func() ([]byte, error) {
			cmd := exec.Command("/helper", "test-manual-confirm")
			cmd.Dir = "/tmp"
			cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LC_ALL=C"}
			return cmd.CombinedOutput()
		}
		manualUCIMust(t, os.Rename(etc+"/config/nikki", "/tmp/held-uci"))
		if _, err := confirm(); err == nil {
			t.Fatal("cancelled over changed UCI")
		}
		manualUCINotCreated(t, control+"/wellboard")
		if _, err := stoppingManualRecord(control); err != nil {
			t.Fatal(err)
		}
		manualUCIMust(t, os.Rename("/tmp/held-uci", etc+"/config/nikki"))
		if cycle == "stopped-both" {
			manualUCINotCreated(t, control+"/nikki")
			out, err := confirm()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 73 || len(out) != 0 {
				t.Fatal("missed interruption after Nikki start during cancellation")
			}
			prior, err = os.Lstat(control + "/nikki")
			manualUCIMust(t, err)
			manualUCINotCreated(t, control+"/wellboard")
			if _, err := readManualMarker(control, "resuming.json"); err != nil {
				t.Fatal("missing cancellation resume marker")
			}
			manualUCINotCreated(t, control+"/stopping.json")
			manualUCINotCreated(t, control+"/active.json")
			manualUCINotCreated(t, manualClosedPath(control, keys))
			subscription := filepath.Join(etc, "nikki", "subscriptions", "first.yaml")
			held := filepath.Join("/tmp/saved", "original-subscription.yaml")
			manualUCIMust(t, os.Rename(subscription, held))
			manualUCIMust(t, os.WriteFile(subscription, []byte("changed synthetic subscription\n"), 0644))
			out, err = confirm()
			if !errors.As(err, &exit) || exit.ExitCode() != 1 || len(out) != 0 {
				t.Fatal("changed subscription did not block cancellation resume")
			}
			manualUCINotCreated(t, control+"/wellboard")
			manualUCINotCreated(t, manualClosedPath(control, keys))
			if _, err := readManualMarker(control, "resuming.json"); err != nil {
				t.Fatal("failed cancellation lost its resume marker")
			}
			manualUCIMust(t, os.Rename(held, subscription))
		}
		out, err := confirm()
		if err != nil || string(out) != "LINK_CONFIRMED\n" {
			t.Fatal("could not confirm resumed services")
		}
		after, err := os.Lstat(control + "/nikki")
		manualUCIMust(t, err)
		if !os.SameFile(prior, after) {
			t.Fatal("restarted active service")
		}
		for _, path := range []string{control + "/wellboard", manualClosedPath(control, keys)} {
			_, err := os.Lstat(path)
			manualUCIMust(t, err)
		}
		manualUCINotCreated(t, control+"/active.json")
		manualUCINotCreated(t, control+"/stopping.json")
		manualUCINotCreated(t, control+"/resuming.json")
		if _, err := confirm(); err == nil {
			t.Fatal("duplicate abort")
		}
		if b, e := os.ReadFile(cache); e != nil || string(b) != "new runtime cache" {
			t.Fatal("cache was overwritten")
		}
		if cycle == "stopped-both" {
			t.Log("resumed both after stop and interrupted restart")
		} else {
			t.Log("recovered interrupted stop; retained Nikki and resumed WellBoard")
		}
		return
	}
	var runningWatch ManualStopWatch
	var stoppedLog os.FileInfo
	var sealedInputs map[string]string
	if cycle == "installed" {
		manualUCIMust(t, runningWatch.observeStage(control, report.ID))
		sealedInputs = make(map[string]string)
		for _, path := range []string{archive + "/data.wbk", archive + "/uci.wbk", keys + "/journal.wbk", receipt + "/receipt.json"} {
			data, e := os.ReadFile(path)
			manualUCIMust(t, e)
			sealedInputs[path] = store.Digest(data)
		}
		f, e := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY|unix.O_NOFOLLOW, 0)
		manualUCIMust(t, e)
		_, e = f.WriteString(legacyLogStop)
		manualUCIMust(t, errors.Join(e, f.Sync(), f.Close()))
		stoppedLog, err = os.Lstat(logPath)
		manualUCIMust(t, err)
	}
	manualUCIMust(t, activateManualStop(control, newKit, journal, stopped, nil))
	if cycle == "installed" {
		manualUCIMust(t, runningWatch.observeStage(control, report.ID))
		proof, e := readShutdown(journal, keys)
		if e != nil || proof.Line != legacyLogStop || proof.Before.Digest != store.Digest([]byte(legacyLogStart)) || proof.After.Digest != store.Digest([]byte(legacyLogStart+legacyLogStop)) {
			t.Fatal("wrong Manager shutdown record", e)
		}
		data, e := os.ReadFile(filepath.Join(keys, shutdownFile))
		manualUCIMust(t, e)
		sealedInputs[filepath.Join(keys, shutdownFile)] = store.Digest(data)
		before.DataBytes += int64(len(legacyLogStop))
	}
	manualUCINotCreated(t, control+"/stopping.json")
	if journal.Archive != archive || journal.Receipt != receipt || journal.Services != plan {
		t.Fatal("wrong rollback binding")
	}
	pin := journal.Pin
	if _, err := stageManualStop(request, stopped); !errors.Is(err, ErrRollbackExists) {
		t.Fatal("active transaction was not rejected", err)
	}
	t.Log("bound verified installation; refused drift and duplicate activation")
	manualUCIMust(t, os.Remove(marker))
	if active, err := activeManualJournal(control); err != nil || active != keys {
		t.Fatal("lost armed backup after prepared removal")
	}
	t.Log("rejected alternate ID; active journal survived prepared removal")
	fixture := func(command, result string, success bool) {
		t.Helper()
		cmd := exec.Command("/helper", command)
		cmd.Dir = "/tmp"
		cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LC_ALL=C"}
		out, e := cmd.CombinedOutput()
		if success {
			if e != nil || string(out) != result+"\n" {
				t.Fatalf("standalone recovery: %v", e)
			}
			t.Log(command, result)
		} else {
			var exit *exec.ExitError
			if !errors.As(e, &exit) || exit.ExitCode() != 1 || len(out) != 0 {
				t.Fatal("wrong standalone refusal")
			}
		}
	}
	recoverFiles := func(success bool) { fixture("test-manual-recover", "FILES_RESTORED", success) }
	verifyFiles := func(success bool) { fixture("test-manual-restored", "RESTORED_VERIFIED", success) }
	journalCheck := func(want string) {
		t.Helper()
		if os.Getenv("WB_TEST_INDEXED_CYCLE") == "" || os.Geteuid() != 65534 || !privateDir("/tmp") || !privateDir(root) || !privateDir(keys) || !privateDir("/tmp/kit") {
			t.Fatal("not a disposable fixture for journal helper")
		}
		before, err := readManualPackageState(root)
		manualUCIMust(t, err)
		var stamps [3]manualKitStamp
		files := []string{"lib/apk/db/installed", "etc/apk/world", "etc/apk/arch"}
		stamp := func(name string) manualKitStamp {
			info, err := os.Lstat(filepath.Join(root, name))
			manualUCIMust(t, err)
			st := info.Sys().(*syscall.Stat_t)
			return manualKitStamp{uint64(st.Dev), uint64(st.Ino), st.Ctim, info.Size()}
		}
		for i, name := range files {
			stamps[i] = stamp(name)
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "/helper", "migrate-manual-journal-check", keys)
		cmd.Dir = "/tmp"
		cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LC_ALL=C"}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, runErr := cmd.Output()
		if ctx.Err() != nil {
			t.Fatal("journal helper timed out")
		}
		if want == "" {
			var exit *exec.ExitError
			if !errors.As(runErr, &exit) || exit.ExitCode() != 1 || len(out) != 0 || stderr.Len() != 0 {
				t.Fatal("invalid recovery inventory did not fail silently with exit 1")
			}
		} else {
			var report struct {
				Phase             string `json:"package_phase"`
				InventoryOnly     *bool  `json:"inventory_only"`
				InstallAuthorized *bool  `json:"install_authorized"`
			}
			if runErr != nil || stderr.Len() != 0 || !model.StrictJSON(out, &report) || report.Phase != want || report.InventoryOnly == nil || !*report.InventoryOnly || report.InstallAuthorized == nil || *report.InstallAuthorized {
				t.Fatalf("journal helper did not return the expected read-only phase %s", want)
			}
		}
		after, err := readManualPackageState(root)
		manualUCIMust(t, err)
		if !bytes.Equal(before.db, after.db) || !bytes.Equal(before.world, after.world) || !bytes.Equal(before.arch, after.arch) {
			t.Fatal("journal helper changed package state")
		}
		for i, name := range files {
			if stamp(name) != stamps[i] {
				t.Fatal("journal helper rewrote package state")
			}
		}
	}
	journalCheck("original")
	manualUCIMust(t, os.Rename(etc+"/config", "/tmp/saved-config"))
	journalCheck("")
	manualUCIMust(t, os.Rename("/tmp/saved-config", etc+"/config"))
	{
		record, err := currentManualRecord(control)
		manualUCIMust(t, err)
		order := manualMoveOrder()
		if len(order) != 12 {
			t.Fatalf("expected 12 program positions, got %d", len(order))
		}
		original := make([]os.FileInfo, len(order))
		for i, name := range order {
			original[i], err = os.Lstat(filepath.Join(root, name))
			manualUCIMust(t, err)
		}
		checkParked := func(count int) {
			t.Helper()
			entries, err := os.ReadDir(journal.Slot)
			manualUCIMust(t, err)
			if len(entries) != count {
				t.Fatalf("slot has %d positions, want %d", len(entries), count)
			}
			for i, name := range order {
				present := filepath.Join(root, name)
				absent := filepath.Join(journal.Slot, manualSlotName(name))
				if i < count {
					present, absent = absent, present
				}
				manualUCINotCreated(t, absent)
				info, err := os.Lstat(present)
				manualUCIMust(t, err)
				if !os.SameFile(original[i], info) {
					t.Fatalf("program position changed inode: %s", present)
				}
			}
		}
		foreign := record
		foreign.KeyDir = filepath.Join(filepath.Dir(control), "wb-keys-"+string(wrong))
		if err := parkActiveProgram(control, foreign, journal, stopped); err == nil {
			t.Fatal("park accepted a foreign active record")
		}
		checkParked(0)
		if cycle == "interrupted" {
			occupied := filepath.Join(journal.Scratch, "occupied")
			manualUCIMust(t, os.WriteFile(occupied, nil, 0600))
			if err := parkActiveProgram(control, record, journal, stopped); err == nil {
				t.Fatal("park accepted nonempty scratch")
			}
			manualUCIMust(t, os.Remove(occupied))
			checkParked(0)
			file := filepath.Join(etc, "config/nikki")
			orig, err := os.ReadFile(file)
			manualUCIMust(t, err)
			manualUCIMust(t, os.WriteFile(file, append(orig, []byte("# modified after activation\n")...), 0600))
			if err := parkActiveProgram(control, record, journal, stopped); !errors.Is(err, ErrManualUCIChanged) {
				t.Fatalf("unexpected result after UCI drift: %v", err)
			}
			manualUCIMust(t, os.WriteFile(file, orig, 0600))
			checkParked(0)
		}
		lost := errors.New("synthetic loss of park guard")
		if err := parkActiveProgram(control, record, journal, func() error { return lost }); err == nil {
			t.Fatal("park accepted a failed guard")
		}
		checkParked(0)
		if cycle == "interrupted" {
			cut := false
			err := parkActiveProgram(control, record, journal, func() error {
				entries, err := os.ReadDir(journal.Slot)
				manualUCIMust(t, err)
				if len(entries) >= 2 {
					cut = true
					return lost
				}
				return stopped()
			})
			if !cut || err == nil {
				t.Fatalf("park did not stop after two positions: %v", err)
			}
			checkParked(2)
		}
		manualUCIMust(t, parkActiveProgram(control, record, journal, stopped))
		checkParked(12)
		if current, err := currentManualRecord(control); err != nil || current != record {
			t.Fatalf("parking changed the active record: %v", err)
		}
		journalCheck("original")
		t.Log("parked program under active watch")
	}
	badStart := filepath.Join(root, manualProgramLinks[1])
	manualUCIMust(t, os.Symlink(manualInitTarget, badStart))
	journalCheck("")
	manualUCIMust(t, os.Remove(badStart))
	settings := []string{etc + "/nikki", etc + "/wellboard", etc + "/config/nikki", etc + "/config/nikki.apk-new", etc + "/config/wellboard"}
	checkSettings := func(parked int) {
		t.Helper()
		for i, path := range settings {
			if i < parked {
				manualUCINotCreated(t, path)
			} else {
				_, err := os.Lstat(path)
				manualUCIMust(t, err)
			}
		}
	}
	checkScratchEmpty := func() {
		t.Helper()
		entries, err := os.ReadDir(journal.Scratch)
		manualUCIMust(t, err)
		if len(entries) != 0 {
			t.Fatalf("scratch is not empty: %v", entries)
		}
	}
	{
		record, err := currentManualRecord(control)
		manualUCIMust(t, err)
		manualUCIMust(t, os.WriteFile(secondSubscription, []byte("changed second subscription\n"), 0644))
		if err := parkActiveSettings(control, record, journal, stopped); err == nil {
			t.Fatal("park accepted a changed subscription")
		}
		checkSettings(0)
		manualUCIMust(t, os.WriteFile(secondSubscription, secondData, 0644))
		lost := errors.New("synthetic loss of settings park guard")
		if err := parkActiveSettings(control, record, journal, func() error { return lost }); err == nil {
			t.Fatal("settings park accepted a failed guard")
		}
		checkSettings(0)
		if cycle == "interrupted" {
			cut := false
			err := parkActiveSettings(control, record, journal, func() error {
				if _, err := os.Lstat(settings[0]); errors.Is(err, os.ErrNotExist) {
					cut = true
					return lost
				} else if err != nil {
					return err
				}
				return stopped()
			})
			if !cut || err == nil {
				t.Fatalf("settings park did not stop after moving Nikki: %v", err)
			}
			checkSettings(1)
			if err := parkActiveSettings(control, record, journal, stopped); err == nil {
				t.Fatal("allowed settings park to resume after partial movement")
			}
			checkSettings(1)
			manualUCIMust(t, returnManualSettings(root, archive, keys, "/tmp/scratch", baseline, stopped))
			checkSettings(0)
			checkSubscriptions()
			checkScratchEmpty()
		}
		manualUCIMust(t, parkActiveSettings(control, record, journal, stopped))
		checkSettings(len(settings))
	}
	installRecord, err := currentManualRecord(control)
	manualUCIMust(t, err)
	{
		refuse := func(reason string, record manualActive, j manualJournal, check func() error) {
			t.Helper()
			if err := installActiveManual(control, record, j, newKit, check, func(base string, args ...string) ([]byte, error) {
				t.Fatalf("%s: reached APK runner before verification: %s %v", reason, base, args)
				return nil, ErrSnapshot
			}); err == nil {
				t.Fatalf("accepted %s before APK mutation", reason)
			}
		}
		wrongDigest := func(digest string) string {
			if len(digest) != 64 {
				t.Fatal("unexpected journal or receipt digest length")
			}
			if digest[0] == '0' {
				return "1" + digest[1:]
			}
			return "0" + digest[1:]
		}
		foreign := installRecord
		foreign.Journal = wrongDigest(foreign.Journal)
		refuse("foreign record digest", foreign, journal, stopped)
		journalCheck("original")
		badJournal := journal
		badJournal.Pin = wrongDigest(badJournal.Pin)
		refuse("foreign receipt pin", installRecord, badJournal, stopped)
		journalCheck("original")
		refuse("lost guard", installRecord, journal, func() error { return ErrSnapshot })
		journalCheck("original")
		matches, err := filepath.Glob(filepath.Join(journal.Scratch, ".wb-return-*", "nikki", "subscriptions", "second.yaml"))
		manualUCIMust(t, err)
		if len(matches) != 1 {
			t.Fatalf("expected one parked second subscription, got %d", len(matches))
		}
		func() {
			f, err := os.OpenFile(matches[0], os.O_RDWR|unix.O_NOFOLLOW, 0)
			manualUCIMust(t, err)
			defer f.Close()
			info, err := f.Stat()
			manualUCIMust(t, err)
			if !info.Mode().IsRegular() || info.Size() != int64(len(secondData)) || info.Size() == 0 {
				t.Fatal("invalid parked subscription fixture")
			}
			original, err := io.ReadAll(f)
			manualUCIMust(t, err)
			if !bytes.Equal(original, secondData) {
				t.Fatal("parked subscription differs from original")
			}
			defer func() {
				_, err := f.WriteAt(original[:1], 0)
				manualUCIMust(t, err)
			}()
			_, err = f.WriteAt([]byte{original[0] ^ 1}, 0)
			manualUCIMust(t, err)
			refuse("tampered parked second subscription", installRecord, journal, stopped)
		}()
		if cycle == "installed" {
			logs, e := filepath.Glob(filepath.Join(journal.Scratch, ".wb-return-*", legacyManagerLog))
			manualUCIMust(t, e)
			if len(logs) != 1 {
				t.Fatal("expected exactly one parked Manager log")
			}
			info, e := os.Lstat(logs[0])
			if e != nil || !os.SameFile(info, stoppedLog) {
				t.Fatal("wrong parked Manager log")
			}
			altered := strings.Replace(legacyLogStart+legacyLogStop, "01:02:03", "01:02:04", 1)
			manualUCIMust(t, os.WriteFile(logs[0], []byte(altered), 0600))
			refuse("substituted shutdown time", installRecord, journal, stopped)
			if data, e := os.ReadFile(logs[0]); e != nil || string(data) != altered {
				t.Fatal("refusal altered the parked log")
			}
			manualUCIMust(t, os.WriteFile(logs[0], []byte(legacyLogStart+legacyLogStop), 0600))
			t.Log("rejected a substituted shutdown line before APK mutation")
		}
		journalCheck("original")
		t.Log("verified active journal before APK mutation")
	}
	conflict := cycle == "conflict"
	if conflict {
		run := func(base string, args ...string) ([]byte, error) {
			options := []string{"--root", base, "--root-tmpfs=no", "--arch", bpiArch104, "--no-network", "--repositories-file", "/dev/null", "--allow-untrusted", "--no-scripts", "--no-commit-hooks", "--no-logfile"}
			cmd := exec.Command("/usr/bin/owapk", append(options, args...)...)
			cmd.Dir = "/tmp"
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Logf("apk: %s", out)
			}
			return out, err
		}
		beforeAPK, err := readManualPackageState(root)
		manualUCIMust(t, err)
		previews := 0
		err = installActiveManual(control, installRecord, journal, newKit, stopped, func(base string, args ...string) ([]byte, error) {
			if previews != 0 || base == root || len(args) < 2 || args[0] != "--simulate" || args[1] != "add" {
				t.Fatalf("expected only projected add simulation before purge, got %s %v", base, args)
			}
			previews++
			args = append(append([]string(nil), args...), "test-only-impossible-dependency")
			out, err := run(base, args...)
			if err == nil {
				t.Fatal("apk accepted the impossible dependency on the projection")
			}
			return out, err
		})
		if !errors.Is(err, ErrAPKSolver) || previews != 1 {
			t.Fatalf("projection conflict: got %v after %d previews, want ErrAPKSolver after one", err, previews)
		}
		afterAPK, err := readManualPackageState(root)
		manualUCIMust(t, err)
		if !bytes.Equal(beforeAPK.db, afterAPK.db) || !bytes.Equal(beforeAPK.world, afterAPK.world) || !bytes.Equal(beforeAPK.arch, afterAPK.arch) {
			t.Fatal("projection conflict changed the live APK state")
		}
		journalCheck("original")
		t.Log("rejected conflict before purge")
	}
	steps := []struct {
		live bool
		verb string
	}{
		{false, "--simulate add"},
		{true, "--simulate del"},
		{true, "del"},
		{true, "--simulate add"},
		{true, "add"},
	}
	cutBefore := cycle == "held-before"
	if withHolds {
		steps = slices.Insert(steps, 1, steps[3], steps[4])
		if cutBefore {
			steps = steps[:3]
		}
	}
	if journal.Hold != baseline.hold {
		t.Fatal("journal does not bind the previewed dependencies")
	}
	forwardCalls := 0
	addFailure := errors.New("synthetic candidate add failure after purge")
	holdFailure := errors.New("synthetic loss of the initial hold response")
	err = installActiveManual(control, installRecord, journal, newKit, stopped, func(base string, args ...string) ([]byte, error) {
		if forwardCalls >= len(steps) || len(args) == 0 {
			t.Fatalf("unexpected forward APK invocation: %s %v", base, args)
		}
		verb := args[0]
		if verb == "--simulate" && len(args) >= 2 {
			verb += " " + args[1]
		}
		want := steps[forwardCalls]
		forwardCalls++
		if (base == root) != want.live || verb != want.verb {
			t.Fatalf("forward APK step %d: got %s %v, want %s (live=%t)", forwardCalls, base, args, want.verb, want.live)
		}
		if conflict && verb == "add" && !manualHoldArgs(args, "add") {
			return nil, addFailure
		}
		if withHolds && verb == "del" {
			journalCheck("held")
			checkNikkiPage("held")
			t.Log("verified pending dependency hold")
		}
		out, err := runManualForwardAPK(root, journal.Kit, newKit, base, args...)
		if err != nil {
			t.Logf("forward apk: %s", out)
		} else if cutBefore && manualHoldArgs(args, "add") {
			return nil, holdFailure
		} else if verb == "del" {
			manualUCINotCreated(t, nikkiPage)
		}
		return out, err
	})
	if conflict && !errors.Is(err, addFailure) || cutBefore && !errors.Is(err, holdFailure) || errors.Is(err, ErrAPKInventory) {
		t.Fatalf("unexpected post-failure phase: %v", err)
	}
	if (conflict || cutBefore) != (err != nil) || forwardCalls != len(steps) {
		t.Fatalf("unexpected forward transition after %d steps: %v", forwardCalls, err)
	}
	cur, err := readManualPackageState(root)
	manualUCIMust(t, err)
	for _, pkg := range []string{"wellboard", "wellboard-core", "luci-app-wellboard", "flock"} {
		if bytes.Contains(cur.db, []byte("P:"+pkg+"\n")) == (conflict || cutBefore) {
			t.Fatalf("wrong candidate state: %s", pkg)
		}
	}
	var baselineJSON []byte
	phase := "candidate"
	if conflict {
		phase = "removed"
	} else if cutBefore {
		phase = "held"
	}
	journalCheck(phase)
	if cutBefore {
		checkNikkiPage(phase)
		t.Log("lost response after initial dependency hold")
	} else {
		manualUCINotCreated(t, nikkiPage)
	}
	if cycle == "installed" {
		dbPath := filepath.Join(root, "lib/apk/db/installed")
		dbBefore, err := os.Lstat(dbPath)
		manualUCIMust(t, err)
		dbChanged := dbBefore.Sys().(*syscall.Stat_t).Ctim
		verify := func(t *testing.T, wantOK bool) {
			t.Helper()
			err := verifyManualCandidateFiles(root, newKit)
			dbAfter, statErr := os.Lstat(dbPath)
			manualUCIMust(t, statErr)
			state, readErr := readManualPackageState(root)
			manualUCIMust(t, readErr)
			if !os.SameFile(dbBefore, dbAfter) || dbChanged != dbAfter.Sys().(*syscall.Stat_t).Ctim ||
				!bytes.Equal(cur.db, state.db) || !bytes.Equal(cur.world, state.world) || !bytes.Equal(cur.arch, state.arch) {
				t.Fatal("candidate verification rewrote APK state")
			}
			if (err == nil) != wantOK {
				t.Fatalf("candidate verification: want success=%t, got %v", wantOK, err)
			}
		}
		verify(t, true)
		for _, name := range []string{"etc/config/wellboard", "usr/bin/util-linux-flock", "usr/libexec/wellboard/profile"} {
			if !t.Run(name, func(t *testing.T) {
				f, err := os.OpenFile(filepath.Join(root, name), os.O_RDWR|unix.O_NOFOLLOW, 0)
				manualUCIMust(t, err)
				defer f.Close()
				info, err := f.Stat()
				manualUCIMust(t, err)
				if !info.Mode().IsRegular() || info.Size() == 0 {
					t.Fatal("missing nonempty candidate file")
				}
				var original [1]byte
				_, err = f.ReadAt(original[:], 0)
				manualUCIMust(t, err)
				defer func() {
					_, err := f.WriteAt(original[:], 0)
					manualUCIMust(t, err)
				}()
				_, err = f.WriteAt([]byte{original[0] ^ 1}, 0)
				manualUCIMust(t, err)
				changed, err := f.Stat()
				manualUCIMust(t, err)
				if changed.Size() != info.Size() || changed.Mode() != info.Mode() {
					t.Fatal("candidate byte change altered size or mode")
				}
				verify(t, false)
			}) {
				t.FailNow()
			}
			verify(t, true)
		}
		for _, name := range []string{"usr/bin/flock", "bin/busybox"} {
			if !t.Run("missing "+name, func(t *testing.T) {
				path := filepath.Join(root, name)
				held := filepath.Join("/tmp/saved", "held-"+filepath.Base(name))
				manualUCINotCreated(t, held)
				manualUCIMust(t, os.Rename(path, held))
				defer func() { manualUCIMust(t, os.Rename(held, path)) }()
				if name == "usr/bin/flock" {
					manualUCIMust(t, os.Symlink("util-linux-flock", path))
				}
				verify(t, false)
			}) {
				t.FailNow()
			}
			verify(t, true)
		}
		if !t.Run("replaced wellboard symlink", func(t *testing.T) {
			link := filepath.Join(root, "usr/bin/wellboard")
			original, err := os.Readlink(link)
			manualUCIMust(t, err)
			const replacement = "wellboard-tampered-fixture"
			if original == replacement {
				t.Fatal("unexpected original link target")
			}
			held := filepath.Join("/tmp/saved", "candidate-wellboard-link")
			manualUCINotCreated(t, held)
			manualUCIMust(t, os.Rename(link, held))
			defer func() { manualUCIMust(t, os.Rename(held, link)) }()
			manualUCIMust(t, os.Symlink(replacement, link))
			verify(t, false)
		}) {
			t.FailNow()
		}
		verify(t, true)
		if !t.Run("foreign nikki apk-new", func(t *testing.T) {
			path := filepath.Join(etc, "config", "nikki.apk-new")
			manualUCINotCreated(t, path)
			f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			manualUCIMust(t, err)
			defer func() { manualUCIMust(t, os.Remove(path)) }()
			_, writeErr := f.WriteString("foreign candidate fixture\n")
			manualUCIMust(t, errors.Join(writeErr, f.Close()))
			verify(t, false)
		}) {
			t.FailNow()
		}
		verify(t, true)
		t.Log("verified candidate files and refused tampering")
		trial := filepath.Join("/tmp/saved", "candidate-routes")
		for _, dir := range []string{trial, trial + "/profiles", trial + "/sources"} {
			manualUCIMust(t, os.Mkdir(dir, 0700))
		}
		profile := model.Profile{ID: "initial", SchemaVersion: 1, Revision: 1, DefaultAction: model.RouteAction{Kind: "DIRECT"}}
		baselineJSON, err = json.Marshal(profile)
		manualUCIMust(t, err)
		manualUCIMust(t, write104(trial+"/baseline.json", baselineJSON))
		for _, name := range []string{"network.json", "network-site.json", "profiles/example", "sources/fixture"} {
			manualUCIMust(t, write104(filepath.Join(trial, name), []byte(name)))
		}
		manualUCIMust(t, RecordTrialSources(trial, map[string]string{}))
		manualUCIMust(t, RecordTrialCore(trial, store.Digest(baselineJSON)))
		manualUCIMust(t, stageTrialProfile(trial, keys, journal.Pin, stopped))
		manualUCIMust(t, exchangeManualTrial(root, keys, journal.Pin, true, stopped))
		verify(t, true)
		journalCheck("candidate")
		if raw, e := os.ReadFile(etc + "/wellboard/baseline.json"); e != nil || !bytes.Equal(raw, baselineJSON) {
			t.Fatal("trial not published")
		}
		var fields map[string]json.RawMessage
		manualUCIMust(t, json.Unmarshal(baselineJSON, &fields))
		object, err := json.Marshal(fields)
		manualUCIMust(t, err)
		v := store.Vault{Root: etc + "/wellboard/profiles"}
		snap := store.Snapshot{ID: profile.ID, Schema: 1, Revision: 1, At: time.Now().UTC(), Reason: "apply", Initiator: "rpcd", Digest: store.Digest(object), Sources: map[string]string{}}
		manualUCIMust(t, v.Stage(snap, object, nil, nil))
		manualUCIMust(t, v.Write(store.Journal{Result: "COMMITTED", History: []store.Snapshot{snap}}))
		activeCfg := strings.Replace(disabledTrialFixture, "enabled '0'", "enabled '1'", 1)
		manualUCIMust(t, os.WriteFile(etc+"/config/wellboard", []byte(activeCfg), 0644))
		if journal.Candidate != newKit {
			t.Fatal("lost candidate path")
		}
		manualUCIMust(t, runningWatch.verifyRunningTrial(root, control, report.ID, nil))
		var late ManualStopWatch
		if _, err := late.watchStage(root, control, report.ID); err != nil {
			t.Fatal(err)
		}
		if late.observeStage(control, report.ID) == nil || late.verifyRunningTrial(root, control, report.ID, nil) == nil {
			t.Fatal("late observer authorized")
		}
		foreign := runningWatch
		foreign.pinned.Journal = strings.Repeat("0", 64)
		if foreign.verifyRunningTrial(root, control, report.ID, nil) == nil {
			t.Fatal("foreign journal authorized")
		}
		manualUCIMust(t, write104(etc+"/wellboard/foreign", []byte("foreign")))
		if runningWatch.verifyRunningTrial(root, control, report.ID, nil) == nil {
			t.Fatal("foreign profile authorized")
		}
		manualUCIMust(t, os.Remove(etc+"/wellboard/foreign"))
		manualUCIMust(t, os.WriteFile(etc+"/config/wellboard", []byte(disabledTrialFixture), 0644))
		if runningWatch.verifyRunningTrial(root, control, report.ID, nil) == nil {
			t.Fatal("disabled trial authorized")
		}
		var stoppedSHA string
		manualUCIMust(t, runningWatch.checkTrialFiles(root, control, report.ID, &stoppedSHA, committedClient104))
		if stoppedSHA != store.Digest(baselineJSON) || foreign.checkTrialFiles(root, control, report.ID, nil, committedClient104) == nil || late.checkTrialFiles(root, control, report.ID, nil, committedClient104) == nil {
			t.Fatal("wrong interrupted trial identity")
		}
		t.Log("verified disabled state for interrupted stop")
		t.Log("verified original watcher ownership and refused late, foreign and disabled trials")
		if got, e := manualReturnState(etc + "/config/wellboard"); e != nil || got.Digest != committedClient104 {
			t.Fatal("wrong trial UCI fixture")
		}
		t.Log("published trial before disconnect")
	}
	t.Log("verified forward package transition")
	cutAfter := map[string]int{"interrupted": 1, "held-return": 2, "released": 3}[cycle]
	failure := errors.New("simulated interruption after rollback transaction")
	candidate, records, err := manualBuildPins()
	manualUCIMust(t, err)
	calls := 0
	execute := func(base string, args ...string) ([]byte, error) {
		out, err := runManualAPK(root, "/tmp/kit", base, args...)
		if err != nil {
			return out, err
		}
		t.Logf("%s: %s", args[0], out)
		if args[0] != "--simulate" {
			calls++
		}
		if args[0] == "del" && !manualHoldArgs(args, "del") {
			manualUCINotCreated(t, nikkiPage)
			if _, err := os.Lstat(filepath.Join(root, "usr/share/wellboard")); !os.IsNotExist(err) {
				return nil, errors.New("expected apk to remove shared directory")
			}
		}
		if args[0] != "--simulate" && calls == cutAfter {
			return nil, failure
		}
		return out, nil
	}
	if !conflict && !cutBefore {
		previews := 0
		refuse := func(base string, args ...string) ([]byte, error) {
			if base == root || len(args) == 0 || args[0] != "--simulate" {
				t.Fatal("touched live root before reverse plan")
			}
			previews++
			return nil, ErrAPKSolver
		}
		if err := restoreManualPackages(root, "/tmp/kit", baseline, candidate, records, stopped, refuse); !errors.Is(err, ErrAPKSolver) || previews != 1 {
			t.Fatalf("missing reverse preflight: %v", err)
		}
	}
	restore := func() error {
		return restoreManualPackages(root, "/tmp/kit", baseline, candidate, records, stopped, execute)
	}
	if cutAfter != 0 {
		if err := rollbackManualInstall(root, backup, "/tmp/slot", psha, csha, archive, keys, "/tmp/scratch", baseline, stopped, restore, checkFixtureFirewall); !errors.Is(err, failure) {
			t.Fatalf("interruption: %v", err)
		}
		for _, link := range manualProgramLinks {
			manualUCINotCreated(t, filepath.Join(root, link))
		}
		afterCut := []string{"", "removed", "held", "original"}[cutAfter]
		journalCheck(afterCut)
		t.Logf("lost rollback response in phase %s", afterCut)
	}
	baseline = manualState{}
	invalid := "0" + pin[1:]
	if invalid == pin {
		invalid = "1" + pin[1:]
	}
	pre, err := readManualPackageState(root)
	manualUCIMust(t, err)
	if rollbackBoundManual(root, backup, "/tmp/slot", psha, csha, archive, keys, "/tmp/scratch", "/tmp/kit", receipt, invalid, journal.Hold, stopped, checkFixtureFirewall) == nil {
		t.Fatal("wrong receipt accepted")
	}
	exe, err := os.Executable()
	manualUCIMust(t, err)
	child := func(expectRejection bool) error {
		cmd := exec.Command(exe, "-test.run=^TestManualJournalProcess$")
		cmd.Env = []string{"WB_INDEXED_CHILD=1", "WB_FIXTURE_BACKUP_ID=" + report.ID, "PATH=/usr/bin:/bin:/usr/sbin:/sbin"}
		out, e := cmd.CombinedOutput()
		if expectRejection {
			if e == nil || !bytes.Contains(out, []byte("JOURNAL_REJECTED")) {
				t.Fatal("corruption did not reach journal rejection")
			}
			return e
		}
		if e != nil {
			t.Logf("child: %s", out)
			return e
		}
		if !bytes.Contains(out, []byte("JOURNAL_OK")) {
			t.Fatal("missing child result")
		}
		return nil
	}
	// Parent retains the expected file hashes only to verify the result.
	pin = ""
	journalPath := filepath.Join(keys, "journal.wbk")
	raw, err := os.ReadFile(journalPath)
	manualUCIMust(t, err)
	raw[len(raw)/2] ^= 1
	manualUCIMust(t, os.WriteFile(journalPath, raw, 0600))
	journalCheck("")
	recoverFiles(false)
	if child(true) == nil {
		t.Fatal("modified journal accepted")
	}
	raw[len(raw)/2] ^= 1
	manualUCIMust(t, os.WriteFile(journalPath, raw, 0600))
	post, err := readManualPackageState(root)
	manualUCIMust(t, err)
	if !bytes.Equal(pre.db, post.db) || !bytes.Equal(pre.world, post.world) || !bytes.Equal(pre.arch, post.arch) {
		t.Fatal("wrong receipt changed packages")
	}
	for _, link := range manualProgramLinks {
		manualUCINotCreated(t, filepath.Join(root, link))
	}
	var stamps [3]manualKitStamp
	for attempt := 1; attempt <= 2; attempt++ {
		if attempt == 1 {
			verifyFiles(false)
			func() {
				if len(report.ID) != 32 {
					t.Fatal("invalid watch handshake ID length")
				}
				ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
				defer cancel()
				fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
				manualUCIMust(t, err)
				parentFile := os.NewFile(uintptr(fds[0]), "watch-parent")
				childFile := os.NewFile(uintptr(fds[1]), "watch-child")
				defer childFile.Close()
				conn, err := net.FileConn(parentFile)
				parentFile.Close()
				manualUCIMust(t, err)
				defer conn.Close()
				deadline, _ := ctx.Deadline()
				manualUCIMust(t, conn.SetDeadline(deadline))

				cmd := exec.CommandContext(ctx, "/helper", "test-manual-watch-apk", report.ID)
				cmd.Dir = "/tmp"
				cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LC_ALL=C"}
				cmd.ExtraFiles = []*os.File{childFile}
				cmd.WaitDelay = time.Second
				var stdout, stderr bytes.Buffer
				cmd.Stdout, cmd.Stderr = &stdout, &stderr
				manualUCIMust(t, cmd.Start())
				waited := false
				defer func() {
					if !waited {
						cancel()
						cmd.Wait()
					}
				}()
				manualUCIMust(t, childFile.Close())

				if n, err := io.WriteString(conn, report.ID); err != nil || n != 32 {
					t.Fatalf("send watch ID: wrote %d bytes: %v", n, err)
				}
				var echo [32]byte
				if _, err := io.ReadFull(conn, echo[:]); err != nil || string(echo[:]) != report.ID {
					t.Fatalf("wrong watch readiness echo %q: %v", echo, err)
				}
				if active, err := activeManualJournal(control); err != nil || active != keys {
					t.Fatalf("watch lost the active journal before disconnect: %v", err)
				}
				manualUCINotCreated(t, control+"/restored.json")
				manualUCIMust(t, conn.Close())
				err = cmd.Wait()
				waited = true
				if err != nil || stdout.String() != "WATCH_FILES_RESTORED\n" {
					t.Fatalf("watch recovery: %v (context: %v), stdout %q, stderr %q", err, ctx.Err(), stdout.String(), stderr.String())
				}
			}()
			manualUCINotCreated(t, control+"/active.json")
			if record, e := readManualMarker(control, "restored.json"); e != nil || record.KeyDir != keys {
				t.Fatal("missing file restoration marker")
			}
			t.Log("watch restored after APK disconnect")
			if cycle == "installed" {
				manualUCINotCreated(t, etc+"/wellboard/baseline.json")
				if raw, e := os.ReadFile(filepath.Join(keys, "trial-"+journal.Pin, "data/baseline.json")); e != nil || !bytes.Equal(raw, baselineJSON) {
					t.Fatal("rejected profile lost")
				}
				if got, e := manualReturnState(filepath.Join(keys, "trial-"+journal.Pin, parkedClient104)); e != nil || got != (uciState104{Digest: committedClient104, Mode: 0644}) {
					t.Fatal("disabled config not preserved")
				}
				t.Log("preserved disabled UCI before package removal")
				t.Log("recovered after trial publication")
			}
			checkSubscriptions()
			checkScratchEmpty()
			t.Log("parked and recovered both subscriptions")
		} else {
			recoverFiles(false)
			verifyFiles(true)
			for _, path := range []string{etc + "/config/nikki", etc + "/wellboard/state.json", root + "/usr/bin/wellboard"} {
				info, e := os.Lstat(path)
				manualUCIMust(t, e)
				if !info.Mode().IsRegular() || info.Size() == 0 {
					t.Fatal("bad tamper fixture")
				}
				f, e := os.OpenFile(path, os.O_RDWR, 0)
				manualUCIMust(t, e)
				var octet [1]byte
				_, e = f.ReadAt(octet[:], 0)
				manualUCIMust(t, e)
				octet[0] ^= 1
				_, e = f.WriteAt(octet[:], 0)
				manualUCIMust(t, e)
				changed, e := os.Lstat(path)
				manualUCIMust(t, e)
				if !os.SameFile(info, changed) || info.Size() != changed.Size() || info.Mode() != changed.Mode() {
					t.Fatal("tamper changed file identity or metadata")
				}
				verifyFiles(false)
				octet[0] ^= 1
				_, e = f.WriteAt(octet[:], 0)
				manualUCIMust(t, e)
				manualUCIMust(t, f.Close())
			}
			verifyFiles(true)
			manualUCIMust(t, os.WriteFile("/tmp/slot/unexpected", []byte("stale"), 0600))
			verifyFiles(false)
			manualUCIMust(t, os.Remove("/tmp/slot/unexpected"))
			start := func(ok bool) { fixture("test-manual-start", "SERVICES_RUNNING", ok) }
			cache := filepath.Join(etc, "nikki", "run", "cache.db")
			manualUCINotCreated(t, cache)
			const foreignCache = "foreign runtime cache fixture"
			manualUCIMust(t, os.WriteFile(cache, []byte(foreignCache), 0600))
			start(false)
			manualUCINotCreated(t, control+"/nikki")
			manualUCINotCreated(t, control+"/wellboard")
			if data, err := os.ReadFile(cache); err != nil || string(data) != foreignCache {
				t.Fatal("failed start changed foreign cache")
			}
			manualUCIMust(t, os.Remove(cache))
			cmd := exec.Command("/helper", "test-manual-start")
			cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LC_ALL=C"}
			out, exitErr := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(exitErr, &exit) || exit.ExitCode() != 73 || len(out) != 0 {
				t.Fatalf("missed interruption between services: %v", exitErr)
			}
			first, err := os.Lstat(control + "/nikki")
			manualUCIMust(t, err)
			manualUCINotCreated(t, control+"/wellboard")
			manualUCINotCreated(t, control+"/restored.json")
			verifyFiles(false)
			recoverFiles(false)
			manualUCIMust(t, os.Rename(control+"/nikki", "/tmp/partial-nikki"))
			manualUCIMust(t, os.Rename(etc+"/wellboard/state.json", "/tmp/held-data"))
			start(false)
			manualUCINotCreated(t, control+"/nikki")
			manualUCIMust(t, os.Rename("/tmp/held-data", etc+"/wellboard/state.json"))
			manualUCIMust(t, os.Rename("/tmp/partial-nikki", control+"/nikki"))
			manualUCIMust(t, os.Rename(etc+"/config/nikki", "/tmp/held-uci"))
			start(false)
			manualUCINotCreated(t, control+"/wellboard")
			manualUCIMust(t, os.Rename("/tmp/held-uci", etc+"/config/nikki"))
			start(true)
			manualUCINotCreated(t, control+"/starting.json")
			if _, err := readManualMarker(control, "checking.json"); err != nil {
				t.Fatal("not checking after launch")
			}
			for _, name := range []string{"wellboard", "nikki"} {
				path := filepath.Join(control, name)
				manualUCIMust(t, os.Rename(path, "/tmp/held-service"))
				start(false)
				manualUCINotCreated(t, path)
				manualUCIMust(t, os.Rename("/tmp/held-service", path))
			}
			start(true)
			last, err := os.Lstat(control + "/nikki")
			manualUCIMust(t, err)
			if !os.SameFile(first, last) {
				t.Fatal("restarted first service")
			}
			if _, err := os.Lstat(control + "/wellboard"); err != nil {
				t.Fatal("second service not started")
			}
			fixture("test-manual-lan-down", "", false)
			if _, err := readManualMarker(control, "checking.json"); err != nil {
				t.Fatal("router-only success closed pending journal")
			}
			manualUCINotCreated(t, manualClosedPath(control, keys))
			fixture("test-manual-confirm", "LINK_CONFIRMED", true)
			manualUCINotCreated(t, control+"/checking.json")
			if _, err := os.Lstat(manualClosedPath(control, keys)); err != nil {
				t.Fatal("missing confirmed journal")
			}
			fixture("test-manual-confirm", "", false)
			start(false)
			verifyFiles(false)
			recoverFiles(false)
		}
		if attempt == 2 {
			if err := child(false); err != nil {
				t.Fatalf("bound rollback %d: %v", attempt, err)
			}
		}
		journalCheck("original")
		checkNikkiPage("rollback")
		if withHolds {
			if !bytes.Equal(readLuCIFile(neighborPage), []byte(neighborText)) {
				t.Fatalf("rollback %d: neighboring LuCI file changed", attempt)
			}
			t.Log("verified custom Nikki LuCI page")
		}
		for i, name := range []string{"lib/apk/db/installed", "etc/apk/world", "etc/apk/arch"} {
			info, err := os.Lstat(filepath.Join(root, name))
			manualUCIMust(t, err)
			st := info.Sys().(*syscall.Stat_t)
			stamp := manualKitStamp{uint64(st.Dev), uint64(st.Ino), st.Ctim, info.Size()}
			if attempt == 2 && stamp != stamps[i] {
				t.Fatalf("unexpected package rewrite: %s", name)
			}
			stamps[i] = stamp
		}
		report, err := inspectManualProgram(root, backup, psha, csha)
		if err != nil || report.Files != 62 || report.Links != 2 {
			t.Fatalf("program: %+v %v", report, err)
		}
		var rules manualPairRules
		if cycle == "installed" {
			for path, digest := range sealedInputs {
				data, e := os.ReadFile(path)
				if e != nil || store.Digest(data) != digest {
					t.Fatalf("protected input changed: %s", filepath.Base(path))
				}
			}
			info, e := os.Lstat(logPath)
			if e != nil || !os.SameFile(info, stoppedLog) || info.Mode() != stoppedLog.Mode() {
				t.Fatal("original shutdown log was replaced")
			}
			if data, e := os.ReadFile(logPath); e != nil || string(data) != legacyLogStart+legacyLogStop {
				t.Fatal("shutdown line lost, replaced or duplicated after package return")
			}
			rules.change, err = readShutdown(journal, keys)
			manualUCIMust(t, err)
			t.Logf("rollback %d: verified original Manager log and exactly one shutdown record", attempt)
		}
		restored, err := checkManualPairWith(etc, archive, keys, false, rules)
		if err != nil || before != restored {
			t.Fatalf("settings: %+v %v", restored, err)
		}
		if _, err := inspectManual(root, "/tmp/kit", manualKit()); err != nil {
			t.Fatal(err)
		}
		if calls != cutAfter {
			t.Fatal("wrong interruption point")
		}
		t.Logf("rollback %d: %d files, %d links, %d UCI, %d data", attempt, report.Files, report.Links, restored.UCIFiles, restored.DataFiles)
	}
}

func checkFixtureFirewall(check func() error) error { return check() }

func TestManualJournalProcess(t *testing.T) {
	if os.Getenv("WB_INDEXED_CHILD") != "1" {
		t.Skip("packaging subprocess only")
	}
	if os.Geteuid() != 65534 || !privateDir("/tmp") || !privateDir("/tmp/root") {
		t.Fatal("not a disposable fixture")
	}
	stopped := func() error {
		if !privateDir("/tmp/root") {
			return ErrSnapshot
		}
		return nil
	}
	id := os.Getenv("WB_FIXTURE_BACKUP_ID")
	if len(id) != 32 || !validReceiptHash(id+id) {
		t.Fatal("invalid fixture backup ID")
	}
	keys := filepath.Join("/tmp/wb-recovery", "wb-keys-"+id)
	if err := rollbackManualJournal("/tmp/root", keys, stopped, checkFixtureFirewall); err != nil {
		if errors.Is(err, errManualJournalOpen) {
			println("JOURNAL_REJECTED")
		}
		t.Fatal(err)
	}
	println("JOURNAL_OK")
}
