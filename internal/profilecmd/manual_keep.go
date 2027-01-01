package profilecmd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"time"

	"github.com/wellboard/wellboard/internal/coreclient"
	"github.com/wellboard/wellboard/internal/migration"
)

const (
	manualKeepConsent        = "--confirm-permanent-switch="
	watchKeepCommand         = "migrate-manual-watch-install"
	manualWatchInstalledExit = 4
)

var errManualInstalled = errors.New("permanent switch confirmed by watcher")
var errManualExitUnavailable = errors.New("VPN exit verification failed")

func manualInstallCLI(args []string, out io.Writer, run func(migration.ManualInstallInput, netip.Addr) manualTrialResult) int {
	if out == nil {
		return 1
	}
	input, gateway, ok := parseManualSwitch(args, manualKeepConsent)
	result := manualTrialResult{Error: "invalid"}
	if ok && run != nil {
		result = run(input, gateway)
	}
	success := ok && result.Error == "" && result.InstallAuthorized && result.BeforeVerified && result.TrialVerified && !result.ReturnVerified
	result.ID = ""
	if success {
		result.ID = input.ID
	} else if result.Error == "" || result.InstallAuthorized {
		result = manualTrialResult{Error: "install_state_uncertain"}
	}
	response := struct {
		manualTrialResult
		Installed bool `json:"installed"`
	}{result, success}
	if json.NewEncoder(out).Encode(response) != nil || !success {
		return 1
	}
	return 0
}

func executeManualInstall(input migration.ManualInstallInput, gateway netip.Addr) manualTrialResult {
	return executeManualSwitch(input, gateway, true)
}

func finishManualInstall(result manualTrialResult, trialErr error, wait, confirm func(context.Context) error) manualTrialResult {
	ctx, cancel := context.WithTimeout(context.Background(), manualRecoveryLimit+30*time.Second)
	defer cancel()
	outcome := wait(ctx)
	if ctx.Err() != nil {
		outcome = ctx.Err()
	}
	if outcome == errManualInstalled {
		if trialErr != nil || !result.BeforeVerified || !result.TrialVerified || result.ReturnVerified || result.Error != "" {
			return manualTrialResult{Error: "install_state_uncertain", SwitchFailure: switchFailure(result.BeforeVerified, trialErr)}
		}
		result.InstallAuthorized = true
		return result
	}
	if result.BeforeVerified && outcome != errManualAwaitingProbes {
		result.Error = "install_state_uncertain"
		return result.failedReturn(trialErr, "watcher")
	}
	result = finishManualTrial(result, trialErr, func(context.Context) error { return outcome }, confirm)
	if result.ReturnVerified {
		switch {
		case errors.Is(trialErr, errManualExitUnavailable):
			result.Error = "vpn_exit_unverified"
		case result.TrialVerified:
			result.Error = "install_rolled_back"
		}
	}
	return result
}

func promoteManual(ctx context.Context, input migration.ManualInstallInput, gateway netip.Addr, token string, want active104, check func() error, identity func(bool) (string, error)) error {
	if !validWatchID(token) || want.revision != 1 || want.manager <= 1 || want.core <= 1 || want.manager == want.core || check == nil || identity == nil {
		return errSetupConflict
	}
	start, err := openManualKeepStart(ctx, token)
	if err != nil {
		return err
	}
	defer start.close()
	plan, err := trialNetworkPlan(ctx, gateway)
	if err != nil || plan == "" {
		return errManualNetwork
	}
	stable := func() error {
		if err := check(); err != nil {
			return err
		}
		sha, err := identity(true)
		if err != nil || sha != want.digest {
			return errSetupConflict
		}
		live, err := readTrialRuntime(ctx)
		if err != nil || live != want {
			return errSetupConflict
		}
		if got, err := trialNetworkPlan(ctx, gateway); err != nil || got != plan {
			return errManualNetwork
		}
		return check()
	}
	if err := stable(); err != nil {
		return err
	}
	if err := probeManualPrimaryExits(ctx, want); err != nil {
		return err
	}
	if err := stable(); err != nil {
		return err
	}
	if err := manualInstalledRPC(ctx, true, check); err != nil {
		return err
	}
	return migration.PublishManualInstall(input, check, func() error {
		if err := stable(); err != nil {
			return err
		}
		return start.disarm()
	}, start.commit)
}

func probeManualPrimaryExits(ctx context.Context, want active104) error {
	client := coreclient.NewWithPeerCheck(trialRuntimeDir+"/core.sock", func(c *net.UnixConn) error {
		pid, err := trialSocketPID(c)
		if err != nil || pid != want.core {
			return errSetupConflict
		}
		return nil
	})
	if err := client.ProbeExits(ctx, want.revision); err != nil {
		return errManualExitUnavailable
	}
	return nil
}

func manualVerifyInstalledCLI(args []string, out io.Writer, verify func(string, netip.Addr) error) int {
	if out == nil {
		return 1
	}
	if len(args) == 2 && validWatchID(args[0]) && verify != nil {
		addr, err := netip.ParseAddr(args[1])
		if err == nil && addr.Is4() && addr.IsPrivate() && verify(args[0], addr) == nil {
			if json.NewEncoder(out).Encode(map[string]any{"backup_id": args[0], "installed": true, "router_verified": true, "lan_verified": true, "install_authorized": false}) == nil {
				return 0
			}
			return 1
		}
	}
	_ = json.NewEncoder(out).Encode(map[string]any{"error": "installed_unverified", "install_authorized": false})
	return 1
}

func verifyManualInstalled(id string, gateway netip.Addr) error {
	if !manualRouterNamespace() || !validWatchID(id) || os.Getuid() != 0 || os.Geteuid() != 0 || os.Getgid() != os.Getegid() {
		return errSetupConflict
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	return lockedManualRecovery("/var/run", "/var/lock", cleanUCI104, func(_ serviceLocks104, check func() error) error {
		guard := func(c context.Context) error {
			if c.Err() != nil {
				return c.Err()
			}
			return check()
		}
		identity := func(bool) (string, error) { return migration.ManualInstalledSHA(id) }
		if err := manualInstalledRPC(ctx, false, check); err != nil {
			return err
		}
		return runManualTrialProbe(ctx, manualTrialProbeLimit, guard, identity, readTrialRuntime, func(c context.Context) error {
			return checkTrialActivePaths(c, func(window context.Context) (string, error) { return trialNetworkPlan(window, gateway) }, manualRouterInternet, func(window context.Context) error { return probeManualPeer(window, gateway) })
		})
	})
}
