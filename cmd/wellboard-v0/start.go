package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/wellboard/wellboard/internal/apply"
	"github.com/wellboard/wellboard/internal/cli"
	"github.com/wellboard/wellboard/internal/coreclient"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
)

var errMesh = errors.New("activation blocked: missing or incompatible IPv4 mesh selector (priority 110, table 200); restore external routing and restart wellboard")

func checkPrerequisite(ctx context.Context, p model.Profile) error {
	out, err := exec.CommandContext(ctx, "ip", "-4", "-N", "rule", "show", "pref", "110").Output()
	if err != nil {
		return err
	}
	fields := strings.Fields(string(out))
	if len(fields) == 0 && p.Standalone() {
		return nil
	}
	if len(fields) == 9 && fields[7] == "proto" {
		fields = fields[:7]
	}
	if strings.Join(fields, " ") != "110: from all fwmark 0x64 lookup 200" {
		return errMesh
	}
	return nil
}

func requiresDeviceGuards(networkPlan []byte) (bool, error) {
	var expected struct {
		Guards []json.RawMessage `json:"device_guards"`
	}
	if err := json.Unmarshal(networkPlan, &expected); err != nil {
		return false, err
	}
	return len(expected.Guards) > 0, nil
}

func checkRunningPlan(ctx context.Context, v store.Vault, rt apply.Local, plan apply.Plan, networkPlan []byte, live coreclient.ManifestIdentity) (err error) {
	required, parseErr := requiresDeviceGuards(networkPlan)
	if parseErr == nil && !required {
		return rt.Health(ctx, plan)
	}
	defer func() {
		if err != nil {
			hold, stop := context.WithTimeout(context.Background(), 8*time.Second)
			defer stop()
			err = errors.Join(err, rt.SafeMode(hold))
		}
	}()
	network, ok := rt.Network.(interface {
		EnsureDeviceGuards(context.Context, []byte, coreclient.ManifestIdentity) error
	})
	if !ok || parseErr != nil {
		return coreclient.ErrManifestUnknown
	}
	j, e := v.Read()
	if e != nil {
		return e
	}
	head := j.History[0]
	if j.Pending || head.Revision != live.Revision || head.Digest != store.Digest(plan.Profile) || !maps.Equal(head.Sources, plan.Sources) {
		return coreclient.ErrManifestMismatch
	}
	if err := v.Check(j.History[:1]); err != nil {
		return err
	}
	if err := network.EnsureDeviceGuards(ctx, networkPlan, live); err != nil {
		return err
	}
	if actual, e := rt.Core.SettledManifest(ctx); e != nil {
		return e
	} else if actual != live {
		return coreclient.ErrManifestMismatch
	}
	return rt.Health(ctx, plan)
}

type rebindProof struct {
	Plan     apply.Plan         `json:"plan"`
	Previous string             `json:"previous"`
	Current  string             `json:"current"`
	Bindings *map[string]string `json:"bindings,omitempty"`
}

func proveDHCP(ctx context.Context, proof rebindProof) error {
	op := "verify-rebind"
	if proof.Previous == proof.Current {
		op = "verify-dhcp-return"
	}
	return invoke(ctx, op, proof, nil)
}

type startupError struct {
	phase string
	cause error
}

func (e *startupError) Error() string { return "manager startup failed" }
func (e *startupError) Unwrap() error { return e.cause }

func startRuntime(v store.Vault, rt apply.Local) error {
	return waitForDHCP(context.Background(), 2*time.Second, func() error { return startWithProof(v, rt, proveDHCP) })
}

// A crash can leave the initial revision in Core before Bootstrap writes the
// journal. Core rejects a second submission, even if its digest is identical.
func resumeInitialNetwork(ctx context.Context, rt apply.Local, plan apply.Plan, revision uint64) (bool, error) {
	live, err := rt.Core.SettledManifest(ctx)
	if err != nil {
		var status *coreclient.HTTPError
		if errors.As(err, &status) && status.StatusCode == 404 {
			return false, nil
		}
		return false, err
	}
	core, network, err := rt.Compile(ctx, plan)
	if err != nil {
		return false, err
	}
	want, ok := coreclient.Identify(core)
	if !ok || want.Revision != revision || want != live {
		return false, coreclient.ErrManifestMismatch
	}
	verify := func() error {
		now, err := rt.Core.SettledManifest(ctx)
		if err != nil {
			return err
		}
		if now != want {
			return coreclient.ErrManifestMismatch
		}
		return ctx.Err()
	}
	if err := rt.Network.Check(ctx, network); err != nil {
		return false, err
	}
	if err := verify(); err != nil {
		return false, err
	}
	if err := rt.Network.Prepare(ctx, network); err != nil {
		return false, err
	}
	if err := rt.Core.Health(ctx); err != nil {
		return false, err
	}
	if err := verify(); err != nil {
		return false, err
	}
	if err := rt.Network.Activate(ctx); err != nil {
		return false, err
	}
	if err := verify(); err != nil {
		return false, err
	}
	return true, nil
}

func startWithProof(v store.Vault, rt apply.Local, prove func(context.Context, rebindProof) error) (err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	phase := "core-ready"
	defer func() {
		if err != nil {
			err = &startupError{phase, err}
		}
	}()
	for rt.Core.Health(ctx) != nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	phase = "profile"
	j, err := v.Read()
	fresh := errors.Is(err, os.ErrNotExist)
	protect := fresh
	defer func() {
		if protect && err != nil {
			hold, stop := context.WithTimeout(context.Background(), 15*time.Second)
			defer stop()
			if holdErr := rt.SafeMode(hold); holdErr != nil {
				err = errors.Join(err, errStartupHold, holdErr)
			}
		}
	}()
	var c apply.Change
	var rev uint64
	if fresh {
		f, e := os.Open(os.Getenv("WB_BASELINE"))
		if e != nil {
			return e
		}
		defer f.Close()
		p, e := cli.ReadProfile(f)
		if e != nil {
			return e
		}
		if err = checkPrerequisite(ctx, p); err != nil {
			return err
		}
		phase = "resolve"
		c, e = resolve(ctx, p)
		if e != nil {
			return e
		}
		c.Profile, err = json.Marshal(p)
		rev = p.Revision
	} else if err == nil {
		if j.Pending {
			return nil
		} // Recover owns the rollback.
		s := j.History[0]
		c.Profile, err = v.Profile(s)
		c.Sources = s.Sources
		if c.Sources == nil {
			c.Sources = map[string]string{}
		}
	}
	if err != nil {
		return err
	}
	phase = "reconcile"
	// A manager-only respawn may find the committed revision already loaded.
	if !fresh {
		p, e := cli.ReadProfile(bytes.NewReader(c.Profile))
		if e != nil {
			return e
		}
		if err = checkPrerequisite(ctx, p); err != nil {
			return err
		}
		core, networkPlan, e := rt.Compile(ctx, c.Plan)
		if e != nil {
			return e
		}
		want, ok := coreclient.Identify(core)
		if !ok || want.Revision != p.Revision || p.Revision != j.History[0].Revision || p.ID != j.History[0].ID {
			return coreclient.ErrManifestMismatch
		}
		live, readErr := rt.Core.SettledManifest(ctx)
		var httpErr *coreclient.HTTPError
		switch {
		case readErr != nil:
			if !errors.As(readErr, &httpErr) || httpErr.StatusCode != 404 {
				return readErr
			}
		case dhcpHeld(ctx, rt, p.ID, live):
			if live.Revision != p.Revision {
				return coreclient.ErrManifestMismatch
			}
			if live != want {
				return errDHCPWait
			}
			return recoverDHCP(ctx, v, rt, p, c.Plan, networkPlan, live, prove)
		case live == want:
			return checkRunningPlan(ctx, v, rt, c.Plan, networkPlan, live)
		case live.Revision == p.Revision:
			protected := false
			defer func() {
				if err != nil && !protected {
					hold, stop := context.WithTimeout(context.Background(), 5*time.Second)
					defer stop()
					err = errors.Join(err, rt.SafeMode(hold))
				}
			}()
			if err := v.Check(j.History); err != nil {
				return err
			}
			network, ok := rt.Network.(interface {
				VerifyActive(context.Context, string, uint64, bool) error
			})
			if !ok {
				return coreclient.ErrManifestUnknown
			}
			if err := network.VerifyActive(ctx, p.ID, p.Revision, p.Standalone()); err != nil {
				return err
			}
			if err := prove(ctx, rebindProof{Plan: c.Plan, Previous: live.SHA256, Current: want.SHA256}); err != nil {
				if guard, ok := rt.Network.(dhcpGuard); ok && len(p.Devices) > 0 {
					if again, e := rt.Core.SettledManifest(ctx); e == nil && again == live && guard.DHCPHold(ctx, p.ID, live) == nil {
						protected = true
						return errDHCPWait
					}
				}
				return err
			}
			if again, err := rt.Core.SettledManifest(ctx); err != nil {
				return err
			} else if again != live {
				return coreclient.ErrManifestMismatch
			}
			sm := apply.NewSafe(v, rt, p.Revision)
			if err := sm.Recover(); err != nil {
				return err
			}
			status, rebindErr := sm.Rebind(p.Revision, c.Plan, live.SHA256, want.SHA256)
			if rebindErr != nil && status.Revision > p.Revision && (status.State == "ROLLED_BACK" || status.State == "COMMITTED") {
				protected = true
			}
			return rebindErr
		case live.Revision > p.Revision:
			return coreclient.ErrManifestMismatch
		}
	}
	resumed := false
	if fresh {
		phase = "resume-initial"
		resumed, err = resumeInitialNetwork(ctx, rt, c.Plan, rev)
		if err != nil {
			return err
		}
	}
	if !resumed {
		phase = "validate"
		validateErr := rt.Validate(ctx, c.Plan)
		var rejection *coreclient.HTTPError
		if validateErr != nil && !(fresh && errors.As(validateErr, &rejection) && rejection.StatusCode == 422) {
			return validateErr
		}
		if fresh {
			phase = "resume-initial"
			resumed, err = resumeInitialNetwork(ctx, rt, c.Plan, rev)
			if err != nil {
				return err
			}
		}
		if !resumed && validateErr != nil {
			phase = "validate"
			return validateErr
		}
	}
	if !resumed {
		protect = true
		phase = "install"
		if err = rt.Install(ctx, c.Plan); err != nil {
			return err
		}
	}
	if fresh {
		phase = "bootstrap"
		return apply.NewSafe(v, rt, 0).BootstrapContext(ctx, c, rev)
	}
	phase = "health"
	return rt.Health(ctx, c.Plan)
}
