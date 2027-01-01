package profilecmd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"os"
	"time"

	"github.com/wellboard/wellboard/internal/migration"
	"golang.org/x/sys/unix"
)

const manualResumeInstallCommand = "migrate-manual-resume-install"
const manualResumeConsent = "--confirm-resume-install="

type manualResumeResult struct {
	ID                string `json:"backup_id,omitempty"`
	Error             string `json:"error,omitempty"`
	InventoryOnly     bool   `json:"inventory_only"`
	Installed         bool   `json:"installed"`
	InstallAuthorized bool   `json:"install_authorized"`
	RouterVerified    bool   `json:"router_verified"`
	LANVerified       bool   `json:"lan_verified"`
	ExitsVerified     bool   `json:"exits_verified"`
	RPCVerified       bool   `json:"rpc_verified"`
}

func manualResumeInstallCLI(args []string, out io.Writer, run func(migration.ManualInstallInput, netip.Addr, bool) error) int {
	if out == nil {
		return 1
	}
	reply := manualResumeResult{Error: "invalid"}
	if len(args) == 8 && run != nil {
		preview := args[7] == "--check-only"
		input, gateway, valid := parseManualSwitchFields(args[:7])
		if valid && (preview || args[7] == manualResumeConsent+input.ID) {
			reply.InventoryOnly = preview
			err := run(input, gateway, !preview)
			switch {
			case err == nil:
				reply.Error, reply.ID = "", input.ID
				reply.Installed, reply.InstallAuthorized = !preview, !preview
				reply.RouterVerified, reply.LANVerified = true, true
				reply.ExitsVerified, reply.RPCVerified = true, true
			case errors.Is(err, migration.ErrSnapshotPublished):
				reply.Error = "install_state_uncertain"
			case errors.Is(err, errManualBusy), errors.Is(err, migration.ErrRollbackExists):
				reply.Error = "busy"
			case errors.Is(err, errManualExitUnavailable):
				reply.Error = "vpn_exit_unverified"
			case errors.Is(err, errManualInternet):
				reply.Error = "connectivity_unverified"
			case errors.Is(err, errManualNetwork):
				reply.Error = "network_changed"
			case errors.Is(err, migration.ErrManualTreeChanged):
				reply.Error = "profile_changed"
			case errors.Is(err, migration.ErrAPKKit), errors.Is(err, migration.ErrAPKInventory), errors.Is(err, migration.ErrAPKConfigConflict):
				reply.Error = "inventory_unverified"
			default:
				reply.Error = "resume_unverified"
			}
		}
	}
	if json.NewEncoder(out).Encode(reply) != nil || reply.Error != "" {
		return 1
	}
	return 0
}

func resumeKeepLocks(runDir, lockDir, jobs string, ready func() error, work func(func() error) error) error {
	outer := serviceLocks104{}
	defer outer.close()
	const watch = "wellboard-manual-stop-watch"
	if err := outer.acquire(lockDir, watch); err != nil {
		return errManualBusy
	}
	setup, err := setupLock(jobs)
	if err != nil {
		return errManualBusy
	}
	defer setup.Close()
	return guardedManualRecovery(runDir, lockDir, func() error {
		if _, err := trialLockInfo(outer[watch]); err != nil {
			return errManualBusy
		}
		if _, err := trialLockInfo(setup); err != nil {
			return errManualBusy
		}
		return ready()
	}, work)
}

func executeManualResumeInstall(input migration.ManualInstallInput, gateway netip.Addr, commit bool) error {
	if os.Geteuid() != 0 || os.Getuid() != 0 || os.Getgid() != os.Getegid() || !manualRouterNamespace() || !manualPeerFilesOK() {
		return errSetupConflict
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	ns, err := os.OpenFile(manualPeerPath, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return errManualInternet
	}
	defer ns.Close()
	ready := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return cleanUCI104()
	}
	published := false
	err = resumeKeepLocks("/var/run", "/var/lock", setupJobs, ready, func(check func() error) error {
		if err := migration.CheckSwapTool104(); err != nil {
			return err
		}
		peer, err := readManualReturnPeer(ctx, gateway, ns)
		if err != nil {
			return errManualInternet
		}
		var pin trialRuntimePin
		defer pin.close()
		read := func() (active104, error) {
			return pin.inspect(trialRuntimeDir, func() (active104, error) { return readTrialRuntime(ctx) })
		}
		want, err := read()
		if err != nil || pin.invalid || !trialStagesAbsent(pin.dir) || want.revision != 1 || want.manager == want.core {
			return errSetupConflict
		}
		plan, err := trialNetworkPlan(ctx, gateway)
		if err != nil || plan == "" {
			return errManualNetwork
		}
		stable := func() error {
			if err := check(); err != nil {
				return err
			}
			if got, err := read(); err != nil || pin.invalid || got != want || !trialStagesAbsent(pin.dir) {
				return errSetupConflict
			}
			if got, err := readManualReturnPeer(ctx, gateway, ns); err != nil || got != peer {
				return errManualInternet
			}
			if got, err := trialNetworkPlan(ctx, gateway); err != nil || got != plan {
				return errManualNetwork
			}
			return check()
		}
		probe := func() error {
			paths := func() error {
				return checkTrialActivePaths(ctx, func(c context.Context) (string, error) {
					return trialNetworkPlan(c, gateway)
				}, manualRouterInternet, func(c context.Context) error { return probeManualPeer(c, gateway) })
			}
			return checkResumeProbes(stable, paths, func() error { return probeManualPrimaryExits(ctx, want) }, func() error {
				return manualInstalledRPC(ctx, false, check)
			})
		}
		if err := migration.ResumeManualInstall(input, want.digest, stable, probe, commit); err != nil {
			return err
		}
		if commit {
			published = true
			if sha, err := migration.ManualInstalledSHA(input.ID); err != nil || sha != want.digest {
				return migration.ErrSnapshotPublished
			}
			if err := manualInstalledRPC(ctx, false, check); err != nil {
				return err
			}
		}
		return stable()
	})
	if published && err != nil {
		return errors.Join(migration.ErrSnapshotPublished, err)
	}
	return err
}

func checkResumeProbes(stable, paths, exits, rpc func() error) error {
	for _, check := range []func() error{stable, paths, stable, exits, stable, rpc, stable} {
		if check == nil {
			return errSetupConflict
		}
		if err := check(); err != nil {
			return err
		}
	}
	return nil
}
