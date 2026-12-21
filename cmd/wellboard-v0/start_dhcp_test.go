package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/wellboard/wellboard/internal/apply"
	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/coreclient"
	"github.com/wellboard/wellboard/internal/lan"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
)

type dhcpNetwork struct {
	serverCheckRuntimeNetwork
	drift bool
	held  *bool
}

func (n dhcpNetwork) Hold(context.Context) error { *n.held = true; return nil }
func (n dhcpNetwork) VerifyActive(_ context.Context, id string, rev uint64, standalone bool) error {
	if n.drift || id != "dhcp-start" || rev != 1 || !standalone {
		return coreclient.ErrManifestMismatch
	}
	return nil
}

type ownedDHCPGuard struct {
	upgrade, rejectUpgrade, upgraded bool
	dhcpNetwork
	owner                       coreclient.ManifestIdentity
	recoveries                  int
	deny, failHealth, lostReply bool
}

func (n *ownedDHCPGuard) DHCPHold(_ context.Context, id string, want coreclient.ManifestIdentity) error {
	if *n.held || id != "dhcp-start" {
		return coreclient.ErrManifestMismatch
	}
	n.owner = want
	*n.held = true
	return nil
}
func (n *ownedDHCPGuard) DHCPHeld(_ context.Context, id string, want coreclient.ManifestIdentity) bool {
	return *n.held && id == "dhcp-start" && n.owner == want
}
func (n *ownedDHCPGuard) EnsureHeldDeviceGuards(ctx context.Context, plan []byte, id coreclient.ManifestIdentity) error {
	if !n.DHCPHeld(ctx, "dhcp-start", id) || n.rejectUpgrade || !json.Valid(plan) {
		return coreclient.ErrManifestMismatch
	}
	n.upgraded = true
	return nil
}
func (n *ownedDHCPGuard) DHCPRecover(ctx context.Context, id string, want coreclient.ManifestIdentity) error {
	if n.deny || n.upgrade && !n.upgraded || !n.DHCPHeld(ctx, id, want) {
		return coreclient.ErrManifestMismatch
	}
	n.recoveries++
	n.owner = coreclient.ManifestIdentity{}
	*n.held = false
	if n.lostReply {
		return context.DeadlineExceeded
	}
	return nil
}
func (n *ownedDHCPGuard) Health(context.Context) error {
	if *n.held || n.failHealth {
		return errors.New("inactive")
	}
	return nil
}
func (n *ownedDHCPGuard) Hold(ctx context.Context) error {
	n.owner = coreclient.ManifestIdentity{}
	return n.dhcpNetwork.Hold(ctx)
}

type scopedNetwork struct {
	dhcpNetwork
	previous, target                  coreclient.ManifestIdentity
	mode                              string
	stage, release, prepare, activate int
}

func (n *scopedNetwork) Prepare(context.Context, []byte) error { n.prepare++; return nil }
func (n *scopedNetwork) Activate(context.Context) error        { n.activate++; return nil }
func (n *scopedNetwork) PrepareRebind(_ context.Context, plan []byte, previous string, target coreclient.ManifestIdentity) (bool, error) {
	n.stage++
	if n.mode == "scope_prepare_fail" || previous != n.previous.SHA256 || target != n.target || !json.Valid(plan) {
		return false, errors.New("prepare conflict")
	}
	return n.mode != "scope_fallback", nil
}
func (n *scopedNetwork) ActivateRebind(_ context.Context, plan []byte, previous string, target coreclient.ManifestIdentity) error {
	n.release++
	if n.mode == "scope_release_fail" || previous != n.previous.SHA256 || target != n.target || !json.Valid(plan) {
		return errors.New("release conflict")
	}
	return nil
}

type legacyPlanNetwork struct {
	dhcpNetwork
	expected coreclient.ManifestIdentity
	calls    int
	fail     bool
}

func (n *legacyPlanNetwork) EnsureDeviceGuards(_ context.Context, plan []byte, id coreclient.ManifestIdentity) error {
	n.calls++
	var expected struct {
		Guards []struct {
			MAC string `json:"mac"`
		} `json:"device_guards"`
	}
	if n.fail || *n.held || id != n.expected || json.Unmarshal(plan, &expected) != nil || len(expected.Guards) != 1 || expected.Guards[0].MAC != "02:00:00:00:00:01" {
		return coreclient.ErrManifestMismatch
	}
	return nil
}

func TestStartRuntimeAfterDHCPChange(t *testing.T) {
	for _, name := range []string{"scope_ok", "scope_fallback", "scope_prepare_fail", "scope_release_fail", "scope_recheck", "scope_stale", "guard_upgrade", "guard_conflict", "guard_stop", "watch", "same_lease", "changed_lease", "unproven", "network_drift", "in_flight", "unstable", "newer", "recovery", "recovery_changed", "recovery_denied", "early_reject", "return", "held_upgrade", "held_reject", "manual_stop", "changed_core", "deny_resume", "failed_health", "lost_reply", "pending_return"} {
		drift := name != "same_lease"
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "ip"), []byte("#!/bin/sh\n[ \"$*\" = '-4 -N rule show pref 110' ]\n"), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir)
			ctx := context.Background()
			path := filepath.Join(dir, "core.sock")
			listener, err := net.Listen("unix", path)
			if err != nil {
				t.Fatal(err)
			}
			var mu sync.Mutex
			var active coreclient.ManifestIdentity
			var inflight = []coreclient.ManifestIdentity{}
			var validations, puts []coreclient.ManifestIdentity
			srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				switch r.Method + " " + r.URL.Path {
				case "GET /version":
					w.Write([]byte(`{"version":"test"}`))
				case "GET /v0/config":
					json.NewEncoder(w).Encode(struct {
						coreclient.ManifestIdentity
						InFlight []coreclient.ManifestIdentity `json:"in_flight"`
					}{active, inflight})
				case "POST /v0/config/check", "PUT /v0/config":
					var got coreclient.ManifestIdentity
					if json.NewDecoder(r.Body).Decode(&got) != nil {
						w.WriteHeader(400)
						return
					}
					if r.Method == http.MethodPut {
						puts = append(puts, got)
					} else {
						validations = append(validations, got)
					}
					if got.Revision <= active.Revision {
						w.WriteHeader(422)
						return
					}
					if r.Method == http.MethodPut {
						active = got
					}
					w.WriteHeader(204)
				default:
					t.Error("unexpected Unix controller request")
					w.WriteHeader(404)
				}
			})}
			go srv.Serve(listener)
			t.Cleanup(func() { _ = srv.Close(); _ = listener.Close() })
			marshal := func(v any) []byte {
				t.Helper()
				b, err := json.Marshal(v)
				if err != nil {
					t.Fatal(err)
				}
				return b
			}
			p := model.Profile{ID: "dhcp-start", SchemaVersion: 1, Revision: 1, DefaultAction: model.RouteAction{Kind: "SERVER", TargetID: "s1"}, Servers: []model.ProfileServer{{ID: "s1", Name: "Server", Type: "ss", SecretRef: "ref"}}}
			p.Devices = []model.Device{{ID: "pc1", Name: "Client", MAC: "02:00:00:00:00:01"}}
			raw := marshal(p)
			var normalized map[string]json.RawMessage
			if err := json.Unmarshal(raw, &normalized); err != nil {
				t.Fatal(err)
			}
			blob := []byte("synthetic pin")
			pin := store.Digest(blob)
			change := apply.Change{Plan: apply.Plan{Profile: marshal(normalized), Sources: map[string]string{"s1": pin}}, Blobs: map[string][]byte{pin: blob}}
			lease := "192.0.2.10"
			compileIdentity := func(plan apply.Plan) coreclient.ManifestIdentity {
				t.Helper()
				var profile model.Profile
				if !model.StrictJSON(plan.Profile, &profile) || !profile.Standalone() {
					t.Fatal("invalid standalone fixture")
				}
				revision := profile.Revision
				profile.Revision = 1
				artifactPlan := apply.Plan{Profile: marshal(profile), Sources: plan.Sources}
				return coreclient.ManifestIdentity{Revision: revision, SHA256: store.Digest(marshal(struct {
					Plan  apply.Plan
					Lease string
				}{artifactPlan, lease}))}
			}
			initial := compileIdentity(change.Plan)
			mu.Lock()
			active = initial
			mu.Unlock()
			held := false
			runtime := func() apply.Local {
				return apply.Local{Verified: new(apply.VerifiedManifest), Core: coreclient.New(path), Network: dhcpNetwork{held: &held, drift: name == "network_drift"}, Compile: func(_ context.Context, plan apply.Plan) ([]byte, []byte, error) {
					return marshal(compileIdentity(plan)), []byte(`{}`), nil
				}, Probe: func(context.Context, apply.Plan) error { return nil }}
			}
			vault := store.Vault{Root: t.TempDir()}
			boot := runtime()
			if err := apply.NewSafe(vault, boot, 0).Bootstrap(change, 1); err != nil {
				t.Fatal(err)
			}
			if got, ok := boot.Verified.Lookup(change.Plan); !ok || got != initial {
				t.Fatal("bootstrap did not verify revision 1")
			}
			switch name {
			case "guard_upgrade", "guard_conflict", "guard_stop":
				rt := runtime()
				held = name == "guard_stop"
				n := &legacyPlanNetwork{dhcpNetwork: dhcpNetwork{held: &held}, expected: initial, fail: name == "guard_conflict"}
				rt.Network = n
				rt.Compile = func(_ context.Context, plan apply.Plan) ([]byte, []byte, error) {
					return marshal(compileIdentity(plan)), []byte(`{"profile_id":"dhcp-start","revision":1,"device_guards":[{"mac":"02:00:00:00:00:01","ipv4":"192.0.2.10"}]}`), nil
				}
				err := startRuntime(vault, rt)
				if n.calls != 1 {
					t.Fatal("guard check skipped", n.calls)
				}
				got, ok := rt.Verified.Lookup(change.Plan)
				if name == "guard_upgrade" {
					if err != nil || !ok || got != initial || held {
						t.Fatal("guard upgrade failed", err)
					}
				} else if err == nil || ok || !held {
					t.Fatal("unguarded manager accepted", err, held)
				}
				mu.Lock()
				defer mu.Unlock()
				if len(puts) != 0 || len(validations) != 0 || active != initial {
					t.Fatal("unexpected Core change")
				}
				return
			}
			switch name {
			case "scope_ok", "scope_fallback", "scope_prepare_fail", "scope_release_fail", "scope_recheck", "scope_stale":
				lease = "192.0.2.11"
				target := compileIdentity(change.Plan)
				target.Revision = 2
				n := &scopedNetwork{dhcpNetwork: dhcpNetwork{held: &held}, previous: initial, target: target, mode: name}
				boot.Network = n
				if name == "scope_recheck" {
					boot.VerifyLeaseChange = func(_ context.Context, _ apply.Plan, previous, current string, _ *map[string]string) error {
						if previous == initial.SHA256 && current == target.SHA256 {
							if n.stage != 1 || n.release != 0 {
								t.Fatal("wrong recheck order")
							}
							return model.ErrProfile
						}
						return nil
					}
				}
				sm := apply.NewSafe(vault, boot, 0)
				if err := sm.Recover(); err != nil {
					t.Fatal(err)
				}
				if name == "scope_stale" {
					mu.Lock()
					active.SHA256 = store.Digest([]byte("other"))
					mu.Unlock()
				}
				st, err := sm.Rebind(1, change.Plan, initial.SHA256, target.SHA256)
				j, e := vault.Read()
				if e != nil {
					t.Fatal(e)
				}
				mu.Lock()
				count := len(puts)
				mu.Unlock()
				if name == "scope_recheck" {
					if !errors.Is(err, model.ErrProfile) || n.release != 0 || n.stage != 1 || count != 2 || j.Pending || st.State != "ROLLED_BACK" {
						t.Fatal("changed lease was released", err, n, count, st)
					}
					return
				}
				if name == "scope_ok" || name == "scope_fallback" {
					if err != nil || j.Pending || held || count != 1 || st.State != "COMMITTED" || n.stage != 1 {
						t.Fatal(st, err, n, count)
					}
					if name == "scope_ok" && (n.release != 1 || n.prepare != 0 || n.activate != 0) {
						t.Fatal("global pause", n)
					}
					if name == "scope_fallback" && (n.release != 0 || n.prepare != 1 || n.activate != 1) {
						t.Fatal("bad fallback", n)
					}
					return
				}
				if err == nil || !j.Pending || !held || st.State != "RECOVERY_REQUIRED" || n.prepare != 0 || n.activate != 0 {
					t.Fatal("unsafe scoped failure", st, err, n)
				}
				if name == "scope_release_fail" && (count != 1 || n.release != 1) || name != "scope_release_fail" && (count != 0 || n.release != 0) {
					t.Fatal("wrong phase", n, count)
				}
				if err := sm.Recover(); err != nil || n.prepare != 1 || n.activate != 1 || sm.Status().State != "ROLLED_BACK" {
					t.Fatal("failed to recover", err, n)
				}
				return
			}
			if name == "watch" {
				var w dhcpWatcher
				compiles := 0
				original := boot.Compile
				boot.Compile = func(ctx context.Context, plan apply.Plan) ([]byte, []byte, error) {
					compiles++
					return original(ctx, plan)
				}
				m, err := managerAt(mock{}, vault, boot, func(context.Context, model.Profile) (apply.Change, error) {
					t.Fatal("unexpected resolve")
					return apply.Change{}, nil
				}, nil, 0, &w)
				if err != nil {
					t.Fatal(err)
				}
				racing := false
				w.snapshot = func(ctx context.Context, plan apply.Plan) (dhcpSnapshot, error) {
					compiles++
					ip := lease
					if racing {
						ip = "192.0.2.222"
					}
					return dhcpSnapshot{compileIdentity(plan), map[string]string{"pc1": ip}}, nil
				}
				reader := lan.Reader{LeaseFile: filepath.Join(dir, "leases")}
				set := func(address, guest string) {
					t.Helper()
					lease = address
					if err := os.WriteFile(reader.LeaseFile, []byte("0 02:00:00:00:00:01 "+lease+" * *\n0 02:00:00:00:00:02 "+guest+" * *\n"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				call := func(method string, r c.Request) any {
					t.Helper()
					rep := m.Call(ctx, "0123456789abcdef0123456789abcdef", method, marshal(r))
					if rep.Error != nil {
						t.Fatal(method, rep.Error)
					}
					return rep.Data
				}
				set(lease, "192.0.2.20")
				if err := w.refresh(ctx, &reader); err != nil {
					t.Fatal(err)
				}
				before := compiles
				set(lease, "192.0.2.21")
				if err := w.refresh(ctx, &reader); err != nil || compiles != before {
					t.Fatal("guest recompiled", err)
				}
				activeProfile := call("config.get", c.Request{}).(model.Profile)
				draft := call("config.save", c.Request{Revision: 1, Profile: &activeProfile}).(c.Draft)
				set("192.0.2.11", "192.0.2.21")
				w.prove = func(_ context.Context, proof rebindProof) error {
					if proof.Previous != initial.SHA256 || proof.Current != compileIdentity(change.Plan).SHA256 {
						t.Fatal("unexpected proof")
					}
					return nil
				}
				if err := w.refresh(ctx, &reader); !errors.Is(err, apply.ErrBusy) {
					t.Fatal("ignored draft", err)
				}
				if diff := call("config.diff", c.Request{Revision: draft.Revision}).(c.Diff); diff.Active.Revision != 1 || diff.Draft.Revision != draft.Revision {
					t.Fatal("lost draft")
				}
				if compiles != before {
					t.Fatal("draft triggered compile")
				}
				call("config.cancel", c.Request{Revision: draft.Revision})
				racing = true
				if err := w.refresh(ctx, &reader); !errors.Is(err, coreclient.ErrManifestMismatch) {
					t.Fatal("lease race accepted", err)
				}
				racing = false
				mu.Lock()
				inflight = []coreclient.ManifestIdentity{initial}
				mu.Unlock()
				if err := w.refresh(ctx, &reader); !errors.Is(err, coreclient.ErrManifestMismatch) {
					t.Fatal("in-flight accepted", err)
				}
				mu.Lock()
				inflight = []coreclient.ManifestIdentity{}
				mu.Unlock()
				if err := w.refresh(ctx, &reader); err != nil {
					t.Fatal(err)
				}
				if current := call("config.get", c.Request{}).(model.Profile); current.Revision != 2 {
					t.Fatal("stale manager revision")
				}
				before = compiles
				if err := w.refresh(ctx, &reader); err != nil || compiles != before {
					t.Fatal("duplicate change", err)
				}
				mu.Lock()
				defer mu.Unlock()
				if len(puts) != 1 || active.Revision != 2 || active.SHA256 != compileIdentity(change.Plan).SHA256 || held {
					t.Fatal("unexpected install or hold")
				}
				return
			}
			rt := runtime()
			if _, ok := rt.Verified.Lookup(change.Plan); ok {
				t.Fatal("restart shared verified state")
			}
			if drift {
				lease = "192.0.2.11"
			}
			recompiled := compileIdentity(change.Plan)
			if (recompiled.SHA256 != initial.SHA256) != drift {
				t.Fatal("fixture did not model lease change")
			}
			mu.Lock()
			if name == "in_flight" {
				inflight = append(inflight, recompiled)
			}
			if name == "newer" {
				active.Revision = 2
			}
			mu.Unlock()
			switch name {
			case "return", "held_upgrade", "held_reject", "manual_stop", "changed_core", "deny_resume", "failed_health", "lost_reply", "pending_return":
				guard := &ownedDHCPGuard{dhcpNetwork: dhcpNetwork{held: &held}, upgrade: name == "held_upgrade" || name == "held_reject", rejectUpgrade: name == "held_reject"}
				prove := func(_ context.Context, proof rebindProof) error {
					if proof.Previous != initial.SHA256 || proof.Current != initial.SHA256 {
						return coreclient.ErrManifestMismatch
					}
					if name == "pending_return" {
						j, err := vault.Read()
						if err != nil {
							t.Fatal(err)
						}
						j.Pending = true
						j.Transaction = "change"
						j.Result = "PREPARED"
						if err := vault.Write(j); err != nil {
							t.Fatal(err)
						}
					}
					return nil
				}
				calls := 0
				err = waitForDHCP(ctx, time.Millisecond, func() error {
					calls++
					if calls > 3 {
						t.Fatal("guard loop did not finish")
					}
					rt = runtime()
					rt.Network = guard
					if guard.upgrade {
						rt.Compile = func(_ context.Context, plan apply.Plan) ([]byte, []byte, error) {
							return marshal(compileIdentity(plan)), []byte(`{"profile_id":"dhcp-start","revision":1,"device_guards":[{"mac":"02:00:00:00:00:01","ipv4":"192.0.2.10"}]}`), nil
						}
					}
					if calls == 3 {
						lease = "192.0.2.10"
						if name == "manual_stop" {
							guard.Hold(ctx)
						}
						if name == "changed_core" {
							mu.Lock()
							active.Revision++
							mu.Unlock()
						}
						guard.deny = name == "deny_resume"
						guard.failHealth = name == "failed_health"
						guard.lostReply = name == "lost_reply"
					}
					e := startWithProof(vault, rt, prove)
					if calls == 3 && name == "held_upgrade" && !guard.upgraded {
						t.Fatal("attempted recovery without upgrading held plan")
					}
					if calls == 3 && (name == "failed_health" || name == "lost_reply" || name == "deny_resume") {
						if !errors.Is(e, errDHCPWait) || !held || guard.owner != initial {
							t.Fatal("guard not re-armed", name, e)
						}
						return errors.New("test stopped after protection verified")
					}
					if calls < 3 && (!errors.Is(e, errDHCPWait) || !held || guard.owner != initial) {
						t.Fatalf("lost guard: %d %v", calls, e)
					}
					return e
				})
				mu.Lock()
				count := len(puts) + len(validations)
				mu.Unlock()
				if count != 0 || calls != 3 {
					t.Fatal("unexpected runtime writes or attempts", count, calls)
				}
				got, ok := rt.Verified.Lookup(change.Plan)
				if name == "held_reject" && (guard.upgraded || guard.recoveries != 0 || !held) {
					t.Fatal("guard released after rejected upgrade")
				}
				if name == "return" || name == "held_upgrade" {
					if err != nil || held || guard.recoveries != 1 || !ok || got != initial {
						t.Fatal("no recovery", err, held, guard.recoveries, ok)
					}
				} else if err == nil || !held || ok || (name != "failed_health" && name != "lost_reply" && guard.recoveries != 0) {
					t.Fatal("unexpected recovery", err, held, ok, guard.recoveries)
				}
				return
			}
			if name == "recovery" || name == "recovery_changed" || name == "recovery_denied" {
				j, err := vault.Read()
				if err != nil {
					t.Fatal(err)
				}
				j.Pending = true
				j.Transaction = "interrupted"
				j.CandidateID = p.ID
				j.Result = "APPLYING"
				j.RebindSHA256 = recompiled.SHA256
				if name != "recovery" {
					j.RebindBindings = &map[string]string{"pc1": lease}
				}
				if err := vault.Write(j); err != nil {
					t.Fatal(err)
				}
				lease = "192.0.2.12"
				if err := startRuntime(vault, rt); err != nil {
					t.Fatal(err)
				}
				if name != "recovery" {
					target := compileIdentity(change.Plan)
					target.Revision = 3
					called := false
					rt.LeaseSnapshot = func(_ context.Context, _ apply.Plan, digest string) (map[string]string, error) {
						if digest != target.SHA256 {
							t.Fatal("wrong digest")
						}
						return map[string]string{"pc1": lease}, nil
					}
					rt.VerifyLeaseChange = func(_ context.Context, plan apply.Plan, previous, current string, bindings *map[string]string) error {
						called = true
						if bindings == nil || (*bindings)["pc1"] != "192.0.2.11" || previous != recompiled.SHA256 || current != target.SHA256 || plan.Sources["s1"] != pin {
							t.Fatal("wrong rebind proof")
						}
						if name == "recovery_denied" {
							return coreclient.ErrManifestMismatch
						}
						return nil
					}
					sm := apply.NewSafe(vault, rt, 0)
					err := sm.Recover()
					after, e := vault.Read()
					if e != nil || !called {
						t.Fatal("missing proof", e)
					}
					mu.Lock()
					defer mu.Unlock()
					if name == "recovery_denied" {
						if err == nil || !held || !after.Pending || after.RebindSHA256 != recompiled.SHA256 || len(puts) != 0 {
							t.Fatal("unproven recovery")
						}
						return
					}
					if err != nil || held || after.Pending || after.Result != "ROLLED_BACK" || after.RebindBindings != nil || after.RebindSHA256 != "" || after.History[0].Revision != 3 || active != target || len(puts) != 1 {
						t.Fatal("failed second address change", err, after.Result, active.Revision)
					}
					return
				}
				sm := apply.NewSafe(vault, rt, 0)
				if err := sm.Recover(); err == nil || !held {
					t.Fatal("unsafe recovery", err)
				}
				mu.Lock()
				count := len(puts)
				mu.Unlock()
				if count != 0 {
					t.Fatal("unexpected PUT")
				}
				j, err = vault.Read()
				if err != nil || !j.Pending || j.RebindSHA256 != recompiled.SHA256 {
					t.Fatal("lost recovery marker", err)
				}
				lease = "192.0.2.11"
				sm = apply.NewSafe(vault, runtime(), 0)
				if err := sm.Recover(); err != nil {
					t.Fatal(err)
				}
				after, err := vault.Read()
				if err != nil || after.Pending || after.RebindSHA256 != "" || after.History[0].Revision != 4 {
					t.Fatal("recovery not settled", err)
				}
				mu.Lock()
				defer mu.Unlock()
				if len(puts) != 1 || active.Revision != 4 || active.SHA256 != recompiled.SHA256 {
					t.Fatal("wrong recovered manifest")
				}
				return
			}
			proofs := 0
			prove := func(_ context.Context, proof rebindProof) error {
				proofs++
				if proof.Previous != initial.SHA256 || proof.Current != recompiled.SHA256 || proof.Plan.Sources["s1"] != pin {
					t.Fatal("wrong proof request")
				}
				if name == "unproven" {
					return coreclient.ErrManifestMismatch
				}
				if name == "early_reject" {
					proof.Plan.Sources["s1"] = store.Digest([]byte("changed pin"))
				}
				if name == "unstable" {
					lease = "192.0.2.12"
				}
				return nil
			}
			err = startWithProof(vault, rt, prove)
			if err == nil {
				rt = runtime()
				err = startWithProof(vault, rt, prove)
			}
			mu.Lock()
			loaded := active
			recordedChecks := append([]coreclient.ManifestIdentity(nil), validations...)
			recordedPuts := append([]coreclient.ManifestIdentity(nil), puts...)
			mu.Unlock()
			if drift && name != "changed_lease" {
				j, e := vault.Read()
				if err == nil || e != nil || j.Pending || j.History[0].Revision != 1 || len(recordedPuts) != 0 || len(recordedChecks) != 0 {
					t.Fatal("unsafe restart", err, e, recordedPuts, recordedChecks)
				}
				if _, ok := rt.Verified.Lookup(change.Plan); ok {
					t.Fatal("unverified manifest published")
				}
				if name != "in_flight" && name != "newer" && !held {
					t.Fatal("stale routes still active")
				}
				return
			}
			if held {
				t.Fatal("healthy runtime held")
			}
			if drift && (proofs != 1 || loaded.Revision != 2 || loaded.SHA256 != recompiled.SHA256 || len(recordedChecks) != 1 || len(recordedPuts) != 1) {
				t.Fatal("unexpected rebind", err, proofs, loaded, recordedChecks, recordedPuts)
			}
			if !drift && (len(recordedPuts) != 0 || loaded != initial) {
				t.Fatal("unchanged lease reinstalled Core")
			}
			for _, put := range recordedPuts {
				if put.Revision <= initial.Revision {
					t.Fatal("restart attempted to reinstall an active revision")
				}
			}
			if err != nil {
				t.Fatalf("restart: %v; manifest checks=%v; PUTs=%v", err, recordedChecks, recordedPuts)
			}
			manager := apply.NewSafe(vault, rt, 0)
			if err := manager.Recover(); err != nil {
				t.Fatal(err)
			}
			confirmed, err := manager.ConfirmedPlan(ctx)
			if err != nil {
				t.Fatal(err)
			}
			got, ok := rt.Verified.Lookup(confirmed)
			if !ok || got != loaded || got.Revision != manager.Status().Revision {
				t.Fatalf("verified identity does not match the confirmed journal and Core: got=%v ok=%v live=%v", got, ok, loaded)
			}
		})
	}
}
