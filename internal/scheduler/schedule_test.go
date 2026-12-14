package scheduler

import (
	"context"
	"testing"
	"time"
)

func TestDaily(t *testing.T) {
	s := Schedule{Enabled: true, Automatic: true, Hour: 3, Zone: "UTC"}
	now := time.Date(2030, 1, 1, 4, 0, 0, 0, time.UTC)
	next, e := s.Next(now)
	if e != nil || next.Sub(now) != 23*time.Hour {
		t.Fatal(next, e)
	}
	s.Automatic = false
	j := Job{Schedule: s, Refresh: func(context.Context) error { return nil }}
	ctx := context.Background()
	if j.Run(ctx, false) != nil || !j.LastSuccess.IsZero() {
		t.Fatal("unexpected auto")
	}
	if j.Run(ctx, true) != nil || j.LastSuccess.IsZero() {
		t.Fatal("no manual")
	}
}
