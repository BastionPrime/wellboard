package profilecmd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"time"

	"github.com/wellboard/wellboard/internal/migration"
)

const (
	manualCheckAbortCommand   = "migrate-manual-check-stopped-return"
	manualConfirmAbortCommand = "migrate-manual-confirm-stopped-return"
	manualAbortConsent        = "--confirm-restored-services="
)

func manualAbortCLI(args []string, out io.Writer, commit bool, run func(context.Context, string, netip.Addr, string, bool) error) int {
	if out == nil {
		return 1
	}
	fail := func(code string) int {
		_ = json.NewEncoder(out).Encode(map[string]any{"error": code, "return_verified": false, "install_authorized": false})
		return 1
	}
	if commit {
		if len(args) != 4 || args[3] != manualAbortConsent+args[0] {
			return fail("invalid")
		}
		args = args[:3]
	}
	if len(args) != 3 || run == nil {
		return fail("invalid")
	}
	refs := manualGeoReferences([]string{args[0], args[2]})
	gateway, err := netip.ParseAddr(args[1])
	if len(refs) != 1 || err != nil || !gateway.Is4() || !gateway.IsPrivate() {
		return fail("invalid")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	err = run(ctx, args[0], gateway, refs[0], commit)
	if err != nil || ctx.Err() != nil {
		switch {
		case errors.Is(err, migration.ErrSnapshotPublished) || commit && err == nil:
			return fail("return_state_uncertain")
		case errors.Is(err, errManualBusy), errors.Is(err, migration.ErrRollbackExists):
			return fail("busy")
		case errors.Is(err, errManualInternet):
			return fail("connectivity_unverified")
		case errors.Is(err, migration.ErrManualStopIdentity):
			return fail("identity_unverified")
		case errors.Is(err, migration.ErrManualStopServices):
			return fail("services_unverified")
		case errors.Is(err, migration.ErrManualTreeChanged):
			return fail("data_unstable")
		case errors.Is(err, migration.ErrManualUCIChanged):
			return fail("uci_unverified")
		default:
			return fail("return_unverified")
		}
	}
	if json.NewEncoder(out).Encode(map[string]bool{"paths_verified": true, "closed": commit, "return_verified": commit, "install_authorized": false}) != nil {
		return 1
	}
	return 0
}

func runManualAbort(ctx context.Context, id string, gateway netip.Addr, digest string, commit bool) error {
	if !gateway.Is4() || !gateway.IsPrivate() {
		return errSetupConflict
	}
	closed := false
	err := withRunningManualStop(ctx, id, func(read func() (migration.ServicePIDs104, error), check func() error) error {
		observe := func(want migration.ManualServicePlan, stable func() error) error {
			guard := func() error {
				if err := stable(); err != nil {
					return err
				}
				return checkManualResumeLAN(ctx, want)
			}
			return checkManualPaths(ctx, want, guard, read, manualRouterInternet, func(c context.Context) error {
				return probeManualPeer(c, gateway)
			})
		}
		err := migration.VerifyManualAbort(id, digest, read, check, runtimeIPTags, observe, commit)
		closed = err == nil && commit
		return err
	})
	if closed && (err != nil || ctx.Err() != nil) {
		return migration.ErrSnapshotPublished
	}
	return err
}
