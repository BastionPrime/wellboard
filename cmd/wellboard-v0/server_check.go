package main

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/wellboard/wellboard/internal/apply"
	"github.com/wellboard/wellboard/internal/cli"
	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/coreclient"
	"github.com/wellboard/wellboard/internal/model"
)

type serverCheck struct {
	manager *apply.SafeManager
	lookup  func(apply.Plan) (coreclient.ManifestIdentity, bool)
	probe   func(context.Context, string, coreclient.ManifestIdentity) (int, error)
	slots   chan struct{}
}

func (f *serverCheck) Run(ctx context.Context, _ string, r c.Request) (any, error) {
	select {
	case f.slots <- struct{}{}:
		defer func() { <-f.slots }()
	default:
		return nil, c.ErrConflict
	}
	plan, err := f.manager.ConfirmedPlan(ctx)
	if err != nil {
		return nil, c.ErrConflict
	}
	p, err := cli.ReadProfile(bytes.NewReader(plan.Profile))
	if err != nil {
		return nil, err
	}
	index := slices.IndexFunc(p.Servers, func(s model.ProfileServer) bool { return s.ID == r.ID })
	if index < 0 {
		return nil, model.ErrProfile
	}
	server := p.Servers[index]
	if server.Disabled || server.Missing || !model.ManagedProtocol(server.Type) || plan.Sources[server.ID] == "" {
		return nil, model.ErrProfile
	}
	var expires int64
	if server.SubscriptionID != "" {
		idx := slices.IndexFunc(p.Subscriptions, func(s model.Subscription) bool { return s.ID == server.SubscriptionID })
		if idx < 0 || !p.Subscriptions[idx].Enabled || p.Subscriptions[idx].Unavailable != "" {
			return nil, model.ErrProfile
		}
		expires = p.Subscriptions[idx].ExpiresAt
	}
	valid := func() bool { return expires == 0 || expires > time.Now().Unix() }
	if !valid() {
		return nil, model.ErrProfile
	}
	want, ok := f.lookup(plan)
	if !ok || want.Revision != p.Revision {
		return nil, c.ErrConflict
	}
	stable := func() bool {
		current, e := f.manager.ConfirmedPlan(ctx)
		if e != nil || !valid() || !bytes.Equal(current.Profile, plan.Profile) || !maps.Equal(current.Sources, plan.Sources) {
			return false
		}
		live, ok := f.lookup(current)
		return ok && live == want
	}
	if !stable() {
		return nil, c.ErrConflict
	}
	delay, err := f.probe(ctx, server.ID, want)
	if errors.Is(err, coreclient.ErrManifestMismatch) || !stable() {
		return nil, c.ErrConflict
	}
	if err != nil {
		return nil, err
	}
	if delay < 1 || delay > 5000 {
		return nil, coreclient.ErrManifestUnknown
	}
	return c.Check{DelayMS: delay}, nil
}
