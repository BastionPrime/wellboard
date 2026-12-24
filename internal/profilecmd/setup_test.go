package profilecmd

import (
	"context"
	"errors"
	"github.com/wellboard/wellboard/internal/cli"
	"github.com/wellboard/wellboard/internal/model"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestSetupTopology(t *testing.T) {
	const dump = `{"interface":[{"interface":"lan","up":true,"l3_device":"br-lan"},{"interface":"wan","up":true,"l3_device":"eth1"},{"interface":"wan6","up":true,"l3_device":"eth1"}]}`
	got, e := initialTopology([]byte(dump))
	if e != nil || got != (setupPreview{LAN: "br-lan", WAN: "wan", Port: 7893, IPv6: true, devices: [2]string{"eth1", ""}, tables: [2]int{11, 12}}) {
		t.Fatal(got, e)
	}
	for _, bad := range []string{`{}`, strings.ReplaceAll(dump, "eth1", "br-lan"), strings.Replace(dump, "eth1", "eth2", 1), strings.Replace(dump, "wan6", "wanb", 1), strings.Replace(dump, "wan6", "wan", 1), strings.Replace(dump, "true", "false", 1), strings.Replace(dump, "br-lan", "lo", 1)} {
		if _, err := initialTopology([]byte(bad)); err == nil {
			t.Fatal("accepted ambiguous network", bad)
		}
	}
}
func TestSetupDual(t *testing.T) {
	const dump = `{"interface":[{"interface":"lan","up":true,"l3_device":"br-lan"},{"interface":"wan","up":true,"l3_device":"up1"},{"interface":"wanb","up":true,"l3_device":"up2"},{"interface":"wanb6","up":true,"l3_device":"up2"}]}`
	preview, err := initialTopology([]byte(dump))
	if err != nil || preview.WAN != "wan" || preview.WAN2 != "wanb" {
		t.Fatal(preview, err)
	}
	h, _ := fixture(t)
	files, err := h.initialFiles(preview)
	if err != nil {
		t.Fatal(err)
	}
	site := files["network-site.json"].(map[string]any)
	second := site["wan2"].(map[string]any)
	if second["network"] != "wanb" || second["table"] != 12 {
		t.Fatal(second)
	}
	if len(files["baseline.json"].(model.Profile).WanBindings) != 0 {
		t.Fatal("unverified slots published")
	}
	preview.mwan = true
	preview.tables = [2]int{1, 3}
	files, err = h.initialFiles(preview)
	if err != nil {
		t.Fatal(err)
	}
	baseline := files["baseline.json"].(model.Profile)
	if baseline.DefaultAction.Kind != "DIRECT" || !baseline.Standalone() || len(baseline.WanBindings) != 2 || baseline.WanBindings[0] != (model.WanBinding{ID: "wan", Interface: "up1", Strict: true}) || baseline.WanBindings[1] != (model.WanBinding{ID: "wanb", Interface: "up2", Strict: true}) {
		t.Fatal("wrong baseline channels", baseline.WanBindings)
	}
	plan := files["network.json"].(network)
	if !plan.Standalone || len(plan.WAN) != 2 || plan.WAN[0] != "wan" || plan.WAN[1] != "wanb" {
		t.Fatal("wrong channel plan", plan)
	}
	for _, bad := range []string{strings.ReplaceAll(dump, "up2", "up1"), strings.ReplaceAll(dump, "up2", "br-lan"), strings.Replace(dump, "up2", "eth9", 1), strings.Replace(dump, `"wanb","up":true`, `"wanb","up":false`, 1), strings.Replace(dump, `"wanb"`, `"vpn"`, 1), strings.Replace(dump, `"wanb"`, `"loopback"`, 1)} {
		if _, err := initialTopology([]byte(bad)); err == nil {
			t.Fatal("accepted ambiguous uplink", bad)
		}
	}
}

func TestSetupPublish(t *testing.T) {
	h, _ := fixture(t)
	files, e := h.initialFiles(setupPreview{LAN: "br-lan", WAN: "wan", Port: 7893, IPv6: true, devices: [2]string{"eth1", ""}, tables: [2]int{11, 12}})
	if e != nil {
		t.Fatal(e)
	}
	root := t.TempDir()
	dir := filepath.Join(root, "wellboard")
	if e = os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	deny := errors.New("preflight failed")
	if e = publishInitial(dir, files, func(string) error { return deny }); !errors.Is(e, deny) {
		t.Fatal(e)
	}
	if e = emptySetupDir(dir); e != nil {
		t.Fatal(e)
	}
	if entries, e := os.ReadDir(root); e != nil || len(entries) != 1 {
		t.Fatal("staging residue")
	}
	ready := make(chan bool, 2)
	release := make(chan bool)
	done := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			done <- publishInitial(dir, files, func(stage string) error { ready <- true; <-release; return nil })
		}()
	}
	<-ready
	<-ready
	close(release)
	a, b := <-done, <-done
	if (a == nil) == (b == nil) {
		t.Fatal("expected exactly one publisher", a, b)
	}
	for _, n := range []string{"network-site.json", "network.json", "baseline.json"} {
		st, e := os.Lstat(filepath.Join(dir, n))
		if e != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 {
			t.Fatal(n, e)
		}
	}
	f, e := os.Open(filepath.Join(dir, "baseline.json"))
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	prof, e := cli.ReadProfile(f)
	if e != nil || !prof.Standalone() || prof.DefaultAction.Kind != "DIRECT" || len(prof.Servers) != 0 || prof.Revision != 1 {
		t.Fatal("invalid initial profile", e)
	}
	if e = publishInitial(dir, files, func(string) error { t.Fatal("existing profile not rejected"); return nil }); !errors.Is(e, errSetupConflict) {
		t.Fatal(e)
	}
}
func TestSetupInvalidRequest(t *testing.T) {
	for _, s := range []string{`{}`, `{"path":"x"}`, `{"lan":"a","lan":"b"}`, strings.Repeat("a", 4097)} {
		reply := (helper{}).setup("create", strings.NewReader(s))
		failure, ok := reply.(map[string]string)
		if !ok || (failure["error"] != "invalid" && failure["error"] != "forbidden") {
			t.Fatal(reply)
		}
	}
}

func TestOffConfirmation(t *testing.T) {
	for input, want := range map[string]string{`{}`: "invalid", `{"confirm":true}`: "invalid", `{"confirm":"restore-routing","lan":"x"}`: "invalid", `{"confirm":"restore-routing"}`: "forbidden"} {
		got := (helper{}).setup("vpn_off", strings.NewReader(input))
		if got.(map[string]string)["error"] != want {
			t.Fatal(input, got)
		}
	}
}

func TestOnConfirmation(t *testing.T) {
	for input, want := range map[string]string{`{}`: "invalid", `{"confirm":"restore-routing"}`: "invalid", `{"confirm":"apply-profile","wan":"x"}`: "invalid", `{"confirm":"apply-profile"}`: "forbidden"} {
		got := (helper{}).setup("vpn_on", strings.NewReader(input))
		if got.(map[string]string)["error"] != want {
			t.Fatal(input, got)
		}
	}
}

func TestControlFailure(t *testing.T) {
	ctx := context.Background()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	for _, tc := range []struct{ code, on, off string }{
		{"42", "unavailable", "runtime_conflict"},
		{"43", "nikki_not_idle", "unavailable"},
		{"44", "nikki_routes", "unavailable"},
		{"45", "nikki_device", "unavailable"},
		{"46", "nikki_check", "unavailable"},
		{"99", "unavailable", "unavailable"},
	} {
		err := exec.Command("sh", "-c", "exit "+tc.code).Run()
		if controlFailure(ctx, "vpn_on", err) != tc.on || controlFailure(ctx, "vpn_off", err) != tc.off ||
			controlFailure(cancelled, "vpn_on", err) != "unavailable" {
			t.Fatalf("unexpected result for exit %s", tc.code)
		}
	}
}

func TestSetupCoreIdle(t *testing.T) {
	for _, raw := range []string{`{}`, `{"wellboard-core":{}}`, `{"wellboard-core":{"instances":{}}}`} {
		if !setupCoreIdle([]byte(raw)) {
			t.Errorf("rejected idle registration %s", raw)
		}
	}
	for _, raw := range []string{``, `[]`, `null`, `{"other":{}}`, `{"wellboard-core":null}`, `{"wellboard-core":{"instances":null}}`, `{"wellboard-core":{"instances":[]}}`, `{"wellboard-core":{"running":true}}`, `{"wellboard-core":{"instances":{"manager":{"running":false}}}}`, `{"wellboard-core":{"instances":{"core":{"running":true}}}}`, `{"wellboard-core":{"instances":{"core":{}}},"wellboard-core":{}}`, `{} {}`} {
		if setupCoreIdle([]byte(raw)) {
			t.Errorf("accepted active or ambiguous reply %s", raw)
		}
	}
}

func TestSetupJobLockAndResult(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "jobs")
	lock, err := setupLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	id := strings.Repeat("a", 32)
	job := setupJob{ID: id, State: "running"}
	if err := startSetupJob(dir, "vpn_on", job, lock); err != nil {
		t.Fatal(err)
	}
	if got := pollSetupJob(dir, "vpn_on", id); got != job {
		t.Fatal(got)
	}
	if second, err := setupLock(dir); !errors.Is(err, syscall.EWOULDBLOCK) {
		if second != nil {
			second.Close()
		}
		t.Fatal(err)
	}
	if got := pollSetupJob(dir, "vpn_on", strings.Repeat("b", 32)); got.(map[string]string)["error"] != "unavailable" {
		t.Fatal(got)
	}
	job.State, job.Error = "failed", "nikki_routes"
	if err := saveSetupJob(dir, "vpn_on", job); err != nil {
		t.Fatal(err)
	}
	if got := pollSetupJob(dir, "vpn_on", id); got != (setupJob{ID: id, State: "running"}) {
		t.Fatal(got)
	}
	lock.Close()
	if got := pollSetupJob(dir, "vpn_on", id); got != job {
		t.Fatal(got)
	}
	job.State, job.Error = "running", ""
	if err := saveSetupJob(dir, "vpn_on", job); err != nil {
		t.Fatal(err)
	}
	lock.Close()
	if got := pollSetupJob(dir, "vpn_on", id); got.(map[string]string)["error"] != "unavailable" {
		t.Fatal(got)
	}
}

func TestSetupJobDetached(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "jobs")
	lock, err := setupLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	// A child holding fd 3 must keep both locks after the RPC helper closes it.
	executable := filepath.Join(filepath.Dir(dir), "worker")
	if err := os.WriteFile(executable, []byte("#!/bin/sh\nread id || [ -n \"$id\" ] || exit 1\nwhile [ ! -f '"+dir+"/release' ]; do sleep 0.02; done\n"), 0700); err != nil {
		t.Fatal(err)
	}
	reply := beginSetupJob(dir, "vpn_on", lock, executable)
	lock.Close()
	job, ok := reply.(setupJob)
	if !ok || job.State != "running" || !validSetupJob(job.ID) {
		t.Fatal(reply)
	}
	defer os.WriteFile(filepath.Join(dir, "release"), nil, 0600)
	if got := pollSetupJob(dir, "vpn_on", job.ID); got != job {
		t.Fatal("missing detached owner", got)
	}
	if second, err := setupLock(dir); !errors.Is(err, syscall.EWOULDBLOCK) {
		if second != nil {
			second.Close()
		}
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		second, err := setupLock(dir)
		if err == nil {
			second.Close()
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) || time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := pollSetupJob(dir, "vpn_on", job.ID); got.(map[string]string)["error"] != "unavailable" {
		t.Fatal(got)
	}
}

func TestSetupPollConfirmation(t *testing.T) {
	for _, confirm := range []string{"poll:", "poll:../result", "poll:" + strings.Repeat("A", 32)} {
		if got := (helper{}).setup("vpn_on", strings.NewReader(`{"confirm":"`+confirm+`"}`)); got.(map[string]string)["error"] != "invalid" {
			t.Fatal(got)
		}
	}
	if got := (helper{}).setup("vpn_on", strings.NewReader(`{"confirm":"poll:`+strings.Repeat("a", 32)+`"}`)); got.(map[string]string)["error"] != "forbidden" {
		t.Fatal(got)
	}
}

func TestSetupWorkerResult(t *testing.T) {
	for _, failure := range []string{"", "nikki_routes", "unavailable"} {
		dir := filepath.Join(t.TempDir(), "jobs")
		lock, err := setupLock(dir)
		if err != nil {
			t.Fatal(err)
		}
		id := strings.Repeat("a", 32)
		if err := startSetupJob(dir, "vpn_on", setupJob{ID: id, State: "running"}, lock); err != nil {
			t.Fatal(err)
		}
		calls := 0
		setupWorker(dir, "vpn_on", lock, strings.NewReader(id), func() string {
			calls++
			if got := pollSetupJob(dir, "vpn_on", id); got != (setupJob{ID: id, State: "running"}) {
				t.Fatal(got)
			}
			return failure
		})
		want := setupJob{ID: id, State: "done", Error: failure}
		if failure != "" {
			want.State = "failed"
		}
		if got := pollSetupJob(dir, "vpn_on", id); got != want || calls != 1 {
			t.Fatal(got, calls)
		}
	}
}

func TestSetupControlIsolation(t *testing.T) {
	for _, method := range []string{"vpn_off", "vpn_on"} {
		t.Run(method, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "jobs")
			id := strings.Repeat("d", 32)
			other := "vpn_on"
			if method == other {
				other = "vpn_off"
			}
			lock, err := setupLock(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Close()
			job := setupJob{ID: id, State: "running"}
			if err := startSetupJob(dir, method, job, lock); err != nil {
				t.Fatal(err)
			}
			wrongPoll := func() {
				t.Helper()
				if got, ok := pollSetupJob(dir, other, id).(map[string]string); !ok || got["error"] != "unavailable" {
					t.Fatal("wrong method poll")
				}
			}
			wrongPoll()
			if got := pollSetupJob(dir, method, id); got != job {
				t.Fatal("running", got)
			}
			dup, err := syscall.Dup(int(lock.Fd()))
			if err != nil {
				t.Fatal(err)
			}
			setupWorker(dir, other, os.NewFile(uintptr(dup), "dup"), strings.NewReader(id), func() string { t.Fatal("foreign worker called"); return "" })
			calls := 0
			setupWorker(dir, method, lock, strings.NewReader(id), func() string { calls++; return "" })
			job.State = "done"
			if got := pollSetupJob(dir, method, id); got != job || calls != 1 {
				t.Fatal("done", got, calls)
			}
			wrongPoll()
			if err := saveSetupJob(dir, "other", job); err == nil {
				t.Fatal("unknown method persisted")
			}
			for _, confirm := range []string{"poll:", "poll:../result", "poll:" + strings.Repeat("A", 32), "poll:" + id} {
				want := "invalid"
				if confirm == "poll:"+id {
					want = "forbidden"
				}
				got := (helper{}).setup(method, strings.NewReader(`{"confirm":"`+confirm+`"}`))
				if got.(map[string]string)["error"] != want {
					t.Fatal("unexpected authorization", got)
				}
			}
		})
	}
}

func TestSetupBoottimeExpiry(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "jobs")
	lock, err := setupLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	before, err := setupBootTime()
	if err != nil {
		t.Fatal(err)
	}
	job := setupJob{ID: strings.Repeat("d", 32), State: "done"}
	if err := saveSetupJob(dir, "vpn_on", job); err != nil {
		t.Fatal(err)
	}
	rec, err := loadSetupRecord(dir)
	if err != nil {
		t.Fatal(err)
	}
	after, err := setupBootTime()
	if err != nil || rec.Finished < before || rec.Finished > after {
		t.Fatal("wrong clock", rec.Finished, before, after, err)
	}
	for delta, want := range map[int64]bool{-1: false, 0: true, int64(setupResultTTL) - 1: true, int64(setupResultTTL): false, int64(setupResultTTL) + 1: false} {
		if rec.completed(rec.Finished+delta) != want {
			t.Fatal("bad expiry", delta)
		}
	}
}

func TestSetupNextOwnerWindow(t *testing.T) {
	for _, state := range []string{"done", "failed", "running"} {
		t.Run(state, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "jobs")
			lock, err := setupLock(dir)
			if err != nil {
				t.Fatal(err)
			}
			job := setupJob{ID: strings.Repeat("a", 32), State: state}
			if state == "failed" {
				job.Error = "runtime_conflict"
			}
			if err := startSetupJob(dir, "vpn_off", setupJob{ID: job.ID, State: "running"}, lock); err != nil {
				t.Fatal(err)
			}
			if state != "running" {
				if err := saveSetupJob(dir, "vpn_off", job); err != nil {
					t.Fatal(err)
				}
			}
			if err := lock.Close(); err != nil {
				t.Fatal(err)
			}
			// Another RPC has the global lock but has not published its own ID yet.
			next, err := setupLock(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer next.Close()
			got := pollSetupJob(dir, "vpn_off", job.ID)
			if state == "running" {
				if fail, ok := got.(map[string]string); !ok || fail["error"] != "unavailable" {
					t.Fatalf("revived abandoned operation: %v", got)
				}
			} else if got != job {
				t.Fatalf("lost completed operation: %v", got)
			}
		})
	}
}

func TestSetupConcurrentStatusAndHistory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "jobs")
	start := setupJob{ID: strings.Repeat("a", 32), State: "done"}
	stop := setupJob{ID: strings.Repeat("b", 32), State: "running"}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	unavailable := func(method, id string) {
		t.Helper()
		got, ok := pollSetupJob(dir, method, id).(map[string]string)
		if !ok || got["error"] != "unavailable" {
			t.Fatal("expected unavailable", method)
		}
	}
	lock, err := setupLock(dir)
	must(err)
	must(saveSetupJob(dir, "vpn_on", start))
	must(lock.Close())
	status, err := setupLockMode(dir, syscall.LOCK_SH)
	must(err)
	if got := pollSetupJob(dir, "vpn_on", start.ID); got != start {
		t.Fatal("status masked completed result", got)
	}
	must(status.Close())
	lock, err = setupLock(dir)
	must(err)
	must(startSetupJob(dir, "vpn_off", stop, lock))
	if got := pollSetupJob(dir, "vpn_on", start.ID); got != start {
		t.Fatal("prior result lost during stop", got)
	}
	if got := pollSetupJob(dir, "vpn_off", stop.ID); got != stop {
		t.Fatal("wrong active operation", got)
	}
	unavailable("vpn_off", start.ID)
	unavailable("vpn_on", stop.ID)
	stop.State = "failed"
	stop.Error = "runtime_conflict"
	must(saveSetupJob(dir, "vpn_off", stop))
	must(lock.Close())
	if got := pollSetupJob(dir, "vpn_off", stop.ID); got != stop {
		t.Fatal("failure lost", got)
	}
	if got := pollSetupJob(dir, "vpn_on", start.ID); got != start {
		t.Fatal("prior completion lost", got)
	}
	record, err := loadSetupRecord(dir)
	must(err)
	if len(record.Previous) != 1 {
		t.Fatal("wrong history length")
	}
	if record.Previous[0].completed(record.Previous[0].Finished + int64(setupResultTTL)) {
		t.Fatal("expired result accepted")
	}
	for i := 0; i < setupHistoryLimit+2; i++ {
		job := setupJob{ID: strings.Repeat("0", 31) + string("0123456789"[i]), State: "done"}
		must(saveSetupJob(dir, "vpn_on", job))
	}
	record, err = loadSetupRecord(dir)
	must(err)
	if len(record.Previous) != setupHistoryLimit {
		t.Fatal("unbounded history")
	}
	unavailable("vpn_on", start.ID)
	unavailable("vpn_off", stop.ID)
}
