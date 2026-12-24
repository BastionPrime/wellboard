package profilecmd

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const trialSupervisorCommand = "migrate-manual-vpn-on-worker"
const trialProcdFD = 1000
const trialOwnerGrace = time.Second

func runSupervisedTrialStart(ctx context.Context, wb, core *os.File, token string) error {
	if !validWatchID(token) {
		return errSetupConflict
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return err
	}
	defer reader.Close()
	defer writer.Close()
	if err := ctx.Err(); err != nil {
		return err
	}
	// Closing the writer (including on SIGKILL) notifies both the helper and init.
	cancel := context.AfterFunc(ctx, func() { writer.Close() })
	defer cancel()
	cmd := exec.Command("/proc/self/exe", trialSupervisorCommand, token, strconv.Itoa(int(writer.Fd())))
	cmd.Args[0] = "profile"
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.ExtraFiles = trialCommandFiles(wb, core, reader)
	if err := cmd.Run(); err != nil {
		return errors.Join(errTrialCommandFailed, err, ctx.Err())
	}
	return ctx.Err()
}

func trialCommandFiles(wb, core, reader *os.File) []*os.File {
	files := make([]*os.File, trialProcdFD-2)
	files[trialProcdFD-3], files[8-3], files[9-3] = wb, core, reader
	return files
}

func runTrialSupervisor(args []string) error {
	if len(args) != 2 || !validWatchID(args[0]) || os.Getuid() != 0 || os.Geteuid() != 0 {
		return errSetupConflict
	}
	fd, err := strconv.Atoi(args[1])
	if err != nil || fd < 3 {
		return errSetupConflict
	}
	parent := os.Getppid()
	if parent <= 1 {
		return errSetupConflict
	}
	base := "/proc/" + strconv.Itoa(parent)
	own, err := os.Stat("/proc/self/exe")
	caller, e := os.Stat(base + "/exe")
	if err != nil || e != nil || !os.SameFile(own, caller) {
		return errSetupConflict
	}
	wb := os.NewFile(trialProcdFD, "/var/lock/procd_wellboard.lock")
	core := os.NewFile(8, "/var/lock/procd_wellboard-core.lock")
	reader := os.NewFile(9, "controller-life")
	defer wb.Close()
	defer core.Close()
	defer reader.Close()
	outer, err := trialLockInfo(wb)
	inner, e := trialLockInfo(core)
	if err != nil || e != nil || os.SameFile(outer, inner) {
		return errSetupConflict
	}
	pipePath := base + "/fd/" + strconv.Itoa(fd)
	source, err := os.Stat(pipePath)
	pipe, e := reader.Stat()
	flags, flagErr := unix.FcntlInt(reader.Fd(), unix.F_GETFL, 0)
	if err != nil || e != nil || flagErr != nil || flags&unix.O_ACCMODE != unix.O_RDONLY || pipe.Mode()&os.ModeNamedPipe == 0 || !os.SameFile(source, pipe) || os.Getppid() != parent {
		return errSetupConflict
	}
	// Never implicitly pass the inherited descriptors; only these three reach init.
	for _, f := range []*os.File{wb, core, reader} {
		unix.CloseOnExec(int(f.Fd()))
	}
	cmd := exec.Command("/etc/init.d/wellboard", "vpn_on")
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C", "WELLBOARD_HANDOFF=" + args[0], "WELLBOARD_INSTALL_PIPE=" + pipePath, "WELLBOARD_INHERIT_CORE_LOCK=1"}
	cmd.ExtraFiles = trialCommandFiles(wb, core, reader)
	return superviseTrialGroup(reader, cmd, trialLaunchLimit)
}

func superviseTrialGroup(owner *os.File, cmd *exec.Cmd, limit time.Duration) error {
	poll := []unix.PollFd{{Fd: int32(owner.Fd()), Events: unix.POLLIN}}
	dead := func(wait int) (bool, error) {
		for {
			n, err := unix.Poll(poll, wait)
			if err == unix.EINTR {
				continue
			}
			return n != 0, err
		}
	}
	if gone, err := dead(0); gone || err != nil {
		return errors.Join(errTrialCommandFailed, err)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	pid := cmd.Process.Pid
	deadline := time.Now().Add(limit)
	var reason error
	for {
		var state unix.Siginfo
		err := unix.Waitid(unix.P_PID, pid, &state, unix.WEXITED|unix.WNOWAIT|unix.WNOHANG, nil)
		if err == unix.EINTR {
			continue
		}
		if err == unix.ECHILD {
			return err
		} // No owned leader to pin the group ID.
		if err != nil {
			reason = err
			break
		}
		if state.Signo != 0 {
			break
		}
		if !time.Now().Before(deadline) {
			if reason == nil {
				reason = context.DeadlineExceeded
			}
			break
		}
		if reason != nil {
			time.Sleep(50 * time.Millisecond)
			continue
		}
		gone, err := dead(50)
		if err != nil {
			reason = err
			break
		}
		if gone {
			reason = errTrialCommandFailed
			// Give init a chance to see fd 9 close and run its own cleanup.
			if grace := time.Now().Add(trialOwnerGrace); grace.Before(deadline) {
				deadline = grace
			}
		}
	}
	// Do not reap the leader before signaling the group: its PID pins the PGID.
	// recover_trial explicitly starts a new session and closes the lock fds.
	killErr := unix.Kill(-pid, unix.SIGKILL)
	if killErr == unix.ESRCH {
		killErr = nil
	}
	return errors.Join(reason, killErr, cmd.Wait())
}
