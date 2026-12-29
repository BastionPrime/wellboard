package profilecmd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"time"

	"github.com/wellboard/wellboard/internal/migration"
)

func manualInspectStopCLI(args []string, out io.Writer, inspect func(context.Context, string) (migration.ManualStopReport, error)) int {
	if out == nil {
		return 1
	}
	fail := func(code string) int {
		_ = json.NewEncoder(out).Encode(map[string]any{"error": code, "inventory_only": true, "return_verified": false, "install_authorized": false})
		return 1
	}
	if len(args) != 1 || !validWatchID(args[0]) || inspect == nil {
		return fail("invalid")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	report, err := inspect(ctx, args[0])
	if err != nil || ctx.Err() != nil || !report.InventoryOnly || report.InstallAuthorized || report.ReturnVerified || !report.OriginalPackages || !report.OriginalProgram || report.UCIFiles <= 0 {
		switch {
		case errors.Is(err, errManualBusy), errors.Is(err, migration.ErrRollbackExists):
			return fail("busy")
		case errors.Is(err, migration.ErrManualStopIdentity):
			return fail("identity_unverified")
		case errors.Is(err, migration.ErrManualStopServices):
			return fail("services_unverified")
		case errors.Is(err, migration.ErrManualStopArchive):
			return fail("archive_unverified")
		case errors.Is(err, migration.ErrNikkiRules104):
			return fail("selection_unverified")
		case errors.Is(err, migration.ErrNikkiSources104):
			return fail("sources_unverified")
		case errors.Is(err, migration.ErrUpgradeSpace104):
			return fail("space_unverified")
		case errors.Is(err, migration.ErrAPKKit):
			return fail("kit_unverified")
		case errors.Is(err, migration.ErrAPKInventory):
			return fail("inventory_unverified")
		case errors.Is(err, migration.ErrAPKConfigConflict):
			return fail("program_unverified")
		case errors.Is(err, migration.ErrManualUCIChanged):
			return fail("uci_unverified")
		case errors.Is(err, migration.ErrManualTreeChanged):
			return fail("data_unstable")
		default:
			return fail("inspection_failed")
		}
	}
	if json.NewEncoder(out).Encode(report) != nil {
		return 1
	}
	return 0
}

func inspectManualStop(ctx context.Context, id string) (migration.ManualStopReport, error) {
	return inspectStopWithGeo(ctx, id, nil, nil)
}

func inspectClosedStop(ctx context.Context, id string) (migration.ManualStopReport, error) {
	var report migration.ManualStopReport
	err := withRunningManualStop(ctx, id, func(read func() (migration.ServicePIDs104, error), check func() error) error {
		var err error
		report, err = migration.InspectClosedManualStop(id, read, check)
		return err
	})
	if err != nil {
		return migration.ManualStopReport{}, err
	}
	return report, nil
}

func withRunningManualStop(ctx context.Context, id string, action func(func() (migration.ServicePIDs104, error), func() error) error) error {
	if ctx == nil || ctx.Err() != nil || !validWatchID(id) || action == nil || os.Getuid() != 0 || os.Geteuid() != 0 || os.Getgid() != os.Getegid() {
		return errSetupConflict
	}
	ready := func() error {
		if ctx.Err() != nil || !manualRouterNamespace() || !confirmTrialRuntime(trialRuntimeDir, "/etc", "/var/run/wellboard-net") {
			return errSetupConflict
		}
		if err := cleanUCI104(); err != nil {
			return err
		}
		return firewall104(false)
	}
	return lockedManualRecovery("/var/run", "/var/lock", ready, func(_ serviceLocks104, check func() error) error {
		read := func() (migration.ServicePIDs104, error) {
			pids, err := runningServicesContext104(ctx)
			if err != nil || !sameProcess104(pids.WellBoard, "/usr/bin/wellboard") {
				return migration.ServicePIDs104{}, migration.ErrManualStopServices
			}
			return pids, nil
		}
		return action(read, check)
	})
}

func inspectStopWithGeo(ctx context.Context, id string, refs []string, tags migration.ManualIPCheck) (migration.ManualStopReport, error) {
	var empty, report migration.ManualStopReport
	err := withRunningManualStop(ctx, id, func(read func() (migration.ServicePIDs104, error), check func() error) error {
		var err error
		if tags == nil {
			report, err = migration.InspectManualStop(id, read, check)
		} else {
			report, err = migration.InspectManualRuntime(id, read, check, refs, tags)
		}
		return err
	})
	if err != nil {
		return empty, err
	}
	return report, nil
}
