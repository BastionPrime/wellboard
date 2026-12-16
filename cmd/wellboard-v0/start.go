package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/wellboard/wellboard/internal/apply"
	"github.com/wellboard/wellboard/internal/cli"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
	"os"
	"os/exec"
	"strings"
	"time"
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

func startRuntime(v store.Vault, rt apply.Local) (err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for rt.Core.Health(ctx) != nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	j, err := v.Read()
	fresh := errors.Is(err, os.ErrNotExist)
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
	}
	if err != nil {
		return err
	}
	// A manager-only respawn may find the committed revision already loaded.
	if !fresh {
		p, e := cli.ReadProfile(bytes.NewReader(c.Profile))
		if e != nil {
			return e
		}
		if err = checkPrerequisite(ctx, p); err != nil {
			return err
		}
		core, _, e := rt.Compile(ctx, c.Plan)
		if e != nil {
			return e
		}
		probe, stop := context.WithTimeout(ctx, time.Second)
		check := rt.Core.VerifyManifest(probe, core)
		stop()
		if check == nil {
			return rt.Health(ctx, c.Plan)
		}
	}
	if err = rt.Validate(ctx, c.Plan); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = rt.SafeMode(context.Background())
		}
	}()
	if err = rt.Install(ctx, c.Plan); err != nil {
		return err
	}
	if fresh {
		return apply.NewSafe(v, rt, 0).Bootstrap(c, rev)
	}
	return rt.Health(ctx, c.Plan)
}
