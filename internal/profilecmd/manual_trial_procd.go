package profilecmd

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/wellboard/wellboard/internal/coreclient"
	"golang.org/x/sys/unix"
)

const trialRuntimeDir = "/var/run/wellboard"

func trialCommand(ctx context.Context, path string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
	cmd.WaitDelay = time.Second
	return cmd
}

func readTrialRuntime(ctx context.Context) (active104, error) {
	if ctx == nil {
		return active104{}, errSetupConflict
	}
	ctx, cancel := context.WithTimeout(ctx, 22*time.Second)
	defer cancel()
	snapshot := func(ctx context.Context) (active104, error) {
		for _, name := range []string{"nikki", "wellboard"} {
			raw, err := trialServiceList(ctx, name)
			if err != nil || !idleService104(name, raw) {
				return active104{}, errors.Join(errSetupConflict, err, ctx.Err())
			}
		}
		out, err := trialCommand(ctx, "/bin/pidof", "mihomo", "nikki-mihomo").Output()
		var exit *exec.ExitError
		if len(out) != 0 || !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return active104{}, errors.Join(errSetupConflict, err, ctx.Err())
		}
		raw, err := trialServiceList(ctx, "wellboard-core")
		if err != nil {
			return active104{}, errors.Join(errSetupConflict, err, ctx.Err())
		}
		ready, err := readTrialReady(trialRuntimeDir + "/manager.ready")
		if err != nil {
			return active104{}, err
		}
		return activeProcesses104(raw, ready, sameProcess104)
	}
	return inspectTrialRuntime(ctx, trialRuntimeDir+"/core.sock", snapshot)
}

func trialServiceList(ctx context.Context, name string) ([]byte, error) {
	return trialCommand(ctx, "/bin/ubus", "-t", "2", "call", "service", "list", `{"name":"`+name+`"}`).Output()
}

func readTrialReady(path string) (string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	initial, err := f.Stat()
	if err != nil || !initial.Mode().IsRegular() {
		return "", errSetupConflict
	}
	raw, err := io.ReadAll(io.LimitReader(f, 33))
	current, statErr := os.Lstat(path)
	if err != nil || statErr != nil || len(raw) > 32 || !os.SameFile(initial, current) {
		return "", errSetupConflict
	}
	return string(raw), nil
}

func inspectTrialRuntime(ctx context.Context, socket string, snapshot func(context.Context) (active104, error)) (active104, error) {
	a, err := snapshot(ctx)
	if err != nil {
		return active104{}, err
	}
	initial, err := os.Lstat(socket)
	if err != nil || initial.Mode()&os.ModeSocket == 0 {
		return active104{}, errSetupConflict
	}
	checkPeer := func(conn *net.UnixConn) error {
		peer, err := trialSocketPID(conn)
		if err != nil || peer != a.core {
			return errors.Join(errSetupConflict, err, ctx.Err())
		}
		current, err := os.Lstat(socket)
		if err != nil || !os.SameFile(initial, current) {
			return errSetupConflict
		}
		return nil
	}
	manifest, err := coreclient.NewWithPeerCheck(socket, checkPeer).SettledManifest(ctx)
	if err != nil {
		return active104{}, err
	}
	if current, err := os.Lstat(socket); err != nil || !os.SameFile(initial, current) {
		return active104{}, errSetupConflict
	}
	if after, err := snapshot(ctx); err != nil || after != a {
		return active104{}, errors.Join(errSetupConflict, err, ctx.Err())
	}
	if err := ctx.Err(); err != nil {
		return active104{}, err
	}
	a.digest, a.revision = manifest.SHA256, manifest.Revision
	return a, nil
}

func trialSocketPID(conn *net.UnixConn) (int, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, err
	}
	var peer *unix.Ucred
	var peerErr error
	err = raw.Control(func(fd uintptr) {
		peer, peerErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	})
	if err != nil || peerErr != nil {
		return 0, errors.Join(err, peerErr)
	}
	if peer == nil || peer.Pid <= 1 {
		return 0, errSetupConflict
	}
	return int(peer.Pid), nil
}

var errTrialCommandFailed = errors.New("trial service command failed")

func (l serviceLocks104) disableTrial(ctx context.Context, authorize func() error) error {
	if ctx == nil || authorize == nil {
		return errSetupConflict
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	cmd := trialCommand(ctx, "/etc/init.d/wellboard", "vpn_off")
	if err := l.runTrialCommand(ctx, cmd, authorize); err != nil {
		return err
	}
	raw, err := trialServiceList(ctx, "wellboard-core")
	if err != nil || !idleService104("wellboard-core", raw) {
		return errors.Join(errSetupConflict, err, ctx.Err())
	}
	return ctx.Err()
}

func (l serviceLocks104) runTrialCommand(ctx context.Context, cmd *exec.Cmd, authorize func() error) error {
	wb := l["procd_wellboard"]
	core := l["procd_wellboard-core"]
	if wb == nil || wb.Name() != "/var/lock/procd_wellboard.lock" || core == nil || core.Name() != "/var/lock/procd_wellboard-core.lock" {
		return errSetupConflict
	}

	if len(cmd.Args) == 2 && cmd.Args[1] == "vpn_on" {
		if cmd.Path != "/etc/init.d/wellboard" {
			return errSetupConflict
		}
		var token string
		for _, env := range cmd.Env {
			if value, ok := strings.CutPrefix(env, "WELLBOARD_HANDOFF="); ok {
				token = value
			}
		}
		return l.withTrialLocks(ctx, authorize, func() error { return runSupervisedTrialStart(ctx, wb, core, token) })
	}
	cmd.ExtraFiles = trialCommandFiles(wb, core, nil)
	cmd.Env = append(cmd.Env, "WELLBOARD_INHERIT_CORE_LOCK=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	if err := l.withTrialLocks(ctx, authorize, func() error {
		if err := cmd.Run(); err != nil {
			if cmd.ProcessState != nil && !cmd.ProcessState.Success() {
				return errors.Join(errTrialCommandFailed, err)
			}
			return err
		}
		return nil
	}); err != nil {
		return errors.Join(err, ctx.Err())
	}
	return ctx.Err()
}

func trialLockInfo(f *os.File) (os.FileInfo, error) {
	if f == nil {
		return nil, errSetupConflict
	}
	held, err := f.Stat()
	current, pathErr := os.Lstat(f.Name())
	if err != nil || pathErr != nil || !held.Mode().IsRegular() || !os.SameFile(held, current) {
		return nil, errSetupConflict
	}
	return held, nil
}

func (l serviceLocks104) withTrialLocks(ctx context.Context, authorize, run func() error) error {
	check := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		outer, err := trialLockInfo(l["procd_wellboard"])
		if err != nil {
			return err
		}
		inner, err := trialLockInfo(l["procd_wellboard-core"])
		if err != nil || os.SameFile(outer, inner) {
			return errSetupConflict
		}
		return nil
	}
	if err := check(); err != nil {
		return err
	}
	if err := authorize(); err != nil {
		return err
	}
	if err := check(); err != nil {
		return err
	}
	if err := run(); err != nil {
		return err
	}
	return check()
}
