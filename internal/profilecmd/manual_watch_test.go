package profilecmd

import (
	"context"
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"
)

func TestServeManualWatch(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	const wrongID = "fedcba9876543210fedcba9876543210"
	const timeout = 5 * time.Second
	recoverErr := errors.New("synthetic watch recovery failure")
	for _, tc := range []struct {
		name       string
		readyCount int
		wrongID    bool
		retry      bool
	}{
		{name: "parent closes after first handshake", readyCount: 1},
		{name: "repeated readiness", readyCount: 32},
		{name: "wrong ID before readiness", wrongID: true},
		{name: "parent closes before handshake"},
		{name: "readiness fails after channel loss", readyCount: 1, retry: true},
		{name: "wrong ID after readiness", readyCount: 1, wrongID: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent, watcher := net.Pipe()
			defer parent.Close()
			defer watcher.Close()
			expired := make(chan struct{})
			timer := time.AfterFunc(timeout, func() {
				close(expired)
				parent.Close()
				watcher.Close()
			})
			defer timer.Stop()

			type result struct {
				err       error
				recovered []string
			}
			done := make(chan result, 1)
			go func() {
				defer watcher.Close()
				var recovered []string
				err := serveManualWatch(watcher, id, func(got string) error {
					recovered = append(recovered, got)
					return recoverErr
				})
				done <- result{err: err, recovered: recovered}
			}()

			for i := 0; i < tc.readyCount; i++ {
				if err := manualWatchReady(parent, id); err != nil {
					t.Fatalf("readiness handshake %d: %v", i+1, err)
				}
			}
			if tc.wrongID {
				if err := manualWatchReady(parent, wrongID); err == nil {
					t.Fatal("readiness accepted the wrong backup ID")
				}
			} else {
				parent.Close()
			}
			if tc.retry {
				if err := manualWatchReady(parent, id); err == nil {
					t.Fatal("readiness succeeded after parent channel closed")
				}
			}

			var got result
			select {
			case got = <-done:
			case <-expired:
				t.Fatal("timed out waiting for watch to exit")
			}
			select {
			case <-expired:
				t.Fatal("watch did not finish before timeout")
			default:
			}
			if tc.readyCount == 0 {
				if got.err == nil || len(got.recovered) != 0 {
					t.Fatalf("before readiness: error = %v, recovery calls = %q", got.err, got.recovered)
				}
				return
			}
			if !errors.Is(got.err, recoverErr) || !slices.Equal(got.recovered, []string{id}) {
				t.Fatalf("after readiness: error = %v, recovery calls = %q; want %v and one call for %s", got.err, got.recovered, recoverErr, id)
			}
		})
	}
}

func TestRetryManualStopRecovery(t *testing.T) {
	busy := fmt.Errorf("recovery lock: %w", errManualBusy)
	transient := fmt.Errorf("start service: %w", errManualStartTransient)
	lastTransient := fmt.Errorf("last start: %w", errManualStartTransient)
	internet := fmt.Errorf("connectivity: %w", errManualInternet)
	permanent := errors.New("synthetic permanent recovery error")
	for _, tc := range []struct {
		name     string
		attempts []error
		want     error
	}{
		{name: "first success", attempts: []error{nil}},
		{name: "busy can retry beyond start limit", attempts: []error{busy, busy, busy, busy, nil}},
		{name: "third start succeeds", attempts: []error{transient, busy, transient, busy, nil}},
		{name: "third transient exhausts start limit", attempts: []error{busy, transient, busy, transient, busy, lastTransient}, want: lastTransient},
		{name: "internet error stops immediately", attempts: []error{internet}, want: internet},
		{name: "other error stops immediately after busy", attempts: []error{busy, permanent}, want: permanent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			calls := 0
			got := retryManualStopRecovery(ctx, func() error {
				calls++
				if calls > len(tc.attempts) {
					t.Fatalf("unexpected attempt %d", calls)
				}
				return tc.attempts[calls-1]
			}, time.Millisecond)
			if !errors.Is(got, tc.want) || calls != len(tc.attempts) {
				t.Fatalf("got error %v after %d attempts, want %v after %d", got, calls, tc.want, len(tc.attempts))
			}
		})
	}

	t.Run("already canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		got := retryManualStopRecovery(ctx, func() error {
			t.Fatal("called attempt with an already canceled context")
			return nil
		}, time.Millisecond)
		if !errors.Is(got, context.Canceled) {
			t.Fatalf("got %v, want context.Canceled", got)
		}
	})

	t.Run("busy until canceled", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		const limit = 5
		calls := 0
		got := retryManualStopRecovery(ctx, func() error {
			calls++
			if calls > limit {
				t.Fatal("called attempt again after cancellation")
			}
			if calls == limit {
				cancel()
			}
			return busy
		}, time.Millisecond)
		if !errors.Is(got, context.Canceled) || calls != limit {
			t.Fatalf("got error %v after %d attempts, want context.Canceled after %d", got, calls, limit)
		}
	})
}

func TestManualStopRecoveryBudgets(t *testing.T) {
	const wait = 20 * time.Millisecond
	t.Run("restoration outlives lock wait", func(t *testing.T) {
		work, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		calls := 0
		err := retryManualStopWithin(work, func() error {
			calls++
			if calls == 1 {
				time.Sleep(2 * wait)
				if err := work.Err(); err != nil {
					return err
				}
				return errManualStartTransient
			}
			return errManualInternet
		}, 0, wait)
		if !errors.Is(err, errManualInternet) || calls != 2 {
			t.Fatalf("expected connectivity check after retry, got %v after %d attempts", err, calls)
		}
	})
	t.Run("contention after long restoration", func(t *testing.T) {
		work, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		calls := 0
		err := retryManualStopWithin(work, func() error {
			calls++
			switch calls {
			case 1:
				time.Sleep(2 * wait)
				return errManualStartTransient
			case 2:
				return errManualBusy
			default:
				return nil
			}
		}, 0, wait)
		if err != nil || calls != 3 {
			t.Fatalf("expected recovery after late contention, got %v after %d attempts", err, calls)
		}
	})
	t.Run("contention budget is cumulative", func(t *testing.T) {
		work, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		calls := 0
		err := retryManualStopWithin(work, func() error {
			calls++
			switch calls {
			case 1, 3:
				return errManualBusy
			case 2:
				return errManualStartTransient
			default:
				return nil
			}
		}, 100*time.Millisecond, 150*time.Millisecond)
		if !errors.Is(err, context.DeadlineExceeded) || calls != 3 || work.Err() != nil {
			t.Fatalf("cumulative lock budget: %v after %d attempts, work: %v", err, calls, work.Err())
		}
	})
	t.Run("work deadline rejects late success", func(t *testing.T) {
		work, cancel := context.WithTimeout(context.Background(), wait)
		defer cancel()
		err := retryManualStopWithin(work, func() error {
			<-work.Done()
			return nil
		}, 0, time.Second)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("late success: %v", err)
		}
	})
	t.Run("contention remains bounded", func(t *testing.T) {
		work, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		calls := 0
		err := retryManualStopWithin(work, func() error {
			calls++
			return errManualBusy
		}, time.Second, wait)
		if !errors.Is(err, context.DeadlineExceeded) || calls != 1 || work.Err() != nil {
			t.Fatalf("lock budget: %v after %d attempts, work: %v", err, calls, work.Err())
		}
	})
	t.Run("work deadline retains guard error", func(t *testing.T) {
		work, cancel := context.WithTimeout(context.Background(), wait)
		defer cancel()
		guard := errors.New("synthetic snapshot guard")
		err := retryManualStopWithin(work, func() error {
			<-work.Done()
			return guard
		}, 0, time.Second)
		if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, guard) {
			t.Fatalf("lost cause: %v", err)
		}
	})
}

func TestWatchTrialHandoff(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	const token = "fedcba9876543210fedcba9876543210"
	for _, mode := range []string{"ok", "unarmed", "foreign", "bad-token", "marker", "lost-watch", "lost-ack", "replay", "partial"} {
		t.Run(mode, func(t *testing.T) {
			client, server := net.Pipe()
			defer client.Close()
			defer server.Close()
			done := make(chan error, 1)
			var accepted, recovered, observed int
			go func() {
				done <- serveCheckedManualWatch(server, id, func(string) error {
					observed++
					if observed > 1 && mode == "lost-watch" {
						return errSetupConflict
					}
					return nil
				}, func(got string) error {
					if got != token || mode == "marker" {
						return errSetupConflict
					}
					accepted++
					return nil
				}, func(got string) error {
					if got != id {
						return errSetupConflict
					}
					recovered++
					return nil
				})
			}()
			if mode != "unarmed" {
				if err := manualWatchReady(client, id); err != nil {
					t.Fatal(err)
				}
			}
			switch mode {
			case "partial":
				client.Write([]byte("!" + id + token[:8]))
			case "lost-ack":
				client.Write([]byte("!" + id + token))
			default:
				reqID, reqToken := id, token
				if mode == "foreign" {
					reqID = token
				}
				if mode == "bad-token" {
					reqToken = id
				}
				err := sendTrialHandoff(client, reqID, reqToken)
				if (err == nil) != (mode == "ok" || mode == "replay") {
					t.Fatal(mode, err)
				}
				if mode == "replay" && sendTrialHandoff(client, id, token) == nil {
					t.Fatal("accepted replay")
				}
			}
			client.Close()
			select {
			case err := <-done:
				if (err != nil) != (mode == "unarmed") {
					t.Fatal(mode, err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("watch stuck")
			}
			if (accepted == 1) != (mode == "ok" || mode == "replay" || mode == "lost-ack") || (recovered == 1) != (mode != "unarmed") {
				t.Fatal(mode, accepted, recovered)
			}
		})
	}
}

func TestTrialHandoffSocket(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	const token = "11111111111111111111111111111111"
	if os.Getenv("WB_TEST_HANDOFF_CHILD") == "1" {
		f := os.NewFile(3, "watch")
		c, err := net.FileConn(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		root := os.Getenv("WB_TEST_HANDOFF_ROOT")
		err = serveCheckedManualWatch(c, id, func(string) error { return nil }, func(got string) error {
			if err := acceptTrial(root, got); err != nil {
				return err
			}
			if os.Getenv("WB_TEST_HANDOFF_MODE") == "dead-mid" {
				return unix.Kill(os.Getpid(), unix.SIGKILL)
			}
			return nil
		}, func(string) error { return os.WriteFile(filepath.Join(root, "recovery"), nil, 0600) })
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	for _, mode := range []string{"accepted", "dead-before", "dead-mid", "dead-after", "foreign"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			stage := filepath.Join(root, "trial.abcdef")
			marker := filepath.Join(stage, "committing")
			if err := os.Mkdir(stage, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(marker, []byte(token), 0600); err != nil {
				t.Fatal(err)
			}
			pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
			if err != nil {
				t.Fatal(err)
			}
			parent, child := os.NewFile(uintptr(pair[0]), "installer"), os.NewFile(uintptr(pair[1]), "watch")
			defer child.Close()
			c, err := net.FileConn(parent)
			parent.Close()
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "/proc/self/exe", "-test.run=^TestTrialHandoffSocket$")
			cmd.Env = append(os.Environ(), "WB_TEST_HANDOFF_CHILD=1", "WB_TEST_HANDOFF_ROOT="+root, "WB_TEST_HANDOFF_MODE="+mode)
			cmd.ExtraFiles = []*os.File{child}
			cmd.Stderr = os.Stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			child.Close()
			defer func() {
				if cmd.ProcessState == nil {
					cmd.Process.Kill()
					cmd.Wait()
				}
			}()
			if err := manualWatchReady(c, id); err != nil {
				t.Fatal(err)
			}
			if mode == "dead-before" {
				if err := cmd.Process.Kill(); err != nil {
					t.Fatal(err)
				}
				if cmd.Wait() == nil {
					t.Fatal("watch survived")
				}
			}
			value := token
			if mode == "foreign" {
				value = id
			}
			if err := sendTrialHandoff(c, id, value); (err == nil) != (mode == "accepted" || mode == "dead-after") {
				t.Fatal(mode, err)
			}
			if mode == "dead-after" {
				if err := cmd.Process.Kill(); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "dead-after" || mode == "dead-mid" {
				if cmd.Wait() == nil || cmd.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
					t.Fatal("watch did not die by signal")
				}
			}
			c.Close()
			if mode == "accepted" || mode == "foreign" {
				if err := cmd.Wait(); err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(filepath.Join(root, "recovery")); err != nil {
					t.Fatal(err)
				}
			}
			if data, err := os.ReadFile(marker); err != nil || string(data) != token {
				t.Fatal("incorrect fallback marker", mode, err)
			}
		})
	}
}
