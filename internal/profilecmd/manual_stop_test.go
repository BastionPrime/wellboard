package profilecmd

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wellboard/wellboard/internal/migration"
	"golang.org/x/sys/unix"
)

// Offline guest fixtures supply their own network evidence outside the controller.
func fixtureBeforeStop(_ migration.ServicePIDs104, stable func() error) error { return stable() }

func withActiveProcd(ctx context.Context, input migration.ManualInstallInput, action func(func() error) error, probe func(context.Context) error) error {
	_, err := runWatchedTrial(ctx, input, fixtureBeforeStop, action, probe)
	return err
}

func TestStopManualServices(t *testing.T) {
	type state = migration.ServicePIDs104
	nikki := state{Nikki: 43, NikkiSupervisor: 42, NikkiPolicy: strings.Repeat("a", 64), NikkiLAN: "br-lan"}
	both := nikki
	both.WellBoard = 45
	wb := state{WellBoard: 45}
	failure := errors.New("synthetic stop failure")
	for _, tc := range []struct {
		name   string
		want   state
		stops  []string
		reject bool
	}{
		{name: "already stopped"},
		{name: "WellBoard only", want: wb, stops: []string{"wellboard"}},
		{name: "Nikki only", want: nikki, stops: []string{"nikki"}},
		{name: "both in order", want: both, stops: []string{"wellboard", "nikki"}},
		{name: "invalid plan", want: state{Nikki: 43}, reject: true},
		{name: "initial PID drift", want: both, reject: true},
		{name: "initial policy drift", want: both, reject: true},
		{name: "second PID changes", want: both, stops: []string{"wellboard"}, reject: true},
		{name: "second policy changes", want: both, stops: []string{"wellboard"}, reject: true},
		{name: "first stop fails", want: both, stops: []string{"wellboard"}, reject: true},
		{name: "second stop fails", want: both, stops: []string{"wellboard", "nikki"}, reject: true},
		{name: "initial guard fails", want: both, reject: true},
		{name: "guard fails after first stop", want: both, stops: []string{"wellboard"}, reject: true},
		{name: "guard fails after last stop", want: both, stops: []string{"wellboard", "nikki"}, reject: true},
		{name: "off fails", want: both, stops: []string{"wellboard", "nikki"}, reject: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current := tc.want
			switch tc.name {
			case "initial PID drift":
				current.WellBoard++
			case "initial policy drift":
				current.NikkiPolicy = strings.Repeat("b", 64)
			}
			var stops []string
			guarded := false
			offCalls := 0
			read := func() (state, error) { return current, nil }
			guard := func() error {
				switch {
				case tc.name == "initial guard fails", tc.name == "guard fails after first stop" && len(stops) == 1, tc.name == "guard fails after last stop" && len(stops) == 2:
					return failure
				}
				guarded = true
				return nil
			}
			stop := func(name string) error {
				if !guarded {
					t.Error("stop called without a new successful guard check")
				}
				guarded = false
				stops = append(stops, name)
				if tc.name == "first stop fails" && name == "wellboard" || tc.name == "second stop fails" && name == "nikki" {
					return failure
				}
				switch name {
				case "wellboard":
					if current.WellBoard == 0 {
						t.Error("stopped an inactive WellBoard")
					}
					current.WellBoard = 0
					if tc.name == "second PID changes" {
						current.Nikki++
					}
					if tc.name == "second policy changes" {
						current.NikkiPolicy = strings.Repeat("b", 64)
					}
				case "nikki":
					if current.Nikki == 0 {
						t.Error("stopped an inactive Nikki")
					}
					current.Nikki, current.NikkiSupervisor = 0, 0
					current.NikkiPolicy, current.NikkiLAN = "", ""
				default:
					t.Errorf("unexpected service %q", name)
					return failure
				}
				return nil
			}
			off := func() error {
				offCalls++
				if !guarded || current != (state{}) {
					t.Error("off called before services were stopped and checked")
				}
				if tc.name == "off fails" {
					return failure
				}
				return nil
			}
			err := stopManualServices(tc.want, read, guard, stop, off)
			if (err != nil) != tc.reject || !slices.Equal(stops, tc.stops) {
				t.Fatalf("unexpected result: rejected=%t, stops=%v", err != nil, stops)
			}
			wantOff := 0
			if !tc.reject || tc.name == "off fails" {
				wantOff = 1
			}
			if offCalls != wantOff {
				t.Errorf("off called %d times, want %d", offCalls, wantOff)
			}
		})
	}
}

func stopManualProcdWithContenders(t *testing.T, ctx context.Context, locks serviceLocks104, stop func() error) {
	t.Helper()
	contenderCtx, cancel := context.WithCancel(ctx)
	original := make(serviceLocks104)
	contenders := make(map[string]*exec.Cmd)
	defer func() {
		cancel()
		for name, cmd := range contenders {
			err := cmd.Wait()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
				t.Errorf("%s: contender exited without cancellation: %v", name, err)
			}
		}
	}()

	for _, name := range []string{"procd_wellboard", "procd_nikki"} {
		held := locks[name]
		if held == nil {
			t.Fatalf("%s: missing original lock", name)
		}
		original[name] = held
		f, err := os.OpenFile(held.Name(), os.O_RDWR|unix.O_NOFOLLOW, 0)
		if err != nil {
			t.Fatalf("%s: open independent lock fd: %v", name, err)
		}
		heldInfo, heldErr := held.Stat()
		otherInfo, otherErr := f.Stat()
		if heldErr != nil || otherErr != nil || !os.SameFile(heldInfo, otherInfo) {
			f.Close()
			t.Fatalf("%s: contender did not open the original lock inode (held: %v, contender: %v)", name, heldErr, otherErr)
		}
		cmd := exec.CommandContext(contenderCtx, "flock", "-x", "3")
		cmd.ExtraFiles = []*os.File{f}
		err = cmd.Start()
		f.Close()
		if err != nil {
			t.Fatalf("%s: start contender: %v", name, err)
		}
		contenders[name] = cmd
	}

	// The kernel's blocked entries prove that both children reached flock.
	waiting := func() bool {
		data, err := os.ReadFile("/proc/locks")
		if err != nil {
			t.Fatalf("read waiting locks: %v", err)
		}
		blocked := make(map[string]bool)
		for _, line := range strings.Split(string(data), "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 6 && fields[1] == "->" && fields[2] == "FLOCK" && fields[4] == "WRITE" {
				blocked[fields[5]] = true
			}
		}
		for _, cmd := range contenders {
			if !blocked[strconv.Itoa(cmd.Process.Pid)] {
				return false
			}
		}
		return true
	}
	readyCtx, readyCancel := context.WithTimeout(ctx, 5*time.Second)
	defer readyCancel()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for !waiting() {
		select {
		case <-readyCtx.Done():
			t.Fatal("both contenders did not enter flock wait before stop")
		case <-tick.C:
		}
	}
	if err := stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}
	for name, held := range original {
		if locks[name] != held {
			t.Errorf("%s: original lock handle replaced", name)
		}
		if _, err := held.Stat(); err != nil {
			t.Errorf("%s: original lock handle no longer open: %v", name, err)
		}
	}
	if !waiting() {
		t.Fatal("a contender left flock wait during stop")
	}
}

func TestManualStopGuest(t *testing.T) {
	if os.Getenv("WB_TEST_STOP_GUEST") != "yes" {
		t.Skip("requires offline OpenWrt guest")
	}
	links, err := net.Interfaces()
	if err != nil || len(links) != 1 || links[0].Name != "lo" || os.Getuid() != 0 || os.Geteuid() != 0 {
		t.Fatal("not an isolated guest")
	}
	if _, err := os.Stat("/mnt/wb-stop-test"); err != nil {
		t.Fatal("missing guest marker")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	err = lockedManualRecovery("/var/run", "/var/lock", cleanUCI104, func(locks serviceLocks104, check func() error) error {
		before, err := runningServices104()
		if err != nil || before.Nikki == 0 || before.WellBoard == 0 || before.NikkiPolicy != "core-only" {
			t.Fatal("missing procd services")
		}
		want, err := before.ManualPlan()
		if err != nil {
			return err
		}
		stopManualProcdWithContenders(t, ctx, locks, func() error {
			return locks.stopManualProcd(ctx, before, check, func() error { return nil })
		})
		t.Log("STOPPED_BOTH")
		if t.Failed() {
			return errSetupConflict
		}
		t.Log("LOCKS_RETAINED")
		actions := serviceActions104{read: runningServices104, off: manualServicesStopped, start: locks.start, pause: func() { time.Sleep(250 * time.Millisecond) }}
		if err := resumeManualServices(actions, want, check); err != nil {
			t.Fatalf("resume: %v", err)
		}
		after, err := runningServices104()
		if err != nil || after.Nikki == before.Nikki || after.WellBoard == before.WellBoard {
			t.Fatal("expected new processes")
		}
		if err := resumeManualServices(actions, want, check); err != nil {
			return err
		}
		again, err := runningServices104()
		if err != nil || again != after {
			t.Fatal("duplicate start")
		}
		t.Log("RESUMED_BOTH_ONCE")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
