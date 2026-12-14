package scheduler

import (
	"context"
	"errors"
	"time"
)

type Schedule struct {
	Enabled, Automatic bool
	Zone               string
	Hour, Minute       int
	Interval           time.Duration
}

func (s Schedule) Next(now time.Time) (time.Time, error) {
	if !s.Enabled || !s.Automatic {
		return time.Time{}, nil
	}
	if s.Interval >= MinInterval {
		return now.Add(s.Interval), nil
	}
	if s.Interval != 0 || s.Hour < 0 || s.Hour > 23 || s.Minute < 0 || s.Minute > 59 {
		return time.Time{}, errors.New("invalid schedule")
	}
	loc, e := time.LoadLocation(s.Zone)
	if e != nil {
		return time.Time{}, e
	}
	t := now.In(loc)
	for day := 0; ; day++ {
		next := time.Date(t.Year(), t.Month(), t.Day()+day, s.Hour, s.Minute, 0, 0, loc)
		if next.After(now) && next.Hour() == s.Hour {
			return next, nil
		}
	}
}

// Job is owned by a single scheduler loop. Manual jobs ignore Automatic.
type Job struct {
	Schedule
	NextCheck, LastSuccess time.Time
	Failed                 bool
	Refresh                func(context.Context) error
}

func (j *Job) Run(ctx context.Context, manual bool) error {
	if !j.Enabled || !manual && (!j.Automatic || time.Now().Before(j.NextCheck)) {
		return nil
	}
	next, e := j.Next(time.Now())
	if e != nil {
		return e
	}
	j.NextCheck = next
	e = j.Refresh(ctx)
	j.Failed = e != nil
	if e == nil {
		j.LastSuccess = time.Now().UTC()
	}
	return e
}

// RunQueue is for source and per-subscription jobs, with one writer per queue.
func RunQueue(ctx context.Context, jobs []*Job, spacing time.Duration, report func(int, error)) {
	if spacing <= 0 {
		spacing = time.Second
	}
	for {
		for i, j := range jobs {
			if ctx.Err() != nil {
				return
			}
			if !j.Enabled || !j.Automatic || time.Now().Before(j.NextCheck) {
				continue
			}
			err := j.Run(ctx, false)
			if report != nil {
				report(i, err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(spacing):
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(MinInterval):
		}
	}
}
