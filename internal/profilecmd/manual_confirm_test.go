package profilecmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/migration"
)

func TestManualConfirmCLI(t *testing.T) {
	id := strings.Repeat("a", 32)
	const gw = "192.168.1.1"
	for _, args := range [][]string{nil, {id}, {id, gw, "--force"}, {strings.ToUpper(id), gw}, {id[1:], gw}, {"../" + id, gw}, {id, "8.8.8.8"}, {id, "127.0.0.1"}, {id, "::ffff:" + gw}, {id, "fe80::1"}, {id, gw + "/24"}} {
		var out bytes.Buffer
		code := manualConfirmCLI(args, &out, func(context.Context, string, netip.Addr) error {
			t.Fatal("reached confirmation with invalid arguments")
			return nil
		})
		if code != 1 || !strings.Contains(out.String(), `"error":"invalid"`) || strings.Contains(out.String(), id) {
			t.Errorf("unexpected rejection %d %q", code, out.String())
		}
	}
	for _, tc := range []struct {
		err  error
		want string
	}{
		{nil, ""}, {errManualBusy, "busy"}, {errManualInternet, "connectivity_unverified"},
		{migration.ErrSnapshotPublished, "return_state_uncertain"}, {errors.New("private-path"), "return_unverified"},
	} {
		var out bytes.Buffer
		calls := 0
		rc := manualConfirmCLI([]string{id, gw}, &out, func(ctx context.Context, got string, addr netip.Addr) error {
			calls++
			if _, ok := ctx.Deadline(); !ok || ctx.Err() != nil || got != id || addr.String() != gw {
				t.Fatal("wrong confirmation inputs")
			}
			return tc.err
		})
		var reply struct {
			Verified   *bool  `json:"return_verified"`
			Authorized *bool  `json:"install_authorized"`
			Error      string `json:"error"`
			Backup     string `json:"backup_id"`
		}
		ok := tc.err == nil
		if calls != 1 || (rc == 0) != ok || json.Unmarshal(out.Bytes(), &reply) != nil || reply.Verified == nil || *reply.Verified != ok || reply.Authorized == nil || *reply.Authorized || reply.Error != tc.want || (reply.Backup == id) != ok || strings.Contains(out.String(), "private-path") {
			t.Errorf("unexpected confirmation %d %q", rc, out.String())
		}
	}
	for _, args := range [][]string{nil, {"version"}, {"migrate-manual-install-preflight"}} {
		if _, handled := ManualRecoveryCommand(args, &bytes.Buffer{}); handled {
			t.Fatal("captured unrelated command")
		}
	}
	if rc, handled := ManualRecoveryCommand([]string{manualPeerCommand}, &bytes.Buffer{}); !handled || rc == 0 {
		t.Fatal("worker without parent accepted")
	}
}

func TestManualPeerHostPrefix(t *testing.T) {
	for _, raw := range []string{"192.168.1.1/24", "192.168.1.0/23", "10.80.0.255/23", "10.0.0.1/30", "10.0.0.2/30"} {
		if !manualHostPrefix(netip.MustParsePrefix(raw)) {
			t.Errorf("refused host %s", raw)
		}
	}
	for _, raw := range []string{"10.0.0.0/30", "10.0.0.3/30", "10.0.0.1/31", "192.168.0.0/23", "192.168.1.255/23", "8.8.8.8/24", "fd00::1/64"} {
		if manualHostPrefix(netip.MustParsePrefix(raw)) {
			t.Errorf("accepted non-host %s", raw)
		}
	}
}

func TestManualLANBridge(t *testing.T) {
	const lan = `{"interface":"lan","up":true,"l3_device":"br-lan","ipv4-address":[{"address":"192.168.1.1","mask":23},{"address":"10.80.0.1","mask":23}]}`
	const wan = `{"interface":"wan","up":true,"l3_device":"eth0"}`
	const raw = `{"interface":[` + lan + `,` + wan + `]}`
	for _, gateway := range []string{"192.168.1.1", "10.80.0.1"} {
		name, prefix, err := manualLANBridge([]byte(raw), netip.MustParseAddr(gateway))
		if err != nil || name != "br-lan" || prefix.String() != gateway+"/23" {
			t.Fatalf("explicit alias: %s %s %v", name, prefix, err)
		}
	}
	for _, input := range []string{"{}", "bad", strings.Replace(raw, wan, lan, 1), strings.Replace(raw, "eth0", "br-lan", 1), strings.Replace(raw, "true", "false", 1), strings.Replace(raw, "br-lan", "lo", 1), strings.Replace(raw, "br-lan", "../x", 1), strings.Replace(raw, "23", "31", 1), strings.Replace(raw, "10.80.0.1", "192.168.1.1", 1)} {
		if _, _, err := manualLANBridge([]byte(input), netip.MustParseAddr("192.168.1.1")); err == nil {
			t.Errorf("accepted invalid LAN: %s", input)
		}
	}
	for _, s := range []string{"10.80.1.1", "192.168.1.2", "8.8.8.8", "::1"} {
		if _, _, err := manualLANBridge([]byte(raw), netip.MustParseAddr(s)); err == nil {
			t.Errorf("accepted gateway %s", s)
		}
	}
}

func TestManualPeerBinding(t *testing.T) {
	const link = `[{"ifindex":6,"link_index":2,"ifname":"wbprobe","flags":["UP","LOWER_UP"],"master":"wb-lan","link_netnsid":0,"linkinfo":{"info_kind":"veth","info_slave_kind":"bridge","info_slave_data":{"state":"forwarding"}}}]`
	const ns = `[{"name":"wbclient","id":0}]`
	p := manualPeer{bridge: "wb-lan"}
	if p.bind([]byte(link), []byte(ns)) != nil || p.clientIndex != 2 || p.portIndex != 6 || p.nsid != 0 {
		t.Fatal("valid veth rejected")
	}
	for _, part := range []string{"ifindex", "link_index", "wbprobe", "wb-lan", "link_netnsid", "veth", "bridge", "forwarding", "LOWER_UP", `"UP"`} {
		if p.bind([]byte(strings.Replace(link, part, "other", 1)), []byte(ns)) == nil {
			t.Errorf("accepted changed %s", part)
		}
	}
	for _, bad := range []string{"[]", "{}", `[{"name":"wbclient"}]`, `[{"name":"other","id":0}]`, `[{"name":"wbclient","id":1}]`, `[{"name":"wbclient","id":0},{"name":"wbclient","id":0}]`} {
		if p.bind([]byte(link), []byte(bad)) == nil {
			t.Errorf("accepted namespace %s", bad)
		}
	}
}

func TestConfirmTrialRuntimePending(t *testing.T) {
	etc, network, runtime := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(etc, "wellboard"), 0700); err != nil {
		t.Fatal(err)
	}
	if !confirmTrialRuntime(runtime, etc, network) {
		t.Fatal("clean runtime rejected")
	}
	for _, path := range []string{filepath.Join(etc, migration.ManualStartupPending), filepath.Join(etc, "wellboard/.startup-pending"), filepath.Join(network, "current"), filepath.Join(network, "phase")} {
		// Even a dangling link must prevent confirmation.
		if err := os.Symlink("missing", path); err != nil {
			t.Fatal(err)
		}
		if confirmTrialRuntime(runtime, etc, network) {
			t.Fatal("pending recovery admitted:", filepath.Base(path))
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}
