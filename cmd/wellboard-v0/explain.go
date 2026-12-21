package main

import (
	"bytes"
	"context"
	"errors"
	"sync"

	"github.com/wellboard/wellboard/internal/apply"
	c "github.com/wellboard/wellboard/internal/contracts"
)

type routeForecast struct {
	mu      sync.Mutex
	manager *apply.SafeManager
	invoke  func(context.Context, string, any, any) error
}

func (f *routeForecast) Run(ctx context.Context, _ string, request c.Request) (any, error) {
	if !f.mu.TryLock() {
		return nil, c.ErrConflict
	}
	defer f.mu.Unlock()
	plan, err := f.manager.ConfirmedPlan(ctx)
	if errors.Is(err, apply.ErrBusy) {
		return nil, c.ErrConflict
	}
	if err != nil {
		return nil, err
	}
	var out c.Route
	input := struct {
		Plan  apply.Plan `json:"plan"`
		Query c.Request  `json:"query"`
	}{plan, request}
	if err = f.invoke(ctx, "explain", input, &out); err != nil {
		return nil, err
	}
	current, err := f.manager.ConfirmedPlan(ctx)
	if err != nil || !bytes.Equal(current.Profile, plan.Profile) {
		return nil, c.ErrConflict
	}
	return out, nil
}
