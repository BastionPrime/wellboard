package profilecmd

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/wellboard/wellboard/internal/migration"
)

func TestManualWatchExit(t *testing.T) {
	if mode := os.Getenv("WB_TEST_WATCH_EXIT"); mode != "" {
		var err error
		switch mode {
		case "awaiting":
			err = errManualAwaitingProbes
		case "late":
			err = errors.Join(context.DeadlineExceeded, errManualAwaitingProbes)
		case "conflict":
			err = errors.Join(errManualAwaitingProbes, errSetupConflict)
		case "failed probe":
			err = errManualInternet
		case "published":
			err = migration.ErrSnapshotPublished
		case "unarmed":
			err = recoverManualStop("11111111111111111111111111111111", &migration.ManualStopWatch{})
		case "nil":
		case "unexpected zero":
			return
		default:
			os.Exit(2)
		}
		os.Exit(manualWatchExit(err))
	}
	for _, tc := range []struct {
		mode string
		code int
	}{
		{"awaiting", 3}, {"late", 1}, {"conflict", 1}, {"failed probe", 1},
		{"published", 1}, {"unarmed", 1}, {"nil", 1}, {"unexpected zero", 0}, {"unknown", 2},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "/proc/self/exe", "-test.run=^TestManualWatchExit$")
			cmd.Env = append(os.Environ(), "WB_TEST_WATCH_EXIT="+tc.mode)
			done := make(chan error, 1)
			done <- cmd.Run()
			close(done)
			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != tc.code {
				t.Fatalf("got %v, want exit %d", cmd.ProcessState, tc.code)
			}
			want := errSetupConflict
			if tc.mode == "awaiting" {
				want = errManualAwaitingProbes
			}
			if got := waitManualWatch(ctx, done); got != want {
				t.Fatalf("got %v, want %v", got, want)
			}
			if waitManualWatch(ctx, done) != errSetupConflict {
				t.Fatal("accepted a consumed status")
			}
		})
	}
}

func TestManualWatchWaitCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	cancel()
	if err := waitManualWatch(ctx, done); err != context.Canceled {
		t.Fatal(err)
	}
	if waitManualWatch(ctx, nil) != errSetupConflict || waitManualWatch(nil, done) != errSetupConflict {
		t.Fatal("missing context or channel accepted")
	}
}

func TestManualWatchReturnRequiresStableServices(t *testing.T) {
	for _, mode := range []string{"stable", "wrong plan", "restarted", "guard", "lost guard", "read", "late"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			calls, checks := 0, 0
			want := migration.ManualServicePlan{Recorded: true, Nikki: true, NikkiPolicy: "core-only"}
			guard := func() error {
				checks++
				if mode == "guard" || mode == "lost guard" && checks == 2 {
					return errSetupConflict
				}
				return nil
			}
			read := func(c context.Context) (migration.ServicePIDs104, error) {
				calls++
				if c != ctx {
					t.Fatal("wrong deadline")
				}
				p := migration.ServicePIDs104{Nikki: 43, NikkiSupervisor: 42, NikkiPolicy: "core-only"}
				if mode == "wrong plan" {
					p.WellBoard = 44
				}
				if mode == "restarted" && calls == 2 {
					p.Nikki = 45
				}
				if mode == "read" {
					return p, errSetupConflict
				}
				if mode == "late" && calls == 2 {
					cancel()
				}
				return p, nil
			}
			err := observeManualReturn(ctx, want, guard, read)
			if (err == nil) != (mode == "stable") || err == nil && (calls != 2 || checks < 2) {
				t.Fatalf("result %v, reads=%d checks=%d", err, calls, checks)
			}
		})
	}
}
