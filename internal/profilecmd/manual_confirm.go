package profilecmd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"time"

	"github.com/wellboard/wellboard/internal/migration"
	"golang.org/x/sys/unix"
)

const manualConfirmCommand = "migrate-manual-confirm-return"
const manualPeerCommand = "migrate-manual-lan-worker"

// Only the separately built recovery helper carries the original package pins.
func ManualRecoveryCommand(args []string, out io.Writer) (int, bool) {
	if len(args) == 0 {
		return 0, false
	}
	switch args[0] {
	case "migrate-manual-pool":
		return manualPoolCLI(args[1:], out, executeManualPool), true
	case manualTrialCommand:
		return manualTrialCLI(args[1:], out, executeManualTrial), true
	case watchKeepCommand:
		if len(args) != 3 || args[2] != manualKeepConsent+args[1] {
			return 1, true
		}
		return manualWatchExit(runManualWatchFor(args[1], true)), true
	case "migrate-manual-install":
		return manualInstallCLI(args[1:], out, executeManualInstall), true
	case manualResumeInstallCommand:
		if migration.CandidateProbe104 == "" {
			return 0, false
		}
		return manualResumeInstallCLI(args[1:], out, executeManualResumeInstall), true
	case "migrate-manual-verify-installed":
		return manualVerifyInstalledCLI(args[1:], out, verifyManualInstalled), true
	case manualReturnInstalledCommand:
		return manualReturnInstalledCLI(args[1:], out, returnInstalledManual), true
	case watchReturnCommand:
		if len(args) != 4 || args[3] != manualReturnConsent+args[1] {
			return 1, true
		}
		return manualWatchExit(runReturnWatcher(args[1], args[2])), true
	case "migrate-manual-inspect-stop":
		return manualInspectStopCLI(args[1:], out, inspectManualStop), true
	case "migrate-manual-inspect-closed-stop":
		return manualInspectStopCLI(args[1:], out, inspectClosedStop), true
	case "migrate-manual-inspect-runtime":
		return manualRuntimeCLI(args[1:], out), true
	case manualCheckAbortCommand, manualConfirmAbortCommand:
		return manualAbortCLI(args[1:], out, args[0] == manualConfirmAbortCommand, runManualAbort), true
	case manualConfirmCommand:
		return manualConfirmCLI(args[1:], out, confirmManualReturn), true
	case manualPeerCommand:
		return manualPeerExit(runManualPeer(args[1:]), out), true
	default:
		return 0, false
	}
}

func manualConfirmCLI(args []string, out io.Writer, confirm func(context.Context, string, netip.Addr) error) int {
	return manualReturnCLI(args, out, confirm, 3*time.Minute)
}

func manualReturnCLI(args []string, out io.Writer, confirm func(context.Context, string, netip.Addr) error, limit time.Duration) int {
	if out == nil || limit <= 0 {
		return 1
	}
	fail := func(code string) int {
		_ = json.NewEncoder(out).Encode(map[string]any{"error": code, "return_verified": false, "install_authorized": false})
		return 1
	}
	if len(args) != 2 || !validWatchID(args[0]) || confirm == nil {
		return fail("invalid")
	}
	gateway, err := netip.ParseAddr(args[1])
	if err != nil || !gateway.Is4() || !gateway.IsPrivate() {
		return fail("invalid")
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	if err = confirm(ctx, args[0], gateway); err != nil || ctx.Err() != nil {
		switch {
		case errors.Is(err, migration.ErrSnapshotPublished):
			return fail("return_state_uncertain")
		case errors.Is(err, errManualBusy):
			return fail("busy")
		case errors.Is(err, errManualInternet):
			return fail("connectivity_unverified")
		default:
			return fail("return_unverified")
		}
	}
	if json.NewEncoder(out).Encode(map[string]any{"backup_id": args[0], "return_verified": true, "install_authorized": false}) != nil {
		return 1
	}
	return 0
}

func confirmTrialRuntime(runtime, etc, network string) bool {
	for _, path := range []string{filepath.Join(etc, migration.ManualStartupPending), filepath.Join(etc, "wellboard/.startup-pending"),
		filepath.Join(network, "phase"), filepath.Join(network, "current")} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	return trialRuntimeClear(runtime)
}

func confirmManualReturn(ctx context.Context, id string, gateway netip.Addr) error {
	if ctx == nil || ctx.Err() != nil || !validWatchID(id) || !gateway.Is4() || !gateway.IsPrivate() || os.Getuid() != 0 || os.Geteuid() != 0 || os.Getgid() != os.Getegid() {
		return errSetupConflict
	}
	ready := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !manualRouterNamespace() || !confirmTrialRuntime(trialRuntimeDir, "/etc", "/var/run/wellboard-net") {
			return errSetupConflict
		}
		if err := cleanUCI104(); err != nil {
			return err
		}
		return firewall104(false)
	}
	closed := false
	err := lockedManualRecovery("/var/run", "/var/lock", ready, func(_ serviceLocks104, check func() error) error {
		err := migration.ConfirmRestoredManual(id, check, func(want migration.ManualServicePlan, authorized func() error) error {
			if !want.Nikki {
				return errSetupConflict
			}
			info, err := migration.InspectManualJournal("/root/wb-recovery/wb-keys-" + id)
			if err != nil || info.PackagePhase != "original" || !info.InventoryOnly || info.InstallAuthorized {
				return errSetupConflict
			}
			guard := func() error {
				if err := authorized(); err != nil {
					return err
				}
				return checkManualResumeLAN(ctx, want)
			}
			if err := guard(); err != nil {
				return err
			}
			if !manualPeerFilesOK() {
				return errManualInternet
			}
			ns, err := os.OpenFile(manualPeerPath, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
			if err != nil {
				return errManualInternet
			}
			defer ns.Close()
			peer, err := readManualReturnPeer(ctx, gateway, ns)
			if err != nil {
				return errManualInternet
			}
			stable := func() error {
				if err := guard(); err != nil {
					return err
				}
				current, err := readManualReturnPeer(ctx, gateway, ns)
				if err != nil || current != peer {
					return errSetupConflict
				}
				return nil
			}
			return checkRestoredPaths(ctx, want, stable, func() (migration.ServicePIDs104, error) {
				return runningServicesContext104(ctx)
			}, manualRouterInternet, func(c context.Context) error {
				return probeManualPeer(c, gateway)
			}, 5*time.Second)
		})
		closed = err == nil
		return err
	})
	if closed && err != nil {
		// The lock post-check failed after the marker was committed.
		return migration.ErrSnapshotPublished
	}
	return err
}
