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
	return h.prepareProfileFiles(stageGeo, inspect, check, nil)
}

func (h helper) prepareProfileFiles(stageGeo func(string, model.Profile) error, inspect func(context.Context) (setupPreview, error), check func(context.Context, string) error, capture *trialCapture) func(string, model.Profile) error {
	return func(stage string, p model.Profile) error {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		preview, err := inspect(ctx)
		if err != nil {
			return err
		}
		h.current = filepath.Join(stage, "sources")
		h.vault = filepath.Join(stage, "profiles")
		if err = stageGeo(h.current, p); err != nil {
			return err
		}
		files, err := h.profileFiles(preview, p, capture)
		if err != nil {
			return err
		}
		if err = writeInitial(stage, files); err != nil {
			return err
		}
		f, err := os.Open(filepath.Join(stage, "baseline.json"))
		if err != nil {
			return err
		}
		defer f.Close()
		if _, err = cli.ReadProfile(f); err != nil {
			return err
		}
		if err = check(ctx, stage); err != nil {
			return err
		}
		again, err := inspect(ctx)
		if err != nil || again != preview {
			return errSetupConflict
		}
		return ctx.Err()
	}
}
