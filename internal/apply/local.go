package apply

import (
	"context"
	"errors"

	"github.com/wellboard/wellboard/internal/coreclient"
)

// Compile must validate and derive both artifacts from the same immutable
// profile and its pinned offline sources. Probe checks revision and LAN/DNS
// reachability against the baseline; process liveness alone is insufficient.
type Local struct {
	Core    *coreclient.Client
	Network interface {
		Check(context.Context, []byte) error
		Prepare(context.Context, []byte) error
		Activate(context.Context) error
		Health(context.Context) error
		Hold(context.Context) error
	}
	Compile func(context.Context, Plan) (core, network []byte, err error)
	Probe   func(context.Context, Plan) error
}

func (l Local) Validate(ctx context.Context, p Plan) error {
	if l.Network == nil || l.Probe == nil || l.Core == nil || l.Compile == nil {
		return errors.New("missing runtime adapter")
	}
	core, net, e := l.Compile(ctx, p)
	if e != nil {
		return e
	}
	if _, baseline := ctx.Value(baselineKey{}).(bool); baseline {
		e = l.Core.VerifyManifest(ctx, core)
	} else {
		e = l.Core.CheckManifest(ctx, core)
	}
	if e != nil {
		return e
	}
	return l.Network.Check(ctx, net)
}

func (l Local) Install(ctx context.Context, p Plan) error {
	if l.Network == nil || l.Probe == nil || l.Core == nil || l.Compile == nil {
		return errors.New("missing runtime adapter")
	}
	core, net, e := l.Compile(ctx, p)
	if e != nil {
		return e
	}
	if e = l.Network.Prepare(ctx, net); e != nil {
		return e
	}
	if e = l.Core.ApplyManifest(ctx, core); e != nil {
		return e
	}
	if receipt, ok := ctx.Value(installedKey{}).(*coreclient.ManifestIdentity); ok {
		*receipt, _ = coreclient.Identify(core)
	}
	if e = l.Core.Health(ctx); e != nil {
		return e
	}
	return l.Network.Activate(ctx)
}

func (l Local) Health(ctx context.Context, p Plan) error {
	core, _, err := l.Compile(ctx, p)
	if err != nil {
		return err
	}
	// Install already confirmed the identity via PUT 204 or reconciliation.
	// An unavailable read cannot contradict it; a verified mismatch still can.
	receipt, _ := ctx.Value(installedKey{}).(*coreclient.ManifestIdentity)
	want, valid := coreclient.Identify(core)
	installed := valid && receipt != nil && *receipt == want
	if err = l.Core.VerifyManifest(ctx, core); err != nil && !(installed && errors.Is(err, coreclient.ErrManifestUnavailable)) {
		return err
	}
	if e := l.Core.Health(ctx); e != nil {
		return e
	}
	if e := l.Network.Health(ctx); e != nil {
		return e
	}
	return l.Probe(ctx, p)
}

func (l Local) SafeMode(ctx context.Context) error { return l.Network.Hold(ctx) }
