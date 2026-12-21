package netclient

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"

	"github.com/wellboard/wellboard/internal/coreclient"
)

func (Client) EnsureDeviceGuards(ctx context.Context, plan []byte, id coreclient.ManifestIdentity) error {
	return ensureGuards(ctx, "ensure-device-guards", plan, id)
}

func (Client) EnsureHeldDeviceGuards(ctx context.Context, plan []byte, id coreclient.ManifestIdentity) error {
	return ensureGuards(ctx, "ensure-held-device-guards", plan, id)
}

func ensureGuards(ctx context.Context, op string, plan []byte, id coreclient.ManifestIdentity) error {
	data, err := json.Marshal(struct {
		Network json.RawMessage `json:"network"`
		SHA256  string          `json:"sha256"`
	}{plan, id.SHA256})
	if err != nil {
		return err
	}
	return run(ctx, op, data, nil)
}

func rebind(ctx context.Context, op string, plan []byte, previous string, target coreclient.ManifestIdentity) error {
	data, err := json.Marshal(struct {
		Network  json.RawMessage `json:"network"`
		SHA256   string          `json:"sha256"`
		Previous string          `json:"previous"`
	}{plan, target.SHA256, previous})
	if err != nil {
		return err
	}
	return run(ctx, op, data, nil)
}

func (Client) PrepareRebind(ctx context.Context, plan []byte, previous string, target coreclient.ManifestIdentity) (bool, error) {
	err := rebind(ctx, "rebind-prepare", plan, previous, target)
	var exit *exec.ExitError
	if ctx.Err() == nil && errors.As(err, &exit) && exit.ExitCode() == 47 {
		return false, nil
	}
	return err == nil, err
}

func (Client) ActivateRebind(ctx context.Context, plan []byte, previous string, target coreclient.ManifestIdentity) error {
	return rebind(ctx, "rebind-activate", plan, previous, target)
}

func dhcp(ctx context.Context, op, profile string, id coreclient.ManifestIdentity) error {
	data, err := json.Marshal(struct {
		Profile string `json:"profile_id"`
		coreclient.ManifestIdentity
	}{profile, id})
	if err != nil {
		return err
	}
	return run(ctx, op, data, nil)
}
func (Client) DHCPHold(ctx context.Context, profile string, id coreclient.ManifestIdentity) error {
	return dhcp(ctx, "dhcp-hold", profile, id)
}
func (Client) DHCPHeld(ctx context.Context, profile string, id coreclient.ManifestIdentity) bool {
	return dhcp(ctx, "dhcp-held", profile, id) == nil
}
func (Client) DHCPRecover(ctx context.Context, profile string, id coreclient.ManifestIdentity) error {
	return dhcp(ctx, "dhcp-recover", profile, id)
}
