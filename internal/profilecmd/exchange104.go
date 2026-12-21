package profilecmd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/wellboard/wellboard/internal/cli"
	"github.com/wellboard/wellboard/internal/migration"
)

func verifyOff104() error {
	ctx, cancel := context.WithTimeout(context.Background(), 22*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/libexec/rpcd/wellboard.setup", "call", "status")
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	data, err := cmd.Output()
	var state struct {
		Enabled *bool `json:"enabled"`
		Manager *bool `json:"manager_running"`
		Core    *bool `json:"core_running"`
		Off     bool  `json:"off_verified"`
	}
	if err != nil || json.Unmarshal(data, &state) != nil || !state.Off || state.Enabled == nil || *state.Enabled || state.Manager == nil || *state.Manager || state.Core == nil || *state.Core {
		return errSetupConflict
	}
	return nil
}

func (h helper) runExchange(args []string, in io.Reader, out io.Writer) int {
	fail := func(code string) int { json.NewEncoder(out).Encode(map[string]string{"error": code}); return 1 }
	if len(args) == 0 || os.Geteuid() != 0 {
		return fail("invalid")
	}
	if args[0] == "migrate104-recovery-upgrade" {
		if len(args) != 3 || !filepath.IsAbs(args[1]) || !filepath.IsAbs(args[2]) {
			return fail("invalid")
		}
		if migration.CheckSwapTool104() != nil {
			return fail("migration_apk_unsupported")
		}
		return h.upgrade104(args, in, out)
	}
	geoDir := ""
	switch args[0] {
	case "migrate104-switch":
		if len(args) == 4 && args[2] == "--geo-dir" && filepath.IsAbs(args[3]) {
			geoDir = args[3]
		} else if len(args) != 2 {
			return fail("invalid")
		}
	case "migrate104-recovery-stage", "migrate104-recovery-preflight", "migrate104-recovery-prepare":
		if len(args) != 3 || !filepath.IsAbs(args[1]) || !filepath.IsAbs(args[2]) {
			return fail("invalid")
		}
	case "migrate104-recovery-watch":
		if len(args) != 1 {
			return fail("invalid")
		}
		return h.watch104()
	case "migrate104-recovery-activate", "migrate104-recovery-swap", "migrate104-recovery-confirm", "migrate104-recovery-probe", "migrate104-recovery-active", "migrate104-recovery-enable", "migrate104-recovery-tick", "migrate104-recovery-plan", "migrate104-recovery-from-candidate", "migrate104-recovery-rollback", "migrate104-recovery-services", "migrate104-revert", "migrate104-uci-save", "migrate104-recovery-check", "migrate104-recovery-install", "migrate104-uci-check", "migrate104-uci-restore":
		if len(args) != 1 {
			return fail("invalid")
		}
	default:
		return fail("invalid")
	}
	locks := serviceLocks104{}
	defer locks.close()
	switch args[0] {
	case "migrate104-recovery-stage", "migrate104-recovery-preflight", "migrate104-recovery-activate", "migrate104-recovery-swap", "migrate104-recovery-confirm", "migrate104-recovery-probe", "migrate104-recovery-active", "migrate104-recovery-from-candidate", "migrate104-recovery-tick", "migrate104-uci-save":
		if locks.acquire("/var/run", "wellboard-install") != nil {
			return fail("busy")
		}
	}
	for _, name := range []string{"wellboard-migration104", "procd_wellboard", "procd_wellboard-core", "procd_nikki"} {
		if locks.acquire("/var/lock", name) != nil {
			return fail("busy")
		}
	}
	if args[0] == "migrate104-recovery-stage" {
		if migration.CheckSwapTool104() != nil {
			return fail("migration_apk_unsupported")
		}
		if candidateFirewall104() != nil || firewall104(false) != nil {
			return fail("candidate_firewall_unsupported")
		}
		if cleanUCI104() != nil {
			return fail("rollback_config_pending")
		}
		return cli.RunMigration(args, in, out, func(source, candidate string, password []byte) (migration.Inventory104, error) {
			return migration.StageUpgrade104(source, candidate, password, func() (migration.ServicePIDs104, error) {
				if cleanUCI104() != nil {
					return migration.ServicePIDs104{}, errSetupConflict
				}
				return runningServices104()
			})
		})
	}
	actions := serviceActions104{plan: migration.RestoredServices104, read: runningServices104, off: stoppedUCI104, start: locks.start, pause: func() { time.Sleep(250 * time.Millisecond) }}
	resume := func() error {
		if _, err := actions.plan(); err != nil {
			return err
		}
		if err := firewall104(true); err != nil {
			return err
		}
		if err := actions.resume(); err != nil {
			return err
		}
		return firewall104(false)
	}
	if args[0] == "migrate104-recovery-activate" {
		return cli.RunMigration([]string{args[0], migration.PreparedArchive104, "/etc/wellboard"}, in, out, func(archive, live string, password []byte) (migration.Inventory104, error) {
			return h.activate104(locks, resume, archive, live, password)
		})
	}
	if args[0] == "migrate104-recovery-services" {
		if resume() != nil {
			return fail("rollback_services_failed")
		}
		if json.NewEncoder(out).Encode(map[string]bool{"ok": true}) != nil {
			return 1
		}
		return 0
	}
	if strings.HasPrefix(args[0], "migrate104-uci-") || strings.HasPrefix(args[0], "migrate104-recovery-") {
		return runUCI104(args, out, stoppedUCI104, resume, locks.stopTrial, locks.stopNikki)
	}
	const live = "/etc/wellboard"
	if args[0] == "migrate104-revert" {
		err := migration.Revert104(live, verifyOff104)
		if errors.Is(err, migration.ErrSnapshotPublished) {
			return fail("snapshot_published_unconfirmed")
		}
		if err != nil {
			return fail("revert_failed")
		}
		if json.NewEncoder(out).Encode(map[string]bool{"reverted": true}) != nil {
			return 1
		}
		return 0
	}
	return cli.RunMigration([]string{args[0], args[1], live}, in, out, func(archive, dest string, password []byte) (migration.Inventory104, error) {
		return migration.Switch104(archive, dest, password, h.prepareInitial(geoDir, inspectSetup, checkInitialNetwork), verifyOff104)
	})
}
