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
	"testing"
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
