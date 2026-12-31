package profilecmd

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/wellboard/wellboard/internal/lan"
	"github.com/wellboard/wellboard/internal/migration"
	"github.com/wellboard/wellboard/internal/model"
)

var errManualBusy = errors.New("manual recovery lock unavailable")
var errManualActive = errors.New("manual recovery requires stopped services and clean firewall")

func withManualRecoveryLocks(runDir, lockDir string, stopped, action func() error) error {
	if stopped == nil || action == nil {
		return errSetupConflict
	}
	return guardedManualRecovery(runDir, lockDir, stopped, func(func() error) error { return action() })
}

func guardedManualRecovery(runDir, lockDir string, stopped func() error, action func(func() error) error) error {
	if stopped == nil || action == nil {
		return errSetupConflict
	}
	return lockedManualRecovery(runDir, lockDir, stopped, func(_ serviceLocks104, check func() error) error { return action(check) })
}

func lockedManualRecovery(runDir, lockDir string, ready func() error, action func(serviceLocks104, func() error) error) error {
	if ready == nil || action == nil {
		return errSetupConflict
	}
	locks := serviceLocks104{}
	defer locks.close()
	if err := locks.acquire(runDir, "wellboard-install"); err != nil {
		return errors.Join(errManualBusy, err)
	}
	for _, name := range []string{"wellboard-migration104", "procd_wellboard", "procd_wellboard-core", "procd_nikki"} {
		if err := locks.acquire(lockDir, name); err != nil {
			return errors.Join(errManualBusy, err)
		}
	}
	check := func() error {
		if err := ready(); err != nil {
			return errors.Join(errManualActive, err)
		}
		if len(locks) != 5 {
			return errSetupConflict
		}
		for _, f := range locks {
			held, err := f.Stat()
			if err != nil {
				return errSetupConflict
			}
			current, err := os.Lstat(f.Name())
			if err != nil || !os.SameFile(held, current) {
				return errSetupConflict
			}
		}
		return nil
	}
	if err := check(); err != nil {
		return err
	}
	if err := action(locks, check); err != nil {
		return err
	}
	return check()
}

func manualRecoveryPreflight(keyDir string) (migration.ManualJournalReport, error) {
	var report migration.ManualJournalReport
	if os.Geteuid() != 0 || os.Getuid() != 0 {
		return report, errSetupConflict
	}
	err := withManualRecoveryLocks("/var/run", "/var/lock", manualServicesStopped, func() error {
		var err error
		report, err = migration.InspectManualJournal(keyDir)
		if err != nil {
			return err
		}
		return migration.CheckSwapTool104()
	})
	if err != nil {
		return migration.ManualJournalReport{}, err
	}
	return report, nil
}

func manualPreflightCode(err error) string {
	switch {
	case errors.Is(err, errManualBusy):
		return "busy"
	case errors.Is(err, errManualActive):
		return "services_or_firewall_not_clean"
	case errors.Is(err, migration.ErrAPKSolver):
		return "apk_unsupported"
	default:
		return "invalid_recovery_inventory"
	}
}

func manualInstallFailure(err error) (code, reason string) {
	switch {
	case errors.Is(err, errManualBusy):
		return "busy", ""
	case errors.Is(err, migration.ErrManualRefreshInterrupted):
		return "backup_refresh_incomplete", ""
	case errors.Is(err, migration.ErrRollbackExists):
		return "recovery_pending", ""
	case errors.Is(err, migration.ErrAPKSolver):
		return "apk_unsupported", ""
	case errors.Is(err, migration.ErrAPKKit):
		return "invalid_package_kit", ""
	case errors.Is(err, migration.ErrNikkiRules104):
		return "invalid_import_routes", ""
	case errors.Is(err, migration.ErrNikkiSources104):
		return "invalid_import_sources", ""
	case errors.Is(err, errManualNetwork):
		return "network_unavailable_or_changed", ""
	case errors.Is(err, migration.ErrUpgradeSpace104):
		return "backup_space_unavailable", ""
	case errors.Is(err, migration.ErrManualStopArchive):
		return "archive_unverified", ""
	case errors.Is(err, migration.ErrManualUCIChanged):
		return "backup_source_changed", "uci_changed"
	case errors.Is(err, migration.ErrManualCacheChanged):
		return "backup_source_changed", "nikki_cache_only"
	case errors.Is(err, migration.ErrManualTreeChanged):
		return "backup_source_changed", "data_changed"
	default:
		return "invalid_install_inventory", ""
	}
}

func manualBackup(expected string) (migration.ManualBackupReport, error) {
	var report migration.ManualBackupReport
	if os.Getuid() != 0 || os.Geteuid() != 0 {
		return report, errSetupConflict
	}
	err := guardedManualRecovery("/var/run", "/var/lock", cleanUCI104, func(check func() error) error {
		var err error
		if expected == "" {
			report, err = migration.PrepareManualBackup(runningServices104, check)
		} else {
			report, err = migration.RefreshManualBackup(expected, runningServices104, check)
		}
		return err
	})
	if err != nil {
		if report.ID != "" {
			return migration.ManualBackupReport{ID: report.ID}, migration.ErrManualBackupUnconfirmed
		}
		return migration.ManualBackupReport{}, err
	}
	return report, nil
}

type manualCompileStats struct {
	Phase         string `json:"phase"`
	TimedOut      bool   `json:"timed_out"`
	Elapsed       int64  `json:"elapsed_ms"`
	Categories    int64  `json:"category_ms"`
	Profile       int64  `json:"profile_ms"`
	Sources       int64  `json:"sources_ms"`
	Routing       int64  `json:"routing_ms"`
	ProxyPins     int64  `json:"proxy_pins_ms"`
	Artifact      int64  `json:"artifact_ms"`
	RuleCheck     int64  `json:"rule_check_ms"`
	Write         int64  `json:"write_ms"`
	Network       int64  `json:"network_ms"`
	Subscriptions int    `json:"subscriptions"`
	Servers       int    `json:"servers"`
	Rules         int    `json:"rules"`
}

func manualInstallPreflight(id, backup, programSHA, controllerSHA, kit, candidate string, stats *manualCompileStats) (migration.ManualProjection, error) {
	var summary migration.ManualProjection
	if os.Getuid() != 0 || os.Geteuid() != 0 {
		return summary, errSetupConflict
	}
	err := guardedManualRecovery("/var/run", "/var/lock", cleanUCI104, func(check func() error) error {
		if err := migration.CheckSwapTool104(); err != nil {
			return err
		}
		network := manualNetwork{inspect: inspectManualTopology, stats: stats}
		projection, err := migration.InspectManualInstall(id, backup, programSHA, controllerSHA, kit, candidate, runningServices104, check, network.compile)
		if err != nil {
			return err
		}
		if err := network.verify(context.Background()); err != nil {
			return err
		}
		summary = projection
		return nil
	})
	if err != nil {
		return migration.ManualProjection{}, err
	}
	return summary, nil
}

var errManualNetwork = errors.New("manual migration network unavailable or changed")

type manualNetwork struct {
	inspect  func(context.Context) (setupPreview, error)
	verified *setupPreview
	stats    *manualCompileStats
}

func (n *manualNetwork) verify(parent context.Context) error {
	if n == nil || n.inspect == nil || n.verified == nil || parent == nil {
		return errManualNetwork
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	now, err := n.inspect(ctx)
	if err != nil || ctx.Err() != nil || now != *n.verified {
		return errManualNetwork
	}
	return nil
}

func (n *manualNetwork) compile(stage, geoDir string, p model.Profile) error {
	if n == nil || n.inspect == nil || n.verified != nil {
		return errManualNetwork
	}
	var first *setupPreview
	inspect := func(ctx context.Context) (setupPreview, error) {
		now, err := n.inspect(ctx)
		if err != nil || now.WAN2 != "" && !now.mwan || first != nil && *first != now {
			return setupPreview{}, errManualNetwork
		}
		if first == nil {
			first = &now
		}
		return now, nil
	}
	h := helper{leases: lan.LeaseFile}
	// The candidate's network executable isn't installed yet. Write the plan in
	// private tmpfs; its live network check is a separate post-install step.
	prepare := h.prepareTimedProfile(func(dest string, profile model.Profile) error { return stageCategories104(geoDir, dest, profile) }, inspect, func(ctx context.Context, _ string) error { return ctx.Err() }, nil, n.stats, manualProfileWindows())
	if err := prepare(stage, p); err != nil {
		if errors.Is(err, errSetupConflict) {
			return errManualNetwork
		}
		return err
	}
	n.verified = first
	return nil
}

func (n *manualNetwork) installed(stage, geoDir string, p model.Profile) error {
	return n.checkInstalled(stage, geoDir, p, inspectSetup, checkInitialNetwork)
}

func (n *manualNetwork) checkInstalled(stage, geoDir string, p model.Profile, setup func(context.Context) (setupPreview, error), check func(context.Context, string) error) error {
	if n == nil || n.verified == nil || setup == nil || check == nil {
		return errManualNetwork
	}
	inspect := func(ctx context.Context) (setupPreview, error) {
		current, err := setup(ctx)
		if err != nil {
			return setupPreview{}, errManualNetwork
		}
		expected := *n.verified
		expected.links = [3]int{}
		expected.defaults = [2]manualDefault{}
		if current != expected || n.verify(ctx) != nil {
			return setupPreview{}, errManualNetwork
		}
		return current, nil
	}
	h := helper{leases: lan.LeaseFile}
	var capture trialCapture
	prepare := h.prepareTimedProfile(func(dest string, profile model.Profile) error { return stageCategories104(geoDir, dest, profile) }, inspect, check, &capture, n.stats, manualProfileWindows())
	if err := prepare(stage, p); err != nil {
		return err
	}
	if err := migration.RecordTrialSources(stage, capture.pins); err != nil {
		return err
	}
	return migration.RecordTrialCore(stage, capture.coreSHA)
}
