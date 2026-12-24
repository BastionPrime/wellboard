package profilecmd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/wellboard/wellboard/internal/migration"
	"golang.org/x/sys/unix"
)

const (
	manualReturnInstalledCommand = "migrate-manual-return-installed"
	manualReturnConsent          = "--confirm-return-to-nikki="
	watchReturnCommand           = "migrate-manual-watch-return"
	returnPrepareLimit           = 5 * time.Minute
)

func manualReturnInstalledCLI(args []string, out io.Writer, run func(context.Context, string, netip.Addr) error) int {
	if len(args) != 3 || args[2] != manualReturnConsent+args[0] {
		return manualConfirmCLI(nil, out, nil)
	}
	return manualReturnCLI(args[:2], out, run, returnPrepareLimit+manualRecoveryLimit+4*time.Minute)
}

func returnInstalledManual(ctx context.Context, id string, gateway netip.Addr) error {
	if ctx == nil || ctx.Err() != nil || !validWatchID(id) || !gateway.Is4() || !gateway.IsPrivate() || !manualRouterNamespace() || os.Getegid() != os.Getgid() {
		return errSetupConflict
	}
	watch, err := startManualWatchChild(id, watchReturnCommand, id, gateway.String(), manualReturnConsent+id)
	if err != nil {
		return err
	}
	watch.Close()
	return finishInstalledReturn(ctx, func(ctx context.Context) error { return waitManualWatch(ctx, watch.done) }, func(ctx context.Context) error {
		return confirmManualReturn(ctx, id, gateway)
	})
}

func finishInstalledReturn(ctx context.Context, wait, confirm func(context.Context) error) error {
	if ctx == nil || ctx.Err() != nil || wait == nil || confirm == nil {
		return errSetupConflict
	}
	if err := wait(ctx); err != errManualAwaitingProbes {
		if err == nil || errors.Is(err, errManualInstalled) {
			return errSetupConflict
		}
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	probe, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	if err := confirm(probe); err != nil {
		return err
	}
	return probe.Err()
}

func runReturnWatcher(id, rawGateway string) error {
	gateway, err := netip.ParseAddr(rawGateway)
	if err != nil || !gateway.Is4() || !gateway.IsPrivate() || !manualRouterNamespace() || os.Getgid() != os.Getegid() {
		return errSetupConflict
	}
	conn, err := manualWatchSocket(id)
	if err != nil {
		return err
	}
	defer conn.Close()
	parent := os.Getppid()
	caller, err := os.Stat("/proc/" + strconv.Itoa(parent) + "/exe")
	self, e := os.Stat("/proc/self/exe")
	if parent <= 1 || err != nil || e != nil || !os.SameFile(caller, self) || os.Getppid() != parent {
		return errSetupConflict
	}
	lock := serviceLocks104{}
	defer lock.close()
	if err := lock.acquire("/var/lock", "wellboard-manual-stop-watch"); err != nil {
		return err
	}
	return acceptInstalledReturn(conn, id, func() error { return restoreManualInstall(id, gateway) })
}

// The detached child owns the actual return, including service recovery, even
// if the interactive session is lost after the matching authorization frame.
func acceptInstalledReturn(conn net.Conn, id string, run func() error) error {
	if conn == nil || !validWatchID(id) || run == nil {
		return errSetupConflict
	}
	defer conn.Close()
	if conn.SetDeadline(time.Now().Add(5*time.Second)) != nil {
		return errSetupConflict
	}
	var frame [32]byte
	if _, err := io.ReadFull(conn, frame[:]); err != nil || string(frame[:]) != id {
		return errSetupConflict
	}
	if n, err := conn.Write(frame[:]); err != nil || n != len(frame) {
		return errSetupConflict
	}
	return run()
}

// S18 can install the early guard on reboot even when the Core link is gone.
// A cold retry cannot authorize stopping any running process.
func coldReturnIdle(ctx context.Context) error {
	if ctx == nil || ctx.Err() != nil || !manualRouterNamespace() || manualExecutablesIdle("/proc") != nil {
		return errSetupConflict
	}
	pids, err := trialCommand(ctx, "/bin/pidof", "wellboard", "wellboard-core", "mihomo", "nikki-mihomo").Output()
	var exit *exec.ExitError
	if len(pids) != 0 || !errors.As(err, &exit) || exit.ExitCode() != 1 {
		return errSetupConflict
	}
	for _, name := range []string{"wellboard-core", "wellboard", "nikki"} {
		raw, err := trialServiceList(ctx, name)
		if err != nil || !idleService104(name, raw) {
			return errSetupConflict
		}
	}
	for _, path := range []string{trialRuntimeDir + "/core.sock", trialRuntimeDir + "/manager.sock", trialRuntimeDir + "/manager.ready", "/var/run/nikki/started.flag", "/var/run/nikki/bridge_nf_call_iptables.flag", "/var/run/nikki/bridge_nf_call_ip6tables.flag"} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			return errSetupConflict
		}
	}
	return waitForTrialCleanup(trialRuntimeDir, func() error { return errSetupConflict })
}

func coldReturnNetwork(dir string, run firewallRun104) error {
	const nft = "/usr/sbin/nft"
	tables, err := run(nft, "list", "tables")
	if err != nil {
		return errSetupConflict
	}
	guard, fw := false, false
	for _, line := range strings.Split(strings.TrimSpace(string(tables)), "\n") {
		f := strings.Fields(line)
		if len(f) != 3 || f[0] != "table" || f[2] == "nikki" {
			return errSetupConflict
		}
		switch f[2] {
		case "fw4":
			if fw || f[1] != "inet" {
				return errSetupConflict
			}
			fw = true
		case "wellboard":
			if guard || f[1] != "inet" {
				return errSetupConflict
			}
			guard = true
		}
	}
	if !fw {
		return errSetupConflict
	}
	// The early guard does not install policy routes. Reject any unowned
	// protocol-196 records before vpn_off can attempt to remove them.
	for _, family := range []string{"-4", "-6"} {
		for _, args := range [][]string{{family, "-N", "rule", "show"}, {family, "-N", "route", "show", "table", "all"}} {
			raw, err := run("/sbin/ip", args...)
			if err != nil {
				return errSetupConflict
			}
			fields := strings.Fields(string(raw))
			for i, field := range fields {
				if field == "proto" && (i+1 == len(fields) || fields[i+1] == "196") {
					return errSetupConflict
				}
			}
		}
	}
	base, err := os.OpenFile(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		if !guard && os.IsNotExist(err) {
			return nil
		}
		return errSetupConflict
	}
	defer base.Close()
	if !trustedTrialDir(base) || !keepStartAbsent(base, "applied") {
		return errSetupConflict
	}
	if !guard {
		if keepStartAbsent(base, "phase") && keepStartAbsent(base, "current") && keepStartAbsent(base, "snapshot") {
			return nil
		}
		return errSetupConflict
	}
	match := func(name string, want []byte) bool {
		var f keepStartFile
		opened := f.open(base, name, 1<<20)
		if f.file != nil {
			defer f.file.Close()
		}
		if !opened {
			return false
		}
		raw, err := f.read()
		return err == nil && bytes.Equal(raw, want) && f.matches(base)
	}
	if !match("phase", []byte("guard\n")) {
		return errSetupConflict
	}
	rules, err := run(nft, "-t", "-s", "-nn", "list", "table", "inet", "wellboard")
	if err != nil || !bytes.Contains(rules, []byte(`comment "wellboard:network:v1"`)) || !match("snapshot", rules) {
		return errSetupConflict
	}
	const lib = "/usr/share/wellboard"
	plan, err := run("/usr/bin/jq", "-L", lib, "-e", "--slurpfile", "site", "/etc/wellboard/network-site.json", "-f", lib+"/plan.jq", "/etc/wellboard/network.json")
	if err != nil || !match("current", plan) || !trustedTrialDir(base) {
		return errSetupConflict
	}
	return nil
}

func finishColdReturn(idle, marker func() error, uci func(bool) error, disable func(func() error) error, off func() error) error {
	if idle == nil || marker == nil || uci == nil || disable == nil || off == nil {
		return errSetupConflict
	}
	committed := uci(false) != nil
	authorize := func() error {
		if err := idle(); err != nil {
			return err
		}
		if err := marker(); err != nil {
			return err
		}
		return uci(committed)
	}
	if err := authorize(); err != nil {
		return err
	}
	if err := disable(authorize); err != nil {
		return err
	}
	committed = true
	if err := authorize(); err != nil {
		return err
	}
	if err := off(); err != nil {
		return err
	}
	return authorize()
}

func restoreManualInstall(id string, gateway netip.Addr) error {
	ctx, cancel := context.WithTimeout(context.Background(), returnPrepareLimit)
	defer cancel()
	var watch *migration.ManualStopWatch
	ready := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return cleanUCI104()
	}
	err := lockedManualRecovery("/var/run", "/var/lock", ready, func(locks serviceLocks104, check func() error) error {
		if err := migration.CheckSwapTool104(); err != nil {
			return err
		}
		if !manualPeerFilesOK() {
			return errSetupConflict
		}
		if _, err := readManualPeer(ctx, gateway); err != nil {
			return err
		}
		if err := waitForTrialCleanup(trialRuntimeDir, check); err != nil {
			return err
		}
		live, err := readTrialRuntime(ctx)
		if err == nil {
			if live.revision != 1 || len(live.digest) != 64 {
				return errSetupConflict
			}
			watch, err = migration.BeginManualInstalledReturn(id, check, live.digest)
			return err
		}
		idle := func() error {
			if err := check(); err != nil {
				return err
			}
			return coldReturnIdle(ctx)
		}
		watch, err = migration.ResumeManualInstalledReturn(id, idle)
		if err != nil {
			return err
		}
		if !watch.Armed() {
			return errSetupConflict
		}
		checkNetwork := func() error {
			if err := idle(); err != nil {
				return err
			}
			return coldReturnNetwork("/var/run/wellboard-net", func(path string, args ...string) ([]byte, error) {
				return trialCommand(ctx, path, args...).Output()
			})
		}
		return finishColdReturn(checkNetwork, func() error { return watch.CheckTrialMarker(id) }, migration.CheckTrialUCI,
			func(guard func() error) error { return locks.disableTrial(ctx, guard) }, trialOffVerified)
	})
	if err != nil {
		return err
	}
	if watch == nil || !watch.Armed() {
		return errSetupConflict
	}
	if err := recoverManualStop(id, watch); err != errManualAwaitingProbes {
		return err
	}
	return finishManualRPCRecovery(id)
}
