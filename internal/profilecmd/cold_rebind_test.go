package profilecmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/wellboard/wellboard/internal/apply"
	"github.com/wellboard/wellboard/internal/model"
)

func TestColdRebind(t *testing.T) {
	h, _ := fixture(t)
	const mac = "02:00:00:00:00:01"
	const guest = "0 02:00:00:00:00:02 192.168.1.109 * *\n"
	lease := func(ip string) string { return "0 " + mac + " " + ip + " * *\n" + guest }
	p := model.Profile{ID: "cold-rebind", SchemaVersion: 1, Revision: 1,
		Servers:       []model.ProfileServer{{ID: "edge", Name: "Edge", Type: "ss", SecretRef: "edge-ref"}},
		Devices:       []model.Device{{ID: "pc1", Name: "PC1", MAC: mac}, {ID: "pc2", Name: "Offline", MAC: "02:00:00:00:00:03"}},
		Rules:         []model.Rule{{ID: "route", Name: "Route", Enabled: true, DeviceIDs: []string{"pc1", "pc2"}, Action: model.RouteAction{Kind: "SERVER", TargetID: "edge"}, Failure: model.FailurePolicy{Kind: "BLOCK"}}},
		DefaultAction: model.RouteAction{Kind: "DIRECT"},
	}
	raw := encode(t, p)
	acceptanceSources(t, h, raw)
	write(t, h.leases, lease("192.168.1.107"))
	var plan apply.Plan
	if err := json.Unmarshal(call(t, h, "resolve", raw, true), &plan); err != nil {
		t.Fatal(err)
	}
	plan.Profile = raw
	compile := func(leases string) string {
		t.Helper()
		write(t, h.leases, leases)
		var a artifacts
		if err := json.Unmarshal(call(t, h, "compile", encode(t, plan), true), &a); err != nil {
			t.Fatal(err)
		}
		return a.Core.SHA256
	}
	both := compile(lease("192.168.1.107") + "0 02:00:00:00:00:03 192.168.1.111 * *\n")
	bothIPs := map[string]string{"pc1": "192.168.1.107", "pc2": "192.168.1.111"}
	online := compile(lease("192.168.1.107"))
	offline := compile(guest)
	moved := compile(lease("192.168.1.108"))
	write(t, h.leases, lease("192.168.1.107")+"0 02:00:00:00:00:03 192.168.1.111 * *\n")
	call(t, h, "verify-rebind", encode(t, rebindRequest{Plan: plan, Previous: offline, Current: both}), true)
	oldPath := filepath.Join(h.artifacts, online+".json")
	oldBody := read(t, oldPath)
	for _, sha := range []string{online, offline, moved, both} {
		if err := os.Remove(filepath.Join(h.artifacts, sha+".json")); err != nil {
			t.Fatal(err)
		}
	}
	bound := map[string]string{"pc1": "192.168.1.107"}
	empty := map[string]string{}
	for _, tc := range []struct {
		name, op, previous, current, leases string
		bindings                            *map[string]string
		ok                                  bool
	}{
		{"both offline at boot", "verify-rebind", both, offline, "", &bothIPs, true},
		{"both return after boot", "verify-rebind", offline, both, lease("192.168.1.107") + "0 02:00:00:00:00:03 192.168.1.111 * *\n", &empty, true},
		{"move", "verify-rebind", online, moved, lease("192.168.1.108"), &bound, true},
		{"go offline", "verify-rebind", online, offline, guest, &bound, true},
		{"return from offline", "verify-rebind", offline, moved, lease("192.168.1.108"), &empty, true},
		{"no map no file", "verify-rebind", online, moved, lease("192.168.1.108"), nil, false},
		{"return same bound", "verify-dhcp-return", online, online, lease("192.168.1.107"), &bound, true},
		{"return same empty", "verify-dhcp-return", offline, offline, guest, &empty, true},
		{"return without map", "verify-dhcp-return", online, online, lease("192.168.1.107"), nil, true},
		{"return with wrong map", "verify-dhcp-return", online, online, lease("192.168.1.107"), &empty, false},
		{"guest owns previous IP", "verify-rebind", online, moved, lease("192.168.1.108") + "0 02:00:00:00:00:04 192.168.1.107 * *\n", &bound, true},
		{"guest and second change", "verify-rebind", both, moved, lease("192.168.1.108") + "0 02:00:00:00:00:04 192.168.1.107 * *\n", &bothIPs, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			write(t, h.leases, tc.leases)
			call(t, h, tc.op, encode(t, rebindRequest{Plan: plan, Previous: tc.previous, Current: tc.current, Bindings: tc.bindings}), tc.ok)
		})
	}
	// An existing, valid artifact must not permit an invalid bindings override.
	write(t, oldPath, string(oldBody))
	write(t, h.leases, lease("192.168.1.108"))
	req := rebindRequest{Plan: plan, Previous: online, Current: moved}
	call(t, h, "verify-rebind", encode(t, req), true)
	for _, bad := range []string{`null`, `[]`, `{"unknown":"192.168.1.107"}`, `{"pc1":"192.168.1.107","pc2":"192.168.1.107"}`, `{"pc1":"192.168.01.107"}`, `{"pc1":"192.168.1.106"}`, `{"pc1":"192.168.1.107","pc1":"192.168.1.107"}`} {
		input := append([]byte(`{"bindings":`+bad+`,`), encode(t, req)[1:]...)
		call(t, h, "verify-rebind", input, false)
	}
}
