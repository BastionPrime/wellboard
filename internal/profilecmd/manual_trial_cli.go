package profilecmd

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wellboard/wellboard/internal/migration"
)

const manualTrialCommand = "migrate-manual-trial"
const manualTrialConsent = "--confirm-temporary-switch="

type manualTrialResult struct {
	ID                string `json:"backup_id,omitempty"`
	Error             string `json:"error,omitempty"`
	BeforeVerified    bool   `json:"before_verified"`
	TrialVerified     bool   `json:"trial_verified"`
	ReturnVerified    bool   `json:"return_verified"`
	InstallAuthorized bool   `json:"install_authorized"`
	SwitchFailure     string `json:"switch_failure,omitempty"`
	ReturnFailure     string `json:"return_failure,omitempty"`
	reason            string
}

func parseManualTrial(args []string) (migration.ManualInstallInput, netip.Addr, bool) {
	return parseManualSwitch(args, manualTrialConsent)
}

func parseManualSwitch(args []string, consent string) (migration.ManualInstallInput, netip.Addr, bool) {
	var input migration.ManualInstallInput
	var zero netip.Addr
	if len(args) != 8 || args[7] != consent+args[0] {
		return input, zero, false
	}
	return parseManualSwitchFields(args[:7])
}

func parseManualSwitchFields(args []string) (migration.ManualInstallInput, netip.Addr, bool) {
	var input migration.ManualInstallInput
	var zero netip.Addr
	if len(args) != 7 || !validWatchID(args[0]) {
		return input, zero, false
	}
	gateway, err := netip.ParseAddr(args[6])
	if err != nil || !gateway.Is4() || !gateway.IsPrivate() {
		return input, zero, false
	}
	for _, sha := range args[2:4] {
		if len(sha) != 64 || strings.ToLower(sha) != sha {
			return input, zero, false
		}
		if _, err := hex.DecodeString(sha); err != nil {
			return input, zero, false
		}
	}
	dirs := make(map[string]bool)
	for _, dir := range []string{args[1], args[4], args[5]} {
		if filepath.Dir(dir) != "/root" || filepath.Clean(dir) != dir || !strings.HasPrefix(dir, "/root/wb-") ||
			dir == "/root/wb-recovery" || dir == "/root/wb-recovery-control" || dirs[dir] {
			return input, zero, false
		}
		dirs[dir] = true
	}
	input = migration.ManualInstallInput{ID: args[0], Backup: args[1], ProgramSHA: args[2], ControllerSHA: args[3], Kit: args[4], Candidate: args[5]}
	return input, gateway, true
}

func manualTrialCLI(args []string, out io.Writer, run func(migration.ManualInstallInput, netip.Addr) manualTrialResult) int {
	if out == nil {
		return 1
	}
	input, gateway, ok := parseManualTrial(args)
	result := manualTrialResult{Error: "invalid"}
	if ok && run != nil {
		result = run(input, gateway)
	}
	success := ok && result.Error == "" && result.BeforeVerified && result.TrialVerified && result.ReturnVerified && !result.InstallAuthorized
	if success {
		result.ID = input.ID
	} else {
		result.ID = ""
		if result.Error == "" || result.InstallAuthorized {
			result = manualTrialResult{Error: "trial_unverified"}
		}
	}
	response := struct {
		manualTrialResult
		Reason string `json:"reason,omitempty"`
	}{manualTrialResult: result}
	if result.Error == "trial_unverified" {
		response.Reason = result.reason
	}
	if json.NewEncoder(out).Encode(response) != nil || !success {
		return 1
	}
	return 0
}

func executeManualTrial(input migration.ManualInstallInput, gateway netip.Addr) manualTrialResult {
	return executeManualSwitch(input, gateway, false)
}

func executeManualSwitch(input migration.ManualInstallInput, gateway netip.Addr, permanent bool) manualTrialResult {
	if os.Getuid() != 0 || os.Geteuid() != 0 || os.Getgid() != os.Getegid() || !manualRouterNamespace() {
		return manualTrialResult{Error: "invalid_environment"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 22*time.Minute)
	defer cancel()
	var result manualTrialResult
	lan := func(c context.Context) error { return probeManualPeer(c, gateway) }
	before := func(want migration.ServicePIDs104, stable func() error) error {
		if result.BeforeVerified || !manualRouterNamespace() || !trialRuntimeClear(trialRuntimeDir) || firewall104(false) != nil {
			return errSetupConflict
		}
		if err := checkTrialBeforeStop(ctx, want, stable, runningServicesContext104, manualRouterInternet, lan); err != nil {
			return err
		}
		result.BeforeVerified = true
		return nil
	}
	candidate := func(verify func() error) error {
		if !result.BeforeVerified || verify == nil {
			return errSetupConflict
		}
		return verify()
	}
	active := func(c context.Context) error {
		return checkTrialActivePaths(c, func(window context.Context) (string, error) {
			return trialNetworkPlan(window, gateway)
		}, manualRouterInternet, lan)
	}
	var promote manualPromotion
	if permanent {
		promote = func(token string, observed active104, check func() error, identity func(bool) (string, error)) error {
			if !result.BeforeVerified || ctx.Err() != nil {
				return errSetupConflict
			}
			result.TrialVerified = true
			return promoteManual(ctx, input, gateway, token, observed, check, identity)
		}
	}
	done, err := runWatchedSwitch(ctx, input, before, candidate, active, promote)
	cancel()
	result.TrialVerified = result.TrialVerified || result.BeforeVerified && err == errManualRollbackPending
	wait := func(wait context.Context) error { return waitManualWatch(wait, done) }
	if permanent {
		return finishManualInstall(result, err, wait, func(check context.Context) error {
			return confirmManualReturn(check, input.ID, gateway)
		})
	}
	return finishManualTrial(result, err, wait, func(check context.Context) error {
		return confirmManualReturn(check, input.ID, gateway)
	})
}

func finishManualTrial(result manualTrialResult, trialErr error, wait, confirm func(context.Context) error) manualTrialResult {
	// The trial deadline must never consume the independent watcher's recovery budget.
	ctx, cancel := context.WithTimeout(context.Background(), manualRecoveryLimit+30*time.Second)
	watchErr := wait(ctx)
	if ctx.Err() != nil {
		watchErr = ctx.Err()
	}
	cancel()
	if !result.BeforeVerified {
		switch {
		case errors.Is(trialErr, errManualBusy):
			result.Error = "busy"
		case errors.Is(trialErr, errManualInternet):
			result.Error = "before_connectivity_unverified"
		default:
			result.Error = "preflight_failed"
		}
		result.SwitchFailure = switchFailure(false, trialErr)
		return result
	}
	if watchErr != errManualAwaitingProbes {
		result.Error = "return_unverified"
		return result.failedReturn(trialErr, "watcher")
	}
	check, stop := context.WithTimeout(context.Background(), 3*time.Minute)
	defer stop()
	err := confirm(check)
	switch {
	case errors.Is(err, migration.ErrSnapshotPublished):
		result.Error = "return_state_uncertain"
	case errors.Is(err, errManualInternet):
		result.Error = "return_connectivity_unverified"
	case err != nil || check.Err() != nil:
		result.Error = "return_unverified"
	default:
		result.ReturnVerified = true
		if !result.TrialVerified || trialErr != errManualRollbackPending {
			if failureSite(trialErr) != "" {
				result.SwitchFailure = switchFailure(true, trialErr)
			}
			result.Error = "trial_unverified"
			if errors.Is(trialErr, errManualInternet) {
				result.Error = "trial_connectivity_unverified"
			} else if errors.Is(trialErr, errManualNetwork) {
				result.Error = "trial_network_changed"
			} else if errors.Is(trialErr, migration.ErrManualCacheChanged) {
				result.reason = "nikki_cache_only"
			}
		}
		return result
	}
	return result.failedReturn(trialErr, returnFailure(err))
}
