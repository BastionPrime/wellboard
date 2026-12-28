package profilecmd

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/wellboard/wellboard/internal/cli"
	"github.com/wellboard/wellboard/internal/migration"
	"github.com/wellboard/wellboard/internal/model"
)

func (h helper) runInitial(args []string, in io.Reader, out io.Writer, inspect func(context.Context) (setupPreview, error), check func(context.Context, string) error) int {
	geoDir := ""
	if len(args) == 5 && args[3] == "--geo-dir" && filepath.IsAbs(args[4]) {
		geoDir = args[4]
		args = args[:3]
	}
	return cli.RunMigration(args, in, out, func(archive, dest string, password []byte) (migration.Inventory104, error) {
		return h.stageInitial(archive, dest, password, geoDir, inspect, check)
	})
}

func (h helper) stageInitial(archive, dest string, password []byte, geoDir string, inspect func(context.Context) (setupPreview, error), check func(context.Context, string) error) (migration.Inventory104, error) {
	return migration.StageInitial104(archive, dest, password, h.prepareInitial(geoDir, inspect, check))
}

func (h helper) prepareInitial(geoDir string, inspect func(context.Context) (setupPreview, error), check func(context.Context, string) error) func(string, model.Profile) error {
	return h.prepareCategories104(func(dest string, p model.Profile) error { return stageCategories104(geoDir, dest, p) }, inspect, check)
}

func (h helper) prepareCategories104(stageGeo func(string, model.Profile) error, inspect func(context.Context) (setupPreview, error), check func(context.Context, string) error) func(string, model.Profile) error {
	return h.prepareTimedProfile(stageGeo, inspect, check, nil, nil, profileWindows{prepare: 30 * time.Second})
}

type profileWindows struct {
	prepare time.Duration
	network time.Duration // Zero shares the original deadline.
}

func manualProfileWindows() profileWindows {
	return profileWindows{prepare: time.Minute, network: 30 * time.Second}
}

func (h helper) prepareTimedProfile(stageGeo func(string, model.Profile) error, inspect func(context.Context) (setupPreview, error), check func(context.Context, string) error, capture *trialCapture, report *manualCompileStats, limits profileWindows) func(string, model.Profile) error {
	return func(stage string, p model.Profile) error {
		stats := report
		start := time.Now()
		overall, stop := context.WithDeadline(context.Background(), start.Add(limits.prepare+limits.network))
		defer stop()
		ctx, cancel := context.WithDeadline(overall, start.Add(limits.prepare))
		defer cancel()
		if stats == nil {
			stats = &manualCompileStats{}
		}
		*stats = manualCompileStats{Phase: "inspect", Subscriptions: len(p.Subscriptions), Servers: len(p.Servers), Rules: len(p.Rules) + 1}
		defer func() {
			stats.Elapsed = time.Since(start).Milliseconds()
			stats.TimedOut = ctx.Err() == context.DeadlineExceeded
		}()
		preview, err := inspect(ctx)
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		h.current = filepath.Join(stage, "sources")
		h.vault = filepath.Join(stage, "profiles")
		// Manual preflight and installation enter before the normal CLI geo setup.
		if ips, sites := categoryTags(p); len(ips)+len(sites) > 0 {
			configureGeo(h.current)
		}
		stats.Phase = "categories"
		begin := time.Now()
		err = stageGeo(h.current, p)
		stats.Categories = time.Since(begin).Milliseconds()
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		stats.Phase = "profile"
		begin = time.Now()
		files, err := h.timedProfileFiles(preview, p, capture, stats)
		stats.Profile = time.Since(begin).Milliseconds()
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		stats.Phase = "write"
		begin = time.Now()
		err = writeInitial(stage, files)
		stats.Write = time.Since(begin).Milliseconds()
		if err != nil {
			return err
		}
		stats.Phase = "readback"
		f, err := os.Open(filepath.Join(stage, "baseline.json"))
		if err != nil {
			return err
		}
		defer f.Close()
		if _, err = cli.ReadProfile(f); err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if limits.network > 0 {
			cancel()
			var endNetwork context.CancelFunc
			ctx, endNetwork = context.WithTimeout(overall, limits.network)
			defer endNetwork()
		}
		begin = time.Now()
		defer func() { stats.Network = time.Since(begin).Milliseconds() }()
		stats.Phase = "network_check"
		if err = check(ctx, stage); err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		stats.Phase = "network_recheck"
		again, err := inspect(ctx)
		if err != nil || again != preview {
			return errSetupConflict
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		stats.Phase = "verified"
		return nil
	}
}
