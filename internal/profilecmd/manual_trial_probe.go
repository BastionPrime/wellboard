package profilecmd

import (
	"context"
	"encoding/hex"
	"errors"
	"time"
)

const manualTrialProbeLimit = 45 * time.Second

// probe must honor cancellation and finish before returning; it runs under the recovery locks.
func runManualTrialProbe(parent context.Context, limit time.Duration, guard func(context.Context) error, identity func(bool) (string, error), runtime func(context.Context) (active104, error), probe func(context.Context) error) error {
	if parent == nil || limit <= 0 || guard == nil || identity == nil || runtime == nil || probe == nil {
		return errSetupConflict
	}
	ctx, cancel := context.WithTimeout(parent, limit)
	defer cancel()
	verify := func() (active104, error) {
		if err := ctx.Err(); err != nil {
			return active104{}, err
		}
		if err := guard(ctx); err != nil {
			return active104{}, err
		}
		digest, err := identity(true)
		if err != nil {
			return active104{}, err
		}
		if err := ctx.Err(); err != nil {
			return active104{}, err
		}
		a, err := runtime(ctx)
		if err != nil {
			return active104{}, err
		}
		decoded, e := hex.DecodeString(digest)
		if e != nil || len(decoded) != 32 || a.digest != digest || a.revision != 1 || a.manager <= 1 || a.core <= 1 || a.manager == a.core {
			return active104{}, errSetupConflict
		}
		if err := ctx.Err(); err != nil {
			return active104{}, err
		}
		if err := guard(ctx); err != nil {
			return active104{}, err
		}
		return a, ctx.Err()
	}
	before, err := verify()
	if err != nil {
		return atSwitchStep("probe_before", err)
	}
	probeErr := probe(ctx)
	after, err := verify()
	if err == nil && after != before {
		err = errSetupConflict
	}
	return errors.Join(probeErr, atSwitchStep("probe_after", err))
}
