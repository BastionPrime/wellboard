package profilecmd

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/wellboard/wellboard/internal/migration"
)

func TestResume104(t *testing.T) {
	type plan = migration.ServicePlan104
	type state = migration.ServicePIDs104
	both := plan{Nikki: true, NikkiPolicy: "core-only", WellBoard: true}
	nk := state{Nikki: 43, NikkiSupervisor: 42, NikkiPolicy: "core-only"}
	wb := state{WellBoard: 44}
	for _, tc := range []struct {
		name   string
		want   plan
		before state
		calls  string
		reject bool
	}{
		{"neither", plan{}, state{}, "", false},
		{"nikki", plan{Nikki: true, NikkiPolicy: "core-only"}, state{}, "nikki", false},
		{"wellboard", plan{WellBoard: true}, state{}, "wellboard", false},
		{"both", both, state{}, "nikki wellboard", false},
		{"partial", both, nk, "wellboard", false},
		{"reverse", both, wb, "nikki", false},
		{"unexpected", plan{WellBoard: true}, nk, "", true},
		{"failed-guard", both, state{}, "", true},
		{"plan-drift", both, state{}, "", true},
		{"pid-drift", both, nk, "", true},
		{"init-failed", both, state{}, "nikki wellboard", true},
		{"false-success", both, state{}, "nikki", true},
		{"unstable", plan{Nikki: true, NikkiPolicy: "core-only"}, state{}, "nikki", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current := tc.before
			var calls []string
			reads, plans := 0, 0
			a := serviceActions104{
				plan: func() (plan, error) {
					plans++
					if tc.name == "plan-drift" && plans == 2 {
						return plan{}, nil
					}
					return tc.want, nil
				},
				read: func() (state, error) {
					reads++
					if tc.name == "pid-drift" && reads == 2 || tc.name == "unstable" && reads == 4 {
						current.Nikki++
					}
					return current, nil
				},
				off: func() error {
					if tc.name == "failed-guard" {
						return errSetupConflict
					}
					return nil
				},
				pause: func() {},
				start: func(name string) error {
					calls = append(calls, name)
					if tc.name == "false-success" {
						return nil
					}
					if name == "nikki" {
						current.Nikki = nk.Nikki
						current.NikkiSupervisor = nk.NikkiSupervisor
						current.NikkiPolicy = nk.NikkiPolicy
						return nil
					}
					if tc.name == "init-failed" && len(calls) == 2 {
						return errSetupConflict
					}
					current.WellBoard = wb.WellBoard
					return nil
				},
			}
			if err := a.resume(); (err != nil) != tc.reject || strings.Join(calls, " ") != tc.calls {
				t.Fatalf("unexpected result %v: %v", err, calls)
			}
			if !tc.reject {
				if err := a.resume(); err != nil || strings.Join(calls, " ") != tc.calls {
					t.Fatalf("duplicate start %v: %v", err, calls)
				}
			}
			if tc.name == "init-failed" {
				if err := a.resume(); err != nil || strings.Join(calls, " ") != "nikki wellboard wellboard" {
					t.Fatal("wrong retry", err, calls)
				}
			}
		})
	}
}

func TestResume104Locks(t *testing.T) {
	dir := t.TempDir()
	locks := serviceLocks104{}
	defer locks.close()
	keys := []string{"wellboard-migration104", "procd_wellboard", "procd_wellboard-core", "procd_nikki"}
	for _, key := range keys {
		if err := locks.acquire(dir, key); err != nil {
			t.Fatal(err)
		}
	}
	for _, target := range []string{"nikki", "wellboard"} {
		failure := errors.New("init failed")
		err := locks.withService(dir, target, func() error {
			other := serviceLocks104{}
			defer other.close()
			for _, key := range keys {
				if (other.acquire(dir, key) == nil) != (key == "procd_"+target) {
					t.Fatal("wrong lock available", key)
				}
			}
			return failure
		})
		if !errors.Is(err, failure) {
			t.Fatal(err)
		}
		other := serviceLocks104{}
		defer other.close()
		if other.acquire(dir, "procd_"+target) == nil {
			t.Fatal("lock not reacquired")
		}
	}
	thief := serviceLocks104{}
	defer thief.close()
	if err := locks.withService(dir, "nikki", func() error {
		if err := thief.acquire(dir, "procd_nikki"); err != nil {
			t.Fatal(err)
		}
		return nil
	}); err == nil {
		t.Fatal("lost lock ignored")
	}
}

func TestRunningHook104(t *testing.T) {
	dir := t.TempDir()
	locks := serviceLocks104{}
	defer locks.close()
	for _, k := range []string{"wellboard-migration104", "procd_wellboard"} {
		if locks.acquire(dir, k) != nil {
			t.Fatal(k)
		}
	}
	calls := 0
	err := locks.withService(dir, "wellboard", func() error {
		return waitRunning104(context.Background(), "wellboard", func() (migration.ServicePIDs104, error) {
			calls++
			hook := serviceLocks104{}
			defer hook.close()
			if hook.acquire(dir, "procd_wellboard") != nil || hook.acquire(dir, "wellboard-migration104") == nil {
				t.Fatal("wrong lock scope")
			}
			if calls == 2 {
				return migration.ServicePIDs104{}, errSetupConflict
			}
			return migration.ServicePIDs104{WellBoard: 42}, nil
		}, 0)
	})
	if err != nil || calls != 4 {
		t.Fatal(err, calls)
	}
	if waitRunning104(context.Background(), "nikki", func() (migration.ServicePIDs104, error) { return migration.ServicePIDs104{WellBoard: 42}, nil }, 0) == nil {
		t.Fatal("missing process accepted")
	}
}

func TestTrialStopLocks104(t *testing.T) {
	for _, mode := range []string{"ok", "failure", "lost-main", "lost-core", "no-install"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			locks, other := serviceLocks104{}, serviceLocks104{}
			defer locks.close()
			defer other.close()
			keys := []string{"wellboard-install", "wellboard-migration104", "procd_nikki", "procd_wellboard", "procd_wellboard-core"}
			for _, key := range keys {
				if mode == "no-install" && key == "wellboard-install" {
					continue
				}
				if err := locks.acquire(dir, key); err != nil {
					t.Fatal(err)
				}
			}
			failure := errors.New("vpn_off failed")
			called := false
			err := locks.withTrialStop(dir, func() error {
				called = true
				if mode == "no-install" {
					t.Fatal("ran without install lock")
				}
				for _, key := range keys {
					free := key == "procd_wellboard" || key == "procd_wellboard-core"
					if (other.acquire(dir, key) == nil) != free {
						t.Fatal("wrong lock scope", key)
					}
					if free && !(mode == "lost-core" && key == "procd_wellboard-core" || mode == "lost-main" && key == "procd_wellboard") {
						other[key].Close()
						delete(other, key)
					}
				}
				if mode == "failure" {
					return failure
				}
				return nil
			})
			if (mode == "ok") != (err == nil) || (mode != "no-install") != called {
				t.Fatal(mode, err, called)
			}
			if mode == "failure" && !errors.Is(err, failure) {
				t.Fatal("lost stop error")
			}
			if mode == "ok" || mode == "failure" {
				for _, key := range keys {
					if other.acquire(dir, key) == nil {
						t.Fatal("lock not restored", key)
					}
				}
			}
		})
	}
}

func TestResumeRejectsCoreOnly104(t *testing.T) {
	calls := 0
	a := serviceActions104{
		plan: func() (migration.ServicePlan104, error) { return migration.ServicePlan104{Nikki: true}, nil },
		read: func() (migration.ServicePIDs104, error) {
			return migration.ServicePIDs104{Nikki: 43, NikkiSupervisor: 42}, nil
		},
		start: func(string) error { calls++; return nil }, pause: func() {},
	}
	if a.resume() == nil || calls != 0 {
		t.Fatal("accepted running process without evidence of prior interception mode")
	}
}

func TestTrialHookReleases104(t *testing.T) {
	for _, key := range []string{"procd_wellboard", "procd_wellboard-core"} {
		t.Run(key, func(t *testing.T) {
			dir := t.TempDir()
			locks := serviceLocks104{}
			defer locks.close()
			keys := []string{"wellboard-install", "wellboard-migration104", "procd_nikki", "procd_wellboard", "procd_wellboard-core"}
			for _, name := range keys {
				if locks.acquire(dir, name) != nil {
					t.Fatal(name)
				}
			}
			hook := serviceLocks104{}
			released := make(chan struct{})
			calls := 0
			err := locks.withTrialStop(dir, func() error {
				calls++
				if hook.acquire(dir, key) != nil {
					t.Fatal(key)
				}
				go func() { time.Sleep(80 * time.Millisecond); hook.close(); close(released) }()
				return nil
			})
			<-released
			if err != nil || calls != 1 {
				t.Fatal(err, calls)
			}
			other := serviceLocks104{}
			defer other.close()
			for _, name := range keys {
				if other.acquire(dir, name) == nil {
					t.Fatal("missing lock", name)
				}
			}
		})
	}
}
