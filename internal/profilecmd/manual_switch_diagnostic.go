package profilecmd

import (
	"context"
	"errors"

	"github.com/wellboard/wellboard/internal/migration"
)

// Keep the first failed check across errors.Join, including a failed post-probe guard.
// Only fixed codes may cross the recovery CLI boundary.
type switchStep string

func (s switchStep) Error() string { return string(s) }

func atSwitchStep(step switchStep, err error) error {
	if err == nil {
		return nil
	}
	return errors.Join(err, step)
}

func failedPath(i int) error {
	if i == 0 {
		return atSwitchStep("router", errManualInternet)
	}
	return atSwitchStep("lan", errManualInternet)
}

func failureSite(err error) switchStep {
	var step switchStep
	if errors.As(err, &step) {
		switch step {
		case "router", "lan", "path_guard", "plan_before", "plan_after",
			"start_guard", "start_authorize", "start_command", "start_runtime",
			"start_manifest", "start_profile", "start_uci", "start_handoff",
			"probe_before", "probe_after", "watch_start":
			return step
		}
	}
	return ""
}

func (result manualTrialResult) failedReturn(primary error, code string) manualTrialResult {
	result.SwitchFailure = switchFailure(result.BeforeVerified, primary)
	result.ReturnFailure = code
	return result
}

func switchFailure(beforeVerified bool, err error) string {
	if err == nil || err == errManualRollbackPending {
		return ""
	}
	step := failureSite(err)
	switch step {
	case "router", "lan", "path_guard":
		if beforeVerified {
			return "active_" + string(step)
		}
		return "before_" + string(step)
	case "plan_before", "plan_after":
		return "active_" + string(step)
	case "":
	default:
		return string(step)
	}
	if !beforeVerified {
		code, reason := manualInstallFailure(err)
		if reason != "" {
			return "preflight_" + reason
		}
		if code != "invalid_install_inventory" {
			return "preflight_" + code
		}
	}
	switch {
	case errors.Is(err, errManualExitUnavailable):
		return "vpn_exit"
	case errors.Is(err, errManualInternet):
		return "connectivity"
	case errors.Is(err, errManualNetwork):
		return "network_changed"
	case errors.Is(err, migration.ErrManualUCIChanged):
		return "uci_changed"
	case errors.Is(err, migration.ErrManualCacheChanged):
		return "nikki_cache_only"
	case errors.Is(err, migration.ErrManualTreeChanged):
		return "data_changed"
	case errors.Is(err, migration.ErrAPKSolver):
		return "apk_unsupported"
	case errors.Is(err, migration.ErrAPKInventory):
		return "apk_inventory"
	case errors.Is(err, migration.ErrAPKConfigConflict):
		return "apk_config"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	}
	return ""
}

func returnFailure(err error) string {
	if errors.Is(err, migration.ErrSnapshotPublished) {
		return "state_uncertain"
	}
	switch step := failureSite(err); step {
	case "router", "lan", "path_guard":
		return string(step)
	}
	if errors.Is(err, errManualInternet) {
		return "connectivity"
	}
	return "confirmation"
}
