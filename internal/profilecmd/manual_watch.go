package profilecmd

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/wellboard/wellboard/internal/migration"
	"golang.org/x/sys/unix"
)

func validWatchID(id string) bool {
	if len(id) != 32 || strings.ToLower(id) != id {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func manualWatchReady(conn net.Conn, id string) error {
	if conn == nil || !validWatchID(id) {
		return errSetupConflict
	}
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	if n, err := conn.Write([]byte(id)); err != nil || n != len(id) {
		return errSetupConflict
	}
	var reply [32]byte
	if _, err := io.ReadFull(conn, reply[:]); err != nil || string(reply[:]) != id {
		return errSetupConflict
	}
	return nil
}

func sendTrialHandoff(conn net.Conn, id, token string) error {
	if conn == nil || !validWatchID(id) || !validWatchID(token) {
		return errSetupConflict
	}
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return err
	}
	request := []byte("!" + id + token)
	if n, err := conn.Write(request); err != nil || n != len(request) {
		return errSetupConflict
	}
	var ack [33]byte
	if _, err := io.ReadFull(conn, ack[:]); err != nil || string(ack[:]) != "!"+token {
		return errSetupConflict
	}
	return nil
}

func serveManualWatch(conn net.Conn, id string, recover func(string) error) error {
	return serveCheckedManualWatch(conn, id, nil, nil, recover)
}

const trialLaunchLimit = 180 * time.Second
const watchIdleLimit = trialLaunchLimit + time.Minute

func serveCheckedManualWatch(conn net.Conn, id string, observe func(string) error, handoff func(string) error, recover func(string) error) error {
	if conn == nil {
		return errSetupConflict
	}
	defer conn.Close()
	if recover == nil || !validWatchID(id) {
		return errSetupConflict
	}
	armed, accepted := false, false
	for {
		var request [32]byte
		if conn.SetDeadline(time.Now().Add(watchIdleLimit)) != nil {
			break
		}
		if _, err := io.ReadFull(conn, request[:1]); err != nil {
			break
		}
		if request[0] == '!' {
			if !armed || accepted || handoff == nil || observe == nil {
				break
			}
			if conn.SetDeadline(time.Now().Add(10*time.Second)) != nil {
				break
			}
			var payload [64]byte
			if _, err := io.ReadFull(conn, payload[:]); err != nil || string(payload[:32]) != id {
				break
			}
			token := string(payload[32:])
			if !validWatchID(token) || observe(id) != nil || handoff(token) != nil {
				break
			}
			accepted = true
			if n, err := conn.Write([]byte("!" + token)); err != nil || n != 33 {
				break
			}
			continue
		}
		if _, err := io.ReadFull(conn, request[1:]); err != nil || string(request[:]) != id {
			break
		}
		if observe != nil && observe(id) != nil {
			break
		}
		armed = true
		if n, err := conn.Write(request[:]); err != nil || n != len(request) {
			break
		}
	}
	if !armed {
		return errSetupConflict
	}
	conn.Close()
	return recover(id)
}

var errManualStartTransient = errors.New("manual service start failed")

const manualLockWaitLimit = 4 * time.Minute
const manualRecoveryLimit = 12 * time.Minute

func retryManualStopRecovery(ctx context.Context, attempt func() error, delay time.Duration) error {
	return retryManualStopWithin(ctx, attempt, delay, manualLockWaitLimit)
}

func retryManualStopWithin(ctx context.Context, attempt func() error, delay, wait time.Duration) error {
	if ctx == nil || attempt == nil || delay < 0 || wait <= 0 {
		return errSetupConflict
	}
	// Charge only failed lock attempts and their retry waits to the lock budget.
	remaining := wait
	failures := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		started := time.Now()
		err := attempt()
		if contextErr := ctx.Err(); contextErr != nil {
			if err == nil {
				return contextErr
			}
			return errors.Join(contextErr, err)
		}
		next := ctx
		cancel := func() {}
		busy := errors.Is(err, errManualBusy)
		switch {
		case busy:
			remaining -= time.Since(started)
			if remaining <= 0 {
				return context.DeadlineExceeded
			}
			next, cancel = context.WithTimeout(ctx, remaining)
		case errors.Is(err, errManualStartTransient):
			failures++
			if failures >= 3 {
				return err
			}
		default:
			return err
		}
		waiting := time.Now()
		select {
		case <-next.Done():
		case <-time.After(delay):
		}
		waitErr := next.Err()
		cancel()
		if waitErr != nil {
			return waitErr
		}
		if busy {
			remaining -= time.Since(waiting)
			if remaining <= 0 {
				return context.DeadlineExceeded
			}
		}
	}
}

func recoverManualStop(id string, journal *migration.ManualStopWatch) error {
	if !validWatchID(id) || !journal.Armed() {
		return errSetupConflict
	}
	ctx, cancel := context.WithTimeout(context.Background(), manualRecoveryLimit)
	defer cancel()
	if err := retryManualStopRecovery(ctx, func() error { return resumeManualProcdFor(ctx, nil, id, journal) }, time.Second); err != nil {
		return err
	}
	return errManualAwaitingProbes
}

const watchStopCommand = "migrate-manual-watch-stop"
const manualWatchAwaitingExit = 3

var errManualAwaitingProbes = errors.New("restored services awaiting router and LAN verification")

func manualWatchExit(err error) int {
	// A joined deadline or failed guard must override the pending status.
	if err == errManualAwaitingProbes {
		return manualWatchAwaitingExit
	}
	if err == errManualInstalled {
		return manualWatchInstalledExit
	}
	return 1
}

func waitManualWatch(ctx context.Context, done <-chan error) error {
	if ctx == nil || done == nil {
		return errSetupConflict
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-done:
		if ctx.Err() != nil {
			return ctx.Err()
		}
		exit, ok := err.(*exec.ExitError)
		if ok && exit.ExitCode() == manualWatchAwaitingExit {
			return errManualAwaitingProbes
		}
		if ok && exit.ExitCode() == manualWatchInstalledExit {
			return errManualInstalled
		}
		return errSetupConflict
	}
}

func runManualStopWatch(id string) error {
	return runManualWatchFor(id, false)
}

func manualWatchSocket(id string) (net.Conn, error) {
	if os.Getuid() != 0 || os.Geteuid() != 0 || !validWatchID(id) {
		return nil, errSetupConflict
	}
	peer, err := unix.GetsockoptUcred(3, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil || peer.Uid != 0 || peer.Pid <= 1 || int(peer.Pid) != os.Getppid() {
		return nil, errSetupConflict
	}
	f := os.NewFile(3, "stop-watch")
	if f == nil {
		return nil, errSetupConflict
	}
	defer f.Close()
	return net.FileConn(f)
}

func runManualWatchFor(id string, permanent bool) error {
	conn, err := manualWatchSocket(id)
	if err != nil {
		return err
	}
	defer conn.Close()
	lock := serviceLocks104{}
	defer lock.close()
	if err := lock.acquire("/var/lock", "wellboard-manual-stop-watch"); err != nil {
		return err
	}
	var journal migration.ManualStopWatch
	defer journal.CloseManualInstall()
	if err := journal.Check(id, true); err != nil {
		return err
	}
	return serveCheckedManualWatch(conn, id, journal.Observe, func(token string) error {
		if err := journal.CheckTrialMarker(id); err != nil {
			return err
		}
		if err := migration.CheckTrialUCI(false); err != nil {
			return err
		}
		if err := acceptTrial(trialRuntimeDir, token); err != nil {
			return err
		}
		if permanent {
			return journal.PinManualInstall(id)
		}
		return nil
	}, func(got string) error {
		err := recoverManualStop(got, &journal)
		if permanent && err == errManualAwaitingProbes {
			return finishManualRPCRecovery(got)
		}
		return err
	})
}

type manualWatchProcess struct {
	net.Conn
	done <-chan error
}

func startManualWatchFor(id string, permanent bool) (*manualWatchProcess, error) {
	if permanent {
		return startManualWatchChild(id, watchKeepCommand, id, manualKeepConsent+id)
	}
	return startManualWatchChild(id, watchStopCommand, id)
}

func startManualWatchChild(id string, args ...string) (*manualWatchProcess, error) {
	if os.Getuid() != 0 || os.Geteuid() != 0 || !validWatchID(id) {
		return nil, errSetupConflict
	}
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	parent, child := os.NewFile(uintptr(pair[0]), "installer"), os.NewFile(uintptr(pair[1]), "watcher")
	defer child.Close()
	conn, err := net.FileConn(parent)
	parent.Close()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command("/proc/self/exe", args...)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
	cmd.Dir = "/"
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.ExtraFiles = []*os.File{child}
	if err := cmd.Start(); err != nil {
		conn.Close()
		return nil, err
	}
	child.Close()
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
		close(done)
	}()
	if err := manualWatchReady(conn, id); err != nil {
		conn.Close()
		return nil, err
	}
	return &manualWatchProcess{Conn: conn, done: done}, nil
}
