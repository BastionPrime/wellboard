package apply

import (
	"context"
	"os"
	"testing"
	"time"
)

type timedRuntime struct {
	*stubRuntime
	validated, rollback time.Time
}

func (r *timedRuntime) Validate(context.Context, Plan) error { r.validated = time.Now(); return nil }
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
	rt := &timedRuntime{stubRuntime: r}
	m.runtime = rt
	start := time.Now()
	s, e := m.Begin(1, candidate(2), false)
	if e != nil {
		t.Fatal(e)
	}
	for m.Status().State != "ROLLED_BACK" && time.Since(start) < 96*time.Second {
		time.Sleep(time.Millisecond)
	}
	if m.Status().State != "ROLLED_BACK" {
		t.Fatal(m.Status())
	}
	a, b, c, d := rt.validated.Sub(start), s.Deadline.Add(-time.Minute).Sub(rt.validated), rt.rollback.Sub(s.Deadline.Add(-time.Minute)), time.Since(*s.Deadline)
	t.Log("validate/apply/wait until restore install/rollback since deadline", a, b, c, d)
	if a > 5*time.Second || b > 15*time.Second || c < time.Minute || d > 15*time.Second || m.window != time.Minute {
		t.Fatal("budget")
	}
}
