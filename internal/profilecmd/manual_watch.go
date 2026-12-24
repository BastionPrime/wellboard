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

func retryManualStopRecovery(ctx context.Context, attempt func() error, delay time.Duration) error {
	if ctx == nil || attempt == nil || delay < 0 {
		return errSetupConflict
	}
	failures := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := attempt()
		switch {
		case errors.Is(err, errManualBusy):
		case errors.Is(err, errManualStartTransient):
			failures++
			if failures >= 3 {
				return err
			}
		default:
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}

func recoverManualStop(id string, journal *migration.ManualStopWatch) error {
	if !journal.Armed() {
		return errSetupConflict
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	return retryManualStopRecovery(ctx, func() error { return resumeManualProcdFor(ctx, nil, id, journal) }, time.Second)
}

const watchStopCommand = "migrate-manual-watch-stop"

func runManualStopWatch(id string) error {
	if os.Getuid() != 0 || os.Geteuid() != 0 || !validWatchID(id) {
		return errSetupConflict
	}
	peer, err := unix.GetsockoptUcred(3, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil || peer.Uid != 0 || peer.Pid <= 1 || int(peer.Pid) != os.Getppid() {
		return errSetupConflict
	}
	f := os.NewFile(3, "stop-watch")
	if f == nil {
		return errSetupConflict
	}
	conn, err := net.FileConn(f)
	f.Close()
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
		return acceptTrial("/var/run/wellboard", token)
	}, func(got string) error { return recoverManualStop(got, &journal) })
}

func startManualStopWatch(id string) (net.Conn, error) {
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
	cmd := exec.Command("/proc/self/exe", watchStopCommand, id)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
	cmd.Dir = "/"
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.ExtraFiles = []*os.File{child}
	if err := cmd.Start(); err != nil {
		conn.Close()
		return nil, err
	}
	child.Close()
	go cmd.Wait()
	if err := manualWatchReady(conn, id); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}
