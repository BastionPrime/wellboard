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
	Verified          *VerifiedManifest
	VerifyLeaseChange func(context.Context, Plan, string, string, *map[string]string) error
	LeaseSnapshot     func(context.Context, Plan, string) (map[string]string, error)
	Core              *coreclient.Client
	Network           interface {
		Check(context.Context, []byte) error
		Prepare(context.Context, []byte) error
		Activate(context.Context) error
		Health(context.Context) error
		Hold(context.Context) error
	}
	Compile func(context.Context, Plan) (core, network []byte, err error)
	Probe   func(context.Context, Plan) error
}

func (l Local) CaptureBindings(ctx context.Context, p Plan, digest string) (map[string]string, error) {
	if l.LeaseSnapshot == nil {
		return nil, nil
	}
	return l.LeaseSnapshot(ctx, p, digest)
}

func (l Local) VerifyRebindRecovery(ctx context.Context, p Plan, previous string, bindings *map[string]string) (string, error) {
	if l.VerifyLeaseChange == nil {
		return previous, nil
	}
	core, _, err := l.Compile(ctx, p)
	if err != nil {
		return "", err
	}
	id, ok := coreclient.Identify(core)
	if !ok {
		return "", coreclient.ErrManifestUnknown
	}
	if err := l.VerifyLeaseChange(ctx, p, previous, id.SHA256, bindings); err != nil {
		return "", err
	}
	return id.SHA256, ctx.Err()
}

func (l Local) compilePlan(ctx context.Context, p Plan) ([]byte, []byte, error) {
	core, network, err := l.Compile(ctx, p)
	if err != nil {
		return nil, nil, err
	}
	if digest, _ := ctx.Value(rebindKey{}).(string); digest != "" {
		id, ok := coreclient.Identify(core)
		if !ok || id.SHA256 != digest {
			return nil, nil, coreclient.ErrManifestMismatch
		}
	}
	return core, network, nil
}

func (l Local) Validate(ctx context.Context, p Plan) error {
	if l.Network == nil || l.Probe == nil || l.Core == nil || l.Compile == nil {
		return errors.New("missing runtime adapter")
	}
	core, net, e := l.compilePlan(ctx, p)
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

type deviceRebinder interface {
	PrepareRebind(context.Context, []byte, string, coreclient.ManifestIdentity) (bool, error)
	ActivateRebind(context.Context, []byte, string, coreclient.ManifestIdentity) error
}

func (l Local) Install(ctx context.Context, p Plan) error {
	if l.Network == nil || l.Probe == nil || l.Core == nil || l.Compile == nil {
		return errors.New("missing runtime adapter")
	}
	core, net, e := l.compilePlan(ctx, p)
	if e != nil {
		return e
	}
	previous, _ := ctx.Value(rebindPreviousKey{}).(string)
	target, valid := coreclient.Identify(core)
	rebinder, supported := l.Network.(deviceRebinder)
	scoped := false
	l.Verified.clear()
	if previous != "" && supported {
		if !valid || target.Revision < 2 {
			return coreclient.ErrManifestUnknown
		}
		active, err := l.Core.SettledManifest(ctx)
		if err != nil || active.Revision != target.Revision-1 || active.SHA256 != previous {
			return errors.Join(coreclient.ErrManifestUnknown, err)
		}
		scoped, e = rebinder.PrepareRebind(ctx, net, previous, target)
		if e != nil {
			return errors.Join(coreclient.ErrManifestUnknown, e)
		}
	}
	if !scoped {
		if e = l.Network.Prepare(ctx, net); e != nil {
			return e
		}
	}
	if e = l.Core.ApplyManifest(ctx, core); e != nil {
		return e
	}
	if receipt, ok := ctx.Value(installedKey{}).(*coreclient.ManifestIdentity); ok {
		*receipt = target
	}
	if e = l.Core.Health(ctx); e != nil {
		return e
	}
	if scoped {
		active, err := l.Core.SettledManifest(ctx)
		if err != nil || active != target {
			return errors.Join(coreclient.ErrManifestUnknown, err)
		}
		if l.VerifyLeaseChange != nil {
			if err := l.VerifyLeaseChange(ctx, p, previous, target.SHA256, nil); err != nil {
				return err
			}
		}
		if err := rebinder.ActivateRebind(ctx, net, previous, target); err != nil {
			return errors.Join(coreclient.ErrManifestUnknown, err)
		}
		return nil
	}
	return l.Network.Activate(ctx)
}

func (l Local) Health(ctx context.Context, p Plan) error {
	core, _, err := l.compilePlan(ctx, p)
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
	if err := l.Probe(ctx, p); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if valid && l.Verified != nil {
		l.Verified.record(p, want)
	}
	return nil
}

func (l Local) SafeMode(ctx context.Context) error {
	l.Verified.clear()
	return l.Network.Hold(ctx)
}
