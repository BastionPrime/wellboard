package profilecmd

import (
	"context"
	"strings"
	"time"

	"github.com/wellboard/wellboard/internal/migration"
	"github.com/wellboard/wellboard/internal/model"
)

func activeManualRPC(raw []byte) bool {
	var state map[string]bool
	if len(raw) > 4096 || !model.StrictJSON(raw, &state) || len(state) != 5 {
		return false
	}
	off, ok := state["off_verified"]
	return ok && !off && state["enabled"] && state["configured"] && state["manager_running"] && state["core_running"]
}

func manualInstalledRPC(ctx context.Context, reload bool, check func() error) error {
	if ctx == nil || ctx.Err() != nil || check == nil {
		return errSetupConflict
	}
	window, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	return checkManualRPC(reload, check, func(path string, args ...string) ([]byte, error) { return trialCommand(window, path, args...).Output() })
}

func checkManualRPC(reload bool, check func() error, run firewallRun104) error {
	if check == nil || run == nil || check() != nil {
		return errSetupConflict
	}
	if reload {
		if _, err := run("/etc/init.d/rpcd", "reload"); err != nil || check() != nil {
			return errSetupConflict
		}
	}
	if _, err := run("/bin/ubus", "-t", "12", "wait_for", "session", "wellboard", "wellboard.setup"); err != nil || check() != nil {
		return errSetupConflict
	}
	status, err := run("/bin/ubus", "-t", "5", "call", "wellboard.setup", "status", "{}")
	if err != nil || !activeManualRPC(status) {
		return errSetupConflict
	}
	return check()
}

// Only refresh the restored plugin directory after the watcher has verified
// the old services. A failed refresh leaves checking.json open for inspection.
func finishManualRPCRecovery(id string) error {
	if !validWatchID(id) {
		return errSetupConflict
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err := lockedManualRecovery("/var/run", "/var/lock", cleanUCI104, func(_ serviceLocks104, check func() error) error {
		report, err := migration.InspectManualJournal("/root/wb-recovery/wb-keys-" + id)
		if err != nil || report.PackagePhase != "original" || !report.InventoryOnly || report.InstallAuthorized || check() != nil {
			return errSetupConflict
		}
		if err := trialCommand(ctx, "/etc/init.d/rpcd", "reload").Run(); err != nil {
			return err
		}
		for attempt := 0; attempt < 15; attempt++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := check(); err != nil {
				return err
			}
			out, err := trialCommand(ctx, "/bin/ubus", "-t", "2", "list").Output()
			if err == nil && restoredManualRPC(out) {
				return check()
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
		}
		return errSetupConflict
	})
	if err != nil {
		return err
	}
	return errManualAwaitingProbes
}

func restoredManualRPC(raw []byte) bool {
	if len(raw) == 0 || len(raw) > 1<<20 {
		return false
	}
	session, service := false, false
	for _, object := range strings.Fields(string(raw)) {
		if object == "wellboard" || strings.HasPrefix(object, "wellboard.") {
			return false
		}
		if object == "session" {
			session = true
		}
		if object == "service" {
			service = true
		}
	}
	return session && service
}
