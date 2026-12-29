package apply

import (
	"context"
	"os"
	"testing"
	"time"
)

type timedRuntime struct {
	*stubRuntime
	validated, restoreValidated, rollback time.Time
}

func (r *timedRuntime) Validate(ctx context.Context, p Plan) error {
	if err := r.stubRuntime.Validate(ctx, p); err != nil {
		return err
	}
	if r.installed == "" {
		r.validated = time.Now()
	} else {
		r.restoreValidated = time.Now()
	}
	return nil
}

func (r *timedRuntime) Install(c context.Context, p Plan) error {
	if r.installed != "" {
		r.rollback = time.Now()
	}
	return r.stubRuntime.Install(c, p)
}

func TestMinute(t *testing.T) {
	if os.Getenv("WB_REAL_TIMER") == "" {
		t.Skip("set WB_REAL_TIMER for full minute")
	}
	m, r := baseline(t)
	testRollbackTiming(t, m, r, time.Minute)
}

func TestRollbackTiming(t *testing.T) {
	m, r := baseline(t)
	m.window = 100 * time.Millisecond
	testRollbackTiming(t, m, r, m.window)
}

func testRollbackTiming(t *testing.T, m *SafeManager, r *stubRuntime, window time.Duration) {
	t.Helper()
	rt := &timedRuntime{stubRuntime: r}
	m.runtime = rt
	start := time.Now()
	s, err := m.Begin(1, candidate(2), false)
	if err != nil || s.State != "WAITING_CONFIRMATION" || s.Deadline == nil || m.window != window {
		t.Fatal(s, err, m.window)
	}
	for m.Status().State != "ROLLED_BACK" && time.Since(start) < window+36*time.Second {
		time.Sleep(time.Millisecond)
	}
	final := m.Status()
	if final.State != "ROLLED_BACK" || final.ID != s.ID || final.CompletedAt == nil {
		t.Fatal(final)
	}
	waiting := s.Deadline.Add(-window)
	validate := rt.validated.Sub(start)
	apply := waiting.Sub(rt.validated)
	wait := rt.rollback.Sub(waiting)
	restore := final.CompletedAt.Sub(*s.Deadline)
	t.Log("validate/apply/wait until restore install/rollback since deadline", validate, apply, wait, restore)
	if validate < 0 || validate > 5*time.Second || apply < 0 || apply > 15*time.Second ||
		rt.restoreValidated.Before(*s.Deadline) || rt.rollback.Before(rt.restoreValidated) ||
		wait < window || final.CompletedAt.Before(rt.rollback) || restore > 15*time.Second {
		t.Fatal("unexpected phase order or timing budget exceeded")
	}
}
