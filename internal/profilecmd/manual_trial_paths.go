package profilecmd

import (
	"context"
	"net/netip"
	"os"
	"time"

	"github.com/wellboard/wellboard/internal/migration"
	"github.com/wellboard/wellboard/internal/store"
)

func checkTrialBeforeStop(ctx context.Context, want migration.ServicePIDs104, stable func() error, read func(context.Context) (migration.ServicePIDs104, error), router, lan func(context.Context) error) error {
	plan, err := want.ManualPlan()
	if err != nil || !plan.Nikki || stable == nil || read == nil {
		return errSetupConflict
	}
	guard := func() error {
		if err := stable(); err != nil {
			return err
		}
		return checkManualResumeLAN(ctx, plan)
	}
	return checkManualPaths(ctx, plan, guard, func() (migration.ServicePIDs104, error) {
		current, err := read(ctx)
		if err != nil || current != want {
			return current, errSetupConflict
		}
		return current, nil
	}, router, lan)
}

func trialNetworkPlan(ctx context.Context, gateway netip.Addr) (string, error) {
	if !manualRouterNamespace() || migration.CheckTrialUCI(false) != nil {
		return "", errSetupConflict
	}
	peer, err := readManualPeer(ctx, gateway)
	if err != nil {
		return "", err
	}
	plan, err := os.ReadFile("/var/run/wellboard-net/current")
	if err != nil || len(plan) > 1<<20 {
		return "", errSetupConflict
	}
	journal, err := (store.Vault{Root: "/etc/wellboard/profiles"}).Read()
	if err != nil || len(journal.History) != 1 || journal.History[0].Revision != 1 {
		return "", errSetupConflict
	}
	run := func(path string, args ...string) ([]byte, error) {
		return trialCommand(ctx, path, args...).Output()
	}
	status, err := run("/usr/share/wellboard/network", "status")
	if err != nil || activeNetwork104(status, plan, journal, peer.bridge, run) != nil {
		return "", errManualNetwork
	}
	return store.Digest(plan), ctx.Err()
}

func checkTrialActivePaths(ctx context.Context, inspect func(context.Context) (string, error), router, lan func(context.Context) error) error {
	if ctx == nil || ctx.Err() != nil || inspect == nil || router == nil || lan == nil {
		return errSetupConflict
	}
	plan, err := inspect(ctx)
	if err != nil || plan == "" {
		return atSwitchStep("plan_before", errManualNetwork)
	}
	for i, probe := range []func(context.Context) error{router, lan} {
		if err := ctx.Err(); err != nil {
			return err
		}
		window, cancel := context.WithTimeout(ctx, 12*time.Second)
		failed := probe(window) != nil || window.Err() != nil
		cancel()
		if failed {
			return failedPath(i)
		}
	}
	if after, err := inspect(ctx); err != nil || after != plan {
		return atSwitchStep("plan_after", errManualNetwork)
	}
	return ctx.Err()
}
