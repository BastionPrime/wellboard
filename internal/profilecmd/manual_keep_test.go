package profilecmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/migration"
)

func TestManualKeepConsent(t *testing.T) {
	id := strings.Repeat("a", 32)
	args := []string{id, "/root/wb-program", strings.Repeat("b", 64), strings.Repeat("c", 64), "/root/wb-old", "/root/wb-new", "192.168.1.1"}
	for _, consent := range []string{"", manualTrialConsent + id, manualKeepConsent + strings.Repeat("f", 32), manualKeepConsent + id} {
		var out bytes.Buffer
		called := false
		rc := manualInstallCLI(append(args, consent), &out, func(in migration.ManualInstallInput, gateway netip.Addr) manualTrialResult {
			if in.ID != id || gateway.String() != args[6] {
				t.Fatal("wrong request")
			}
			called = true
			return manualTrialResult{BeforeVerified: true, TrialVerified: true, InstallAuthorized: true}
		})
		good := consent == manualKeepConsent+id
		var got struct {
			manualTrialResult
			Installed bool `json:"installed"`
		}
		if json.Unmarshal(out.Bytes(), &got) != nil || called != good || (rc == 0) != good || got.Installed != good || got.InstallAuthorized != good || (got.ID == id) != good || (!good && got.Error != "invalid") {
			t.Fatal(rc, out.String())
		}
		if good {
			if _, _, ok := parseManualTrial(append(args, consent)); ok {
				t.Fatal("duplicate semantics")
			}
		}
	}
	for _, cmd := range []string{"migrate-manual-install", "migrate-manual-verify-installed", watchKeepCommand} {
		var out bytes.Buffer
		if code, ok := ManualRecoveryCommand([]string{cmd}, &out); !ok || code != 1 {
			t.Fatal("invalid dispatch", cmd)
		}
	}
}
func TestManualKeepOutcome(t *testing.T) {
	for _, tc := range []struct {
		name                                  string
		trial, watch, confirmation            error
		before, verified, installed, returned bool
		code                                  string
	}{
		{"installed", nil, errManualInstalled, nil, true, true, true, false, ""},
		{"temporary result", nil, errManualAwaitingProbes, nil, true, true, false, true, "install_rolled_back"},
		{"wrong exit", nil, nil, nil, true, true, false, false, "install_state_uncertain"},
		{"missing probe", nil, errManualInstalled, nil, true, false, false, false, "install_state_uncertain"},
		{"lost response", migration.ErrSnapshotPublished, errManualInstalled, nil, true, true, false, false, "install_state_uncertain"},
		{"preflight", errManualInternet, errSetupConflict, nil, false, false, false, false, "before_connectivity_unverified"},
		{"unhealthy exit", errManualExitUnavailable, errManualAwaitingProbes, nil, true, true, false, true, "vpn_exit_unverified"},
		{"failed return", errManualExitUnavailable, errManualAwaitingProbes, errManualInternet, true, true, false, false, "return_connectivity_unverified"},
		{"unhealthy LAN", errManualInternet, errManualAwaitingProbes, nil, true, false, false, true, "trial_connectivity_unverified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			waits, checks := 0, 0
			got := finishManualInstall(manualTrialResult{BeforeVerified: tc.before, TrialVerified: tc.verified}, tc.trial, func(context.Context) error { waits++; return tc.watch }, func(context.Context) error { checks++; return tc.confirmation })
			if waits != 1 || (checks == 1) != (tc.watch == errManualAwaitingProbes) || got.InstallAuthorized != tc.installed || got.ReturnVerified != tc.returned || got.Error != tc.code {
				t.Fatal(got, waits, checks)
			}
		})
	}
	if manualWatchExit(errManualInstalled) != 4 || manualWatchExit(errors.Join(errManualInstalled, errSetupConflict)) != 1 {
		t.Fatal("invalid decision exit")
	}
}
func TestManualKeepReadback(t *testing.T) {
	id := strings.Repeat("a", 32)
	for _, gw := range []string{"192.168.1.1", "127.0.0.1", "8.8.8.8", "::1"} {
		var b bytes.Buffer
		ok := gw == "192.168.1.1"
		called := false
		rc := manualVerifyInstalledCLI([]string{id, gw}, &b, func(want string, gateway netip.Addr) error {
			called = true
			if want != id || gateway.String() != gw {
				t.Fatal("wrong identity")
			}
			return nil
		})
		if called != ok || (rc == 0) != ok || !strings.Contains(b.String(), `"install_authorized":false`) {
			t.Fatal(rc, b.String())
		}
	}
}
