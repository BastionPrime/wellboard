package profilecmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/migration"
)

func TestManualTrialCLI(t *testing.T) {
	id := strings.Repeat("a", 32)
	args := []string{id, "/root/wb-program", strings.Repeat("b", 64), strings.Repeat("c", 64), "/root/wb-old", "/root/wb-new", "192.168.1.1", manualTrialConsent + id}
	invalid := [][]string{nil, args[:7], append(slices.Clone(args), "--install")}
	for i, bad := range map[int][]string{
		0: {strings.ToUpper(id), "../" + id, id[:31]}, 1: {"/tmp/wb-program", "/root/wb-old", "/root/wb-recovery", "/root/wb-x/../wb-program"},
		2: {args[2][:63], strings.ToUpper(args[2])}, 3: {strings.Repeat("z", 64)}, 4: {"/root/wb-new"}, 5: {"/root/new"},
		6: {"127.0.0.1", "::ffff:192.168.1.1", "192.168.1.1/24", "8.8.8.8"}, 7: {"", "--force", "--install", manualTrialConsent + strings.Repeat("d", 32)},
	} {
		for _, v := range bad {
			changed := slices.Clone(args)
			changed[i] = v
			invalid = append(invalid, changed)
		}
	}
	for _, bad := range invalid {
		var out bytes.Buffer
		rc := manualTrialCLI(bad, &out, func(migration.ManualInstallInput, netip.Addr) manualTrialResult {
			t.Fatal("started without valid inputs and matching consent")
			return manualTrialResult{}
		})
		var got manualTrialResult
		if rc != 1 || json.Unmarshal(out.Bytes(), &got) != nil || got != (manualTrialResult{Error: "invalid"}) || strings.Contains(out.String(), id) {
			t.Fatalf("bad rejection: %d %q", rc, out.String())
		}
	}
	for _, result := range []manualTrialResult{
		{BeforeVerified: true, TrialVerified: true, ReturnVerified: true}, {}, {ReturnVerified: true},
		{BeforeVerified: true, TrialVerified: true}, {BeforeVerified: true, TrialVerified: true, ReturnVerified: true, InstallAuthorized: true},
		{BeforeVerified: true, ReturnVerified: true, Error: "trial_unverified"},
	} {
		var out bytes.Buffer
		calls := 0
		rc := manualTrialCLI(args, &out, func(in migration.ManualInstallInput, gateway netip.Addr) manualTrialResult {
			calls++
			want := migration.ManualInstallInput{ID: id, Backup: args[1], ProgramSHA: args[2], ControllerSHA: args[3], Kit: args[4], Candidate: args[5]}
			if in != want || gateway.String() != args[6] {
				t.Fatal("wrong request")
			}
			return result
		})
		var got manualTrialResult
		ok := result.BeforeVerified && result.TrialVerified && result.ReturnVerified && !result.InstallAuthorized
		if calls != 1 || (rc == 0) != ok || json.Unmarshal(out.Bytes(), &got) != nil || (got.ID == id) != ok || (got.Error == "") != ok || got.InstallAuthorized || !strings.Contains(out.String(), `"install_authorized":false`) || strings.Contains(out.String(), args[2]) {
			t.Fatalf("unexpected result %d %q", rc, out.String())
		}
	}
	var out bytes.Buffer
	if rc, handled := ManualRecoveryCommand([]string{manualTrialCommand}, &out); !handled || rc != 1 || !strings.Contains(out.String(), `"error":"invalid"`) {
		t.Fatal("trial not dispatched safely")
	}
}

func TestManualTrialCLIReason(t *testing.T) {
	id := strings.Repeat("a", 32)
	args := []string{id, "/root/wb-program", strings.Repeat("b", 64), strings.Repeat("c", 64), "/root/wb-old", "/root/wb-new", "192.168.1.1", manualTrialConsent + id}
	cache := migration.ErrManualCacheChanged
	private := errors.New("/private/fixture 192.0.2.1")
	wrapped := fmt.Errorf("%s: %w", private, cache)
	ready := errManualAwaitingProbes
	for _, tc := range []struct {
		name                       string
		before, returned           bool
		trial, watch, confirmation error
		code, reason               string
		switchSite, returnSite     string
	}{
		{"cache", true, true, cache, ready, nil, "trial_unverified", "nikki_cache_only", "", ""},
		{"wrapped", true, true, wrapped, ready, nil, "trial_unverified", "nikki_cache_only", "", ""},
		{"joined after other error", true, true, errors.Join(private, wrapped), ready, nil, "trial_unverified", "nikki_cache_only", "", ""},
		{"joined before other error", true, true, errors.Join(wrapped, private), ready, nil, "trial_unverified", "nikki_cache_only", "", ""},
		{"joined pending is still unverified", true, true, errors.Join(errManualRollbackPending, cache), ready, nil, "trial_unverified", "nikki_cache_only", "", ""},
		{"unknown", true, true, errors.Join(errManualRollbackPending, private), ready, nil, "trial_unverified", "", "", ""},
		{"same text", true, true, errors.New(cache.Error()), ready, nil, "trial_unverified", "", "", ""},
		{"before", false, false, cache, ready, nil, "preflight_failed", "", "preflight_nikki_cache_only", ""},
		{"watch failed", true, false, cache, errors.Join(ready, private), nil, "return_unverified", "", "nikki_cache_only", "watcher"},
		{"confirmation failed", true, false, cache, ready, private, "return_unverified", "", "nikki_cache_only", "confirmation"},
		{"uncertain return", true, false, cache, ready, errors.Join(errManualInternet, migration.ErrSnapshotPublished), "return_state_uncertain", "", "nikki_cache_only", "state_uncertain"},
		{"cache only in watcher", true, false, private, errors.Join(ready, cache), nil, "return_unverified", "", "", "watcher"},
		{"cache only in confirmation", true, false, private, ready, cache, "return_unverified", "", "", "confirmation"},
		{"trial network priority", true, true, errors.Join(cache, errManualNetwork), ready, nil, "trial_network_changed", "", "", ""},
		{"trial connectivity priority", true, true, errors.Join(errManualNetwork, cache, errManualInternet), ready, nil, "trial_connectivity_unverified", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := finishManualTrial(manualTrialResult{BeforeVerified: tc.before}, tc.trial,
				func(context.Context) error { return tc.watch }, func(context.Context) error { return tc.confirmation })
			var out bytes.Buffer
			rc := manualTrialCLI(args, &out, func(migration.ManualInstallInput, netip.Addr) manualTrialResult { return result })
			want := fmt.Sprintf(`{"error":%q,"before_verified":%t,"trial_verified":false,"return_verified":%t,"install_authorized":false`, tc.code, tc.before, tc.returned)
			if tc.switchSite != "" {
				want += fmt.Sprintf(`,"switch_failure":%q`, tc.switchSite)
			}
			if tc.returnSite != "" {
				want += fmt.Sprintf(`,"return_failure":%q`, tc.returnSite)
			}
			if tc.reason != "" {
				want += fmt.Sprintf(`,"reason":%q`, tc.reason)
			}
			if want += "}\n"; rc != 1 || out.String() != want {
				t.Fatalf("exit=%d, JSON=%q; want exit=1, JSON=%q", rc, out.String(), want)
			}
		})
	}
	t.Run("install keeps existing JSON", func(t *testing.T) {
		installArgs := slices.Clone(args)
		installArgs[7] = manualKeepConsent + id
		result := finishManualInstall(manualTrialResult{BeforeVerified: true}, cache,
			func(context.Context) error { return ready }, func(context.Context) error { return nil })
		var out bytes.Buffer
		rc := manualInstallCLI(installArgs, &out, func(migration.ManualInstallInput, netip.Addr) manualTrialResult { return result })
		const want = `{"error":"trial_unverified","before_verified":true,"trial_verified":false,"return_verified":true,"install_authorized":false,"installed":false}` + "\n"
		if rc != 1 || out.String() != want {
			t.Fatalf("exit=%d, JSON=%q; want exit=1, JSON=%q", rc, out.String(), want)
		}
	})
}

func TestFinishManualTrial(t *testing.T) {
	pending := errManualRollbackPending
	ready := errManualAwaitingProbes
	failure := errors.New("private-path")
	for _, tc := range []struct {
		name                       string
		before                     bool
		trial, watch, confirmation error
		code                       string
		verified                   bool
	}{
		{"blocked before", false, errManualInternet, errSetupConflict, nil, "before_connectivity_unverified", false},
		{"busy", false, errManualBusy, errSetupConflict, nil, "busy", false},
		{"invalid input", false, failure, errSetupConflict, nil, "preflight_failed", false},
		{"unexpected ready", false, errManualInternet, ready, nil, "before_connectivity_unverified", false},
		{"watch failed", true, pending, failure, nil, "return_unverified", false},
		{"unknown exit", true, pending, nil, nil, "return_unverified", false},
		{"timeout", true, pending, errors.Join(ready, context.DeadlineExceeded), nil, "return_unverified", false},
		{"failed active", true, errManualInternet, ready, nil, "trial_connectivity_unverified", true},
		{"active changed", true, errManualNetwork, ready, nil, "trial_network_changed", true},
		{"partial start", true, failure, ready, nil, "trial_unverified", true},
		{"joined error", true, errors.Join(pending, failure), ready, nil, "trial_unverified", true},
		{"failed return", true, pending, ready, errManualInternet, "return_connectivity_unverified", false},
		{"uncertain", true, pending, ready, migration.ErrSnapshotPublished, "return_state_uncertain", false},
		{"confirmation failed", true, pending, ready, failure, "return_unverified", false},
		{"success", true, pending, ready, nil, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			waits, confirmations := 0, 0
			result := manualTrialResult{BeforeVerified: tc.before, TrialVerified: tc.before && tc.trial == pending}
			got := finishManualTrial(result, tc.trial, func(c context.Context) error {
				if _, ok := c.Deadline(); !ok || c.Err() != nil {
					t.Fatal("missing recovery deadline")
				}
				waits++
				return tc.watch
			}, func(c context.Context) error {
				if _, ok := c.Deadline(); !ok || c.Err() != nil || waits != 1 {
					t.Fatal("bad confirmation order or deadline")
				}
				confirmations++
				return tc.confirmation
			})
			if waits != 1 || (confirmations == 1) != (tc.before && tc.watch == ready) || got.Error != tc.code || got.ReturnVerified != tc.verified || got.TrialVerified != result.TrialVerified || got.InstallAuthorized {
				t.Fatalf("waits=%d confirms=%d result=%+v", waits, confirmations, got)
			}
		})
	}
}
