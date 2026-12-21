package profilecmd

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/wellboard/wellboard/internal/apply"
	"github.com/wellboard/wellboard/internal/store"
)

func TestDHCPLeaseChangesArtifactIdentity(t *testing.T) {
	h, raw := fixture(t)
	acceptanceSources(t, h, raw)
	const mac = "02:00:00:00:00:01"
	const otherMAC = "02:00:00:00:00:02"
	oldIP := netip.MustParseAddr("192.168.1.1")
	newIP := netip.MustParseAddr("192.168.1.11")
	otherIP := netip.MustParseAddr("192.168.1.2")
	lease := func(ip netip.Addr) {
		t.Helper()
		write(t, h.leases, fmt.Sprintf("0 %s %s * *\n0 %s %s * *\n", mac, ip, otherMAC, otherIP))
	}
	lease(oldIP)

	var plan apply.Plan
	if err := json.Unmarshal(call(t, h, "resolve", raw, true), &plan); err != nil || len(plan.Sources) == 0 {
		t.Fatal("resolve did not return pins", err)
	}
	plan.Profile = raw
	input := encode(t, plan)
	compile := func(ip netip.Addr) manifest {
		t.Helper()
		var a artifacts
		if err := json.Unmarshal(call(t, h, "compile", input, true), &a); err != nil {
			t.Fatal(err)
		}
		body := read(t, filepath.Join(h.artifacts, a.Core.ConfigRef+".json"))
		if a.Core.SHA256 != store.Digest(body) || h.check(a, body) != nil {
			t.Fatal("invalid artifact identity", a.Core)
		}
		var cfg coreArtifact
		if err := json.Unmarshal(body, &cfg); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(a.Network.DeviceGuards, []deviceGuard{{MAC: mac, IPv4: ip.String()}, {MAC: otherMAC, IPv4: otherIP.String()}}) {
			t.Fatal("wrong device guards", a.Network.DeviceGuards)
		}
		want := map[netip.Addr]string{ip: "pc1", otherIP: "pc2"}
		if !maps.Equal(cfg.Devices, want) {
			t.Fatalf("device mappings = %v, want %v", cfg.Devices, want)
		}
		return a.Core
	}

	var preview struct {
		SHA256   string            `json:"sha256"`
		Revision uint64            `json:"revision"`
		Bindings map[string]string `json:"bindings"`
	}
	if err := json.Unmarshal(call(t, h, "dhcp-snapshot", input, true), &preview); err != nil {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(h.artifacts); err != nil || len(files) != 0 {
		t.Fatal("snapshot wrote an artifact", err)
	}
	first := compile(oldIP)
	if preview.SHA256 != first.SHA256 || preview.Revision != first.Revision || !maps.Equal(preview.Bindings, map[string]string{"pc1": oldIP.String(), "pc2": otherIP.String()}) {
		t.Fatal("snapshot does not match artifact")
	}
	lease(newIP)
	second := compile(newIP)
	if first.ProfileID != second.ProfileID || first.Revision != second.Revision {
		t.Fatal("profile identity changed")
	}
	write(t, h.leases, fmt.Sprintf("0 %s %s * *\n", mac, newIP))
	var partial artifacts
	if err := json.Unmarshal(call(t, h, "compile", input, true), &partial); err != nil || !slices.Equal(partial.Network.DeviceGuards, []deviceGuard{{MAC: mac, IPv4: newIP.String()}, {MAC: otherMAC}}) {
		t.Fatal("offline guard missing", err, partial.Network.DeviceGuards)
	}
	if first.SHA256 == second.SHA256 {
		t.Fatal("artifact SHA256 did not change after a DHCP address change")
	}
}
