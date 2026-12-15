// Package netclient delegates all policy handling to the WB-02 helper.
package netclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"time"
)

type Client struct{}

func run(ctx context.Context, op string, plan []byte, out *bytes.Buffer) error {
	args := []string{op}
	if plan != nil {
		if !json.Valid(plan) {
			return errors.New("invalid network plan")
		}
		f, e := os.CreateTemp("/var/run", "wb-plan-")
		if e != nil {
			return e
		}
		defer os.Remove(f.Name())
		_, e = f.Write(plan)
		if ce := f.Close(); e == nil {
			e = ce
		}
		if e != nil {
			return e
		}
		args = append(args, f.Name())
	}
	cmd := exec.CommandContext(ctx, "/usr/share/wellboard/network", args...)
	cmd.WaitDelay = time.Second
	if out != nil {
		cmd.Stdout = out
	}
	return cmd.Run()
}

func (Client) Check(ctx context.Context, p []byte) error {
	return run(ctx, "check", append([]byte{}, p...), nil)
}

func (Client) Prepare(ctx context.Context, p []byte) error {
	return run(ctx, "prepare", append([]byte{}, p...), nil)
}

func (Client) Activate(ctx context.Context) error { return run(ctx, "activate", nil, nil) }
func (Client) Hold(ctx context.Context) error     { return run(ctx, "hold", nil, nil) }
func (Client) Health(ctx context.Context) error {
	var b bytes.Buffer
	if e := run(ctx, "status", nil, &b); e != nil {
		return e
	}
	var s struct {
		ProfileID   string `json:"profile_id"`
		Revision    uint64
		GuardsReady bool `json:"guards_ready"`
		Drift       bool
		Phase       string
		NFT         map[string]any
	}
	if json.Unmarshal(b.Bytes(), &s) != nil || !(s.ProfileID != "" && s.Revision > 0 && s.GuardsReady && !s.Drift || s.Phase == "active" && len(s.NFT) > 0) {
		return errors.New("network not active")
	}
	return nil
}
