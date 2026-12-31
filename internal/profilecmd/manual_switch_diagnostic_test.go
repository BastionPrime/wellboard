package profilecmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/migration"
)

func diagnosticOutput(t *testing.T, install bool, result manualTrialResult) map[string]any {
	t.Helper()
	id := strings.Repeat("d", 32)
	args := []string{id, "/root/wb-program", strings.Repeat("b", 64), strings.Repeat("c", 64), "/root/wb-old", "/root/wb-new", "192.168.1.1"}
	cli, consent := manualTrialCLI, manualTrialConsent
	if install {
		cli, consent = manualInstallCLI, manualKeepConsent
	}
	var out bytes.Buffer
	rc := cli(append(args, consent+id), &out, func(migration.ManualInstallInput, netip.Addr) manualTrialResult { return result })
	var got map[string]any
	if rc != 1 || json.Unmarshal(out.Bytes(), &got) != nil || got["install_authorized"] != false || got["backup_id"] != nil || install && got["installed"] != false {
		t.Fatal("diagnostic must never authorize the switch or disclose the backup ID")
	}
	for _, forbidden := range []string{id, "192.168.", "/root/", "fixture-private", args[2], args[3]} {
		if strings.Contains(out.String(), forbidden) {
			t.Fatal("private detail in CLI response")
		}
	}
	return got
}

func diagnosticPaths(t *testing.T, active bool, fail string) error {
	t.Helper()
	probe := func(side string) func(context.Context) error {
		return func(context.Context) error {
			if side == fail {
				return errors.New("fixture-private /root/wb-secret 192.168.1.1")
			}
			return nil
		}
	}
	if active {
		return checkTrialActivePaths(context.Background(), func(context.Context) (string, error) {
			return "plan", nil
		}, probe("router"), probe("lan"))
	}
	state := migration.ServicePIDs104{Nikki: 43, NikkiSupervisor: 42, NikkiPolicy: "core-only", WellBoard: 45}
	plan, err := state.ManualPlan()
	if err != nil {
		t.Fatal(err)
	}
	return checkManualPaths(context.Background(), plan, func() error { return nil }, func() (migration.ServicePIDs104, error) {
		return state, nil
	}, probe("router"), probe("lan"))
}

func TestManualSwitchDualFailure(t *testing.T) {
	for _, install := range []bool{false, true} {
		for _, side := range []string{"router", "lan"} {
			t.Run(fmt.Sprintf("install=%t/%s", install, side), func(t *testing.T) {
				other := map[string]string{"router": "lan", "lan": "router"}[side]
				primary := diagnosticPaths(t, true, side)
				recovery := diagnosticPaths(t, false, other)
				if !errors.Is(primary, errManualInternet) || !errors.Is(recovery, errManualInternet) {
					t.Fatal("missing connectivity sentinel")
				}
				finish := finishManualTrial
				if install {
					finish = finishManualInstall
				}
				result := finish(manualTrialResult{BeforeVerified: true}, fmt.Errorf("fixture-private: %w", primary),
					func(context.Context) error { return errManualAwaitingProbes }, func(context.Context) error { return recovery })
				got := diagnosticOutput(t, install, result)
				if got["error"] != "return_connectivity_unverified" || got["before_verified"] != true || got["trial_verified"] != false || got["return_verified"] != false {
					t.Fatal("wrong final outcome")
				}
				if got["switch_failure"] != "active_"+side || got["return_failure"] != other {
					t.Fatalf("lost failure sites: switch=%v return=%v", got["switch_failure"], got["return_failure"])
				}
			})
		}
	}
}

func TestManualSwitchDiagnosticBoundaries(t *testing.T) {
	refused := errors.New("fixture-private")
	activeLAN := diagnosticPaths(t, true, "lan")
	restoredRouter := diagnosticPaths(t, false, "router")
	for _, tc := range []struct {
		name                 string
		trial, watch, back   error
		code, primary, after string
	}{
		{"probe then guard", errors.Join(activeLAN, atSwitchStep("probe_after", refused)), errManualAwaitingProbes, nil, "trial_connectivity_unverified", "active_lan", ""},
		{"handoff then watcher", atSwitchStep("start_handoff", refused), errors.Join(errManualAwaitingProbes, refused), nil, "return_unverified", "start_handoff", "watcher"},
		{"only recovery", errManualRollbackPending, errManualAwaitingProbes, restoredRouter, "return_connectivity_unverified", "", "router"},
		{"uncertain", activeLAN, errManualAwaitingProbes, errors.Join(restoredRouter, migration.ErrSnapshotPublished), "return_state_uncertain", "active_lan", "state_uncertain"},
		{"same text", errors.New("lan"), errManualAwaitingProbes, errors.New("router"), "return_unverified", "", "confirmation"},
		{"unknown step", atSwitchStep("fixture-private", refused), errManualAwaitingProbes, refused, "return_unverified", "", "confirmation"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := manualTrialResult{BeforeVerified: true, TrialVerified: tc.trial == errManualRollbackPending}
			result := finishManualTrial(before, tc.trial, func(context.Context) error { return tc.watch }, func(context.Context) error {
				if tc.watch != errManualAwaitingProbes {
					t.Fatal("confirmation without watcher")
				}
				return tc.back
			})
			got := diagnosticOutput(t, false, result)
			if got["error"] != tc.code || got["return_verified"] != (tc.after == "") || got["trial_verified"] != before.TrialVerified || got["reason"] != nil {
				t.Fatal("incorrect final state")
			}
			for key, want := range map[string]string{"switch_failure": tc.primary, "return_failure": tc.after} {
				value, present := got[key]
				if present != (want != "") || present && value != want {
					t.Fatalf("%s mismatch, expected %q", key, want)
				}
			}
		})
	}
}

func TestManualSwitchPreflightFailure(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		code string
	}{
		{"cache", fmt.Errorf("fixture-private: %w", migration.ErrManualCacheChanged), "preflight_nikki_cache_only"},
		{"uci", migration.ErrManualUCIChanged, "preflight_uci_changed"},
		{"router", diagnosticPaths(t, false, "router"), "before_router"},
		{"lan", diagnosticPaths(t, false, "lan"), "before_lan"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := finishManualTrial(manualTrialResult{}, tc.err, func(context.Context) error { return errSetupConflict },
				func(context.Context) error { t.Fatal("unexpected confirmation"); return nil })
			got := diagnosticOutput(t, false, result)
			if got["switch_failure"] != tc.code || got["return_failure"] != nil || got["before_verified"] != false || got["return_verified"] != false {
				t.Fatalf("lost early failure site: switch=%v return=%v", got["switch_failure"], got["return_failure"])
			}
		})
	}
}
