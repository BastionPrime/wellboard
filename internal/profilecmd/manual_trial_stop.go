package profilecmd

import (
	"context"
	"errors"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/wellboard/wellboard/internal/migration"
	"golang.org/x/sys/unix"
)

func stopRunningTrial(ctx context.Context, locks serviceLocks104, check, marker func() error, identity func(bool) (string, error)) error {
	var pin trialRuntimePin
	defer pin.close()
	err := trialStop{
		check: check, marker: marker, identity: identity, uci: migration.CheckTrialUCI, stopped: manualPackageStopped, verify: verifyOff104,
		afterOff: trialStoppedUnderLock,
		runtime: func() (active104, error) {
			return pin.inspect(trialRuntimeDir, func() (active104, error) { return readTrialRuntime(ctx) })
		},
		disable: func(authorize func() error) error { return locks.disableTrial(ctx, authorize) },
	}.run()
	if err == nil {
		// An ambiguous inode must not strand the old services offline. The
		// confirmation guard independently checks any remaining runtime entries.
		pin.clean()
	}
	return err
}

type trialRuntimePin struct {
	dir         *os.File
	core, ready keepStartFile
	pid         string
	verified    int
	invalid     bool
}

func (p *trialRuntimePin) close() {
	for _, f := range []*os.File{p.core.file, p.ready.file, p.dir} {
		if f != nil {
			f.Close()
		}
	}
}

func trustedTrialDir(dir *os.File) bool {
	var st unix.Stat_t
	return dir != nil && keepStartDirMatches(dir, unix.AT_FDCWD) && unix.Fstat(int(dir.Fd()), &st) == nil &&
		st.Mode&0022 == 0 && st.Uid == uint32(os.Geteuid())
}

func (p *trialRuntimePin) open(root string) bool {
	var err error
	p.dir, err = os.OpenFile(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil || !trustedTrialDir(p.dir) {
		return false
	}
	var ok bool
	p.core, ok = openTrialCore(p.dir)
	if !ok || !p.ready.open(p.dir, "manager.ready", 32) {
		return false
	}
	raw, err := p.ready.read()
	p.pid = string(raw)
	return err == nil
}

func openTrialCore(dir *os.File) (keepStartFile, bool) {
	f := keepStartFile{file: keepStartOpenAt(dir, "core.sock", unix.O_PATH|unix.O_NOFOLLOW)}
	ok := f.file != nil && unix.Fstat(int(f.file.Fd()), &f.stat) == nil &&
		f.stat.Mode == unix.S_IFSOCK|0600 && f.stat.Uid == uint32(os.Geteuid()) && f.stat.Nlink == 1
	return f, ok
}

// Probe the pinned inode. On Linux a datagram connect to a bound stream
// socket gets EPROTOTYPE even before listen; a stream connect could get
// ECONNREFUSED there. A successful datagram connect also vetoes the check.
func trialCoreInactive(core keepStartFile) bool {
	conn, err := net.DialTimeout("unixgram", "/proc/self/fd/"+strconv.FormatUint(uint64(core.file.Fd()), 10), time.Second)
	if err == nil {
		conn.Close()
		return false
	}
	return errors.Is(err, unix.ECONNREFUSED)
}

// Pin before readTrialRuntime verifies the Core peer and the manager PID.
// A retry must never acquire a new pair of files after the first snapshot.
func (p *trialRuntimePin) inspect(root string, read func() (active104, error)) (active104, error) {
	if p.verified == 0 && !p.invalid {
		p.invalid = !p.open(root)
	}
	state, err := read()
	if p.invalid || err != nil || state.revision != 1 || state.core <= 1 || state.manager <= 1 ||
		p.pid != strconv.Itoa(state.manager) || !trustedTrialDir(p.dir) || !p.core.matches(p.dir) || !p.ready.matches(p.dir) {
		p.invalid = true
	} else {
		p.verified++
	}
	return state, err
}

func (p *trialRuntimePin) clean() {
	if p.invalid || p.verified < 2 || !trustedTrialDir(p.dir) {
		return
	}
	if !keepStartAbsent(p.dir, "core.sock") {
		if !p.core.matches(p.dir) || !trialCoreInactive(p.core) || !trustedTrialDir(p.dir) || !p.core.matches(p.dir) ||
			unix.Unlinkat(int(p.dir.Fd()), "core.sock", 0) != nil {
			return
		}
	}
	if trustedTrialDir(p.dir) && keepStartAbsent(p.dir, "core.sock") && p.ready.matches(p.dir) {
		_ = unix.Unlinkat(int(p.dir.Fd()), "manager.ready", 0)
	}
}

func trialRuntimeClear(root string) bool {
	dir, err := os.OpenFile(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	defer dir.Close()
	if !trustedTrialDir(dir) || !trialStagesAbsent(dir) {
		return false
	}
	if keepStartAbsent(dir, "core.sock") {
		return keepStartAbsent(dir, "manager.ready") && trustedTrialDir(dir) && keepStartAbsent(dir, "core.sock")
	}
	// An early recover_trial has no live snapshot authorizing unlink. Both
	// confirmation and the next switch may proceed with an inactive inode.
	core, ok := openTrialCore(dir)
	if core.file != nil {
		defer core.file.Close()
	}
	if !ok || !trialCoreInactive(core) {
		return false
	}
	sameReady := func() bool { return keepStartAbsent(dir, "manager.ready") }
	if !sameReady() {
		// SIGTERM may leave the trial Manager's ready file as well. A PID
		// that still exists (even if reused) is ambiguous.
		var ready keepStartFile
		ok := ready.open(dir, "manager.ready", 10)
		if ready.file != nil {
			defer ready.file.Close()
		}
		if !ok || !trialReadyInactive(ready) {
			return false
		}
		sameReady = func() bool { return ready.matches(dir) }
	}
	return trialStagesAbsent(dir) && trustedTrialDir(dir) && core.matches(dir) && sameReady()
}

func trialStagesAbsent(dir *os.File) bool {
	scan := keepStartOpenAt(dir, ".", unix.O_RDONLY|unix.O_DIRECTORY)
	if scan == nil {
		return false
	}
	defer scan.Close()
	names, err := scan.Readdirnames(-1)
	if err != nil {
		return false
	}
	for _, name := range names {
		if strings.HasPrefix(name, "trial.") {
			return false
		}
	}
	return true
}

func trialReadyInactive(ready keepStartFile) bool {
	raw, err := ready.read()
	if err != nil {
		return false
	}
	pid, err := strconv.ParseInt(string(raw), 10, 32)
	return err == nil && pid > 1 && string(raw) == strconv.FormatInt(pid, 10) && unix.Kill(int(pid), 0) == unix.ESRCH
}

type trialStop struct {
	uci                                      func(bool) error
	check, marker, stopped, verify, afterOff func() error
	identity                                 func(bool) (string, error)
	runtime                                  func() (active104, error)
	disable                                  func(func() error) error
}

func (s trialStop) run() error {
	if err := s.check(); err != nil {
		return err
	}
	if s.stopped() == nil {
		return nil
	}
	if err := s.marker(); err != nil {
		return err
	}
	before, err := s.runtime()
	if err != nil || before.core <= 1 || before.manager <= 1 || before.core == before.manager || before.revision != 1 || len(before.digest) != 64 {
		return errSetupConflict
	}
	sha, err := s.identity(false)
	if err != nil {
		return err
	}
	if sha != before.digest {
		return errSetupConflict
	}
	if err := s.check(); err != nil {
		return err
	}
	// Both procd locks stay held across authorization and shutdown.
	authorize := func(retry bool) error {
		after, err := s.runtime()
		if err != nil || before != after {
			return errSetupConflict
		}
		if err := s.marker(); err != nil {
			return err
		}
		return s.uci(retry)
	}
	if err := s.disable(func() error { return authorize(false) }); err != nil {
		// Only the original invocation can retry, without dropping any lock.
		// A failed guard, a fresh disabled install or a changed process never qualifies.
		if !errors.Is(err, errTrialCommandFailed) {
			return err
		}
		if retryErr := s.retryCommitted(before, func() error { return authorize(true) }); retryErr != nil {
			return errors.Join(err, retryErr)
		}
	}
	afterOff := s.afterOff
	if afterOff == nil {
		afterOff = s.stopped
	}
	for _, guard := range []func() error{s.check, s.marker, s.verify, afterOff, s.check, s.marker} {
		if err := guard(); err != nil {
			return err
		}
	}
	return nil
}

func (s trialStop) retryCommitted(before active104, authorize func() error) error {
	if err := s.check(); err != nil {
		return err
	}
	if err := s.marker(); err != nil {
		return err
	}
	if s.stopped() == nil {
		return nil
	}
	sha, err := s.identity(true)
	if err != nil {
		return err
	}
	if sha != before.digest {
		return errSetupConflict
	}
	if err := s.check(); err != nil {
		return err
	}
	return s.disable(authorize)
}

func trialOffVerified() error {
	if err := verifyOff104(); err != nil {
		return err
	}
	return trialStoppedUnderLock()
}

func trialStoppedUnderLock() error {
	if err := manualProcessesStoppedUnderLock(true); err != nil {
		return err
	}
	return checkFirewallSystem104(manualFirewallReady)
}
