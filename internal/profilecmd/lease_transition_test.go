package profilecmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/wellboard/wellboard/internal/apply"
	"github.com/wellboard/wellboard/internal/model"
)

func TestVerifyRebindLeaseTransition(t *testing.T) {
	h, _ := fixture(t)
	const (
		mac   = "02:00:00:00:00:01"
		oldIP = "192.168.1.107"
		newIP = "192.168.1.108"
		guest = "0 02:00:00:00:00:02 192.168.1.109 * *\n"
	)
	lease := func(ip string) string { return "0 " + mac + " " + ip + " * *\n" }
	p := model.Profile{
		ID: "lease-transition", SchemaVersion: 1, Revision: 1,
		Servers: []model.ProfileServer{{ID: "edge", Name: "Edge", Type: "ss", SecretRef: "edge-ref"}},
		Devices: []model.Device{{ID: "pc1", Name: "PC1", MAC: mac}},
		Rules: []model.Rule{{ID: "route-pc1", Name: "Route PC1", Enabled: true,
			DeviceIDs: []string{"pc1"}, Action: model.RouteAction{Kind: "SERVER", TargetID: "edge"}, Failure: model.FailurePolicy{Kind: "BLOCK"}}},
		DefaultAction: model.RouteAction{Kind: "DIRECT"},
	}
	raw := encode(t, p)
	acceptanceSources(t, h, raw)
	write(t, h.leases, lease(oldIP)+guest)
	var plan apply.Plan
	if err := json.Unmarshal(call(t, h, "resolve", raw, true), &plan); err != nil || len(plan.Sources["edge"]) != 64 {
		t.Fatal("resolve did not pin the active server", err)
	}
	plan.Profile = raw
	compile := func(plan apply.Plan, leases, ip string) string {
		t.Helper()
		write(t, h.leases, leases)
		var a artifacts
		if err := json.Unmarshal(call(t, h, "compile", encode(t, plan), true), &a); err != nil {
			t.Fatal(err)
		}
		if !a.Network.Standalone || !slices.Equal(a.Network.DeviceGuards, []deviceGuard{{MAC: mac, IPv4: ip}}) {
			t.Fatalf("want standalone guard for PC1 (%q), got %+v", ip, a.Network.DeviceGuards)
		}
		return a.Core.SHA256
	}
	online := compile(plan, lease(oldIP)+guest, oldIP)
	offline := compile(plan, guest, "")
	moved := compile(plan, lease(newIP)+guest, newIP)
	if online == offline || offline == moved || online == moved {
		t.Fatal("lease transitions did not change artifact identity")
	}
	verify := func(t *testing.T, leases, previous, current string, allowed bool) {
		t.Helper()
		write(t, h.leases, leases)
		var out bytes.Buffer
		err := h.run("verify-rebind", bytes.NewReader(encode(t, rebindRequest{Plan: plan, Previous: previous, Current: current})), &out)
		if (allowed && err != nil) || (!allowed && !errors.Is(err, model.ErrProfile)) || out.Len() != 0 {
			t.Fatalf("verify-rebind (want allowed=%v): %v; stdout bytes=%d", allowed, err, out.Len())
		}
	}
	t.Run("online-to-offline", func(t *testing.T) { verify(t, guest, online, offline, true) })
	t.Run("offline-to-new-address", func(t *testing.T) { verify(t, lease(newIP)+guest, offline, moved, true) })
	taken := "0 02:00:00:00:00:02 " + oldIP + " * *\n"
	t.Run("release-and-move", func(t *testing.T) { verify(t, lease(newIP)+taken, online, moved, true) })
	t.Run("release-and-disconnect", func(t *testing.T) { verify(t, taken, online, offline, true) })
	t.Run("two-owners", func(t *testing.T) { verify(t, lease(oldIP)+lease(newIP)+taken, online, moved, false) })
	t.Run("two-addresses-for-guest", func(t *testing.T) { verify(t, lease(newIP)+guest+taken, online, moved, false) })
	t.Run("two-guests-on-old-address", func(t *testing.T) {
		verify(t, lease(newIP)+taken+"0 02:00:00:00:00:03 "+oldIP+" * *\n", online, moved, false)
	})
	t.Run("different-policy", func(t *testing.T) {
		p.DefaultAction.Kind = "BLOCK"
		changed := plan
		changed.Profile = encode(t, p)
		wrong := compile(changed, lease(oldIP)+guest, oldIP)
		verify(t, lease(newIP)+guest, wrong, moved, false)
	})
}
