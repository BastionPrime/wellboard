package main

import (
	"context"
	"errors"
	"maps"
	"time"

	"github.com/wellboard/wellboard/internal/apply"
	"github.com/wellboard/wellboard/internal/coreclient"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
)

var errDHCPWait = errors.New("waiting for confirmed DHCP bindings")

type dhcpGuard interface {
	DHCPHold(context.Context, string, coreclient.ManifestIdentity) error
	DHCPHeld(context.Context, string, coreclient.ManifestIdentity) bool
	DHCPRecover(context.Context, string, coreclient.ManifestIdentity) error
}

func dhcpHeld(ctx context.Context, rt apply.Local, profile string, id coreclient.ManifestIdentity) bool {
	g, ok := rt.Network.(dhcpGuard)
	return ok && g.DHCPHeld(ctx, profile, id)
}

func waitForDHCP(ctx context.Context, delay time.Duration, start func() error) error {
	for {
		err := start()
		if !errors.Is(err, errDHCPWait) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}

func recoverDHCP(ctx context.Context, v store.Vault, rt apply.Local, p model.Profile, plan apply.Plan, networkPlan []byte, live coreclient.ManifestIdentity, prove func(context.Context, rebindProof) error) error {
	guard, ok := rt.Network.(dhcpGuard)
	if !ok || len(p.Devices) == 0 {
		return coreclient.ErrManifestMismatch
	}
	if err := prove(ctx, rebindProof{Plan: plan, Previous: live.SHA256, Current: live.SHA256}); err != nil {
		return errDHCPWait
	}
	if err := rt.Probe(ctx, plan); err != nil {
		return err
	}
	j, err := v.Read()
	if err != nil {
		return err
	}
	head := j.History[0]
	if j.Pending || head.ID != p.ID || head.Revision != live.Revision || head.Digest != store.Digest(plan.Profile) || !maps.Equal(head.Sources, plan.Sources) {
		return coreclient.ErrManifestMismatch
	}
	if err := v.Check(j.History); err != nil {
		return err
	}
	if again, err := rt.Core.SettledManifest(ctx); err != nil || again != live {
		return coreclient.ErrManifestMismatch
	}
	required, err := requiresDeviceGuards(networkPlan)
	if err != nil {
		return err
	}
	if required {
		updater, ok := rt.Network.(interface {
			EnsureHeldDeviceGuards(context.Context, []byte, coreclient.ManifestIdentity) error
		})
		if !ok {
			return coreclient.ErrManifestUnknown
		}
		if err := updater.EnsureHeldDeviceGuards(ctx, networkPlan, live); err != nil {
			return err
		}
		if !guard.DHCPHeld(ctx, p.ID, live) {
			return coreclient.ErrManifestMismatch
		}
	}
	err = guard.DHCPRecover(ctx, p.ID, live)
	if err == nil {
		err = rt.Health(ctx, plan)
	}
	if err == nil {
		return nil
	}
	// The helper could have activated nft before its response was lost.
	hold, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if guard.DHCPHeld(hold, p.ID, live) || guard.DHCPHold(hold, p.ID, live) == nil {
		return errDHCPWait
	}
	return errors.Join(err, rt.SafeMode(hold))
}
