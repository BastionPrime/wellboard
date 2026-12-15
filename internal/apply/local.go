package apply

import (
	"context"
	"errors"

	"github.com/wellboard/wellboard/internal/coreclient"
	"github.com/wellboard/wellboard/internal/netclient"
)

// Compile must validate and derive both artifacts from the same immutable
// profile and its pinned offline sources. Probe checks revision and LAN/DNS
// reachability against the baseline; process liveness alone is insufficient.
type Local struct {
	Core    *coreclient.Client
	Network netclient.Client
	Compile func(context.Context, Plan) (core, network []byte, err error)
	Probe   func(context.Context, Plan) error
}

func (l Local) Validate(ctx context.Context, p Plan) error {
	if l.Probe == nil || l.Core == nil || l.Compile == nil {
		return errors.New("missing runtime adapter")
	}
	core, net, e := l.Compile(ctx, p)
	if e != nil {
		return e
	}
	if e = l.Core.CheckManifest(ctx, core); e != nil {
		return e
	}
	return l.Network.Check(ctx, net)
}

func (l Local) Install(ctx context.Context, p Plan) error {
	if l.Probe == nil || l.Core == nil || l.Compile == nil {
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
	if e = l.Core.Health(ctx); e != nil {
		return e
	}
	return l.Network.Activate(ctx)
}

func (l Local) Health(ctx context.Context, p Plan) error {
	if e := l.Core.Health(ctx); e != nil {
		return e
	}
	if e := l.Network.Health(ctx); e != nil {
		return e
	}
	return l.Probe(ctx, p)
}

func (l Local) SafeMode(ctx context.Context) error { return l.Network.Hold(ctx) }
