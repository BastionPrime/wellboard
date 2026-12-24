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

	"github.com/wellboard/wellboard/internal/migration"
	"github.com/wellboard/wellboard/internal/model"
)

func idleService104(name string, raw []byte) bool {
	var reply map[string]struct {
		Instances struct{} `json:"instances"`
	}
	if !model.StrictJSON(raw, &reply) || reply == nil {
		return false
	}
	_, ok := reply[name]
	return len(reply) == 0 || len(reply) == 1 && ok
}

func cleanUCI104() error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return uciReady104("/var/run/rpcd", func(path string, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, path, args...)
		cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
		cmd.WaitDelay = time.Second
		return cmd.Output()
	})
}

func uciReady104(dir string, run firewallRun104) error {
	if changes, err := run("/sbin/uci", "-q", "changes"); err != nil || len(changes) != 0 {
		return errSetupConflict
	}
	// rpcd isolates LuCI edits from the default UCI cursor.
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.IsDir() {
		return errSetupConflict
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return errSetupConflict
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "uci-") && name != "snapshot-files" && name != "snapshot-delta" {
			continue
		}
		if !entry.IsDir() {
			return errSetupConflict
		}
		files, err := os.ReadDir(filepath.Join(dir, name))
		if err != nil {
			return errSetupConflict
		}
		for _, file := range files {
			st, err := file.Info()
			if err != nil || !st.Mode().IsRegular() || st.Size() != 0 || !strings.HasPrefix(name, "uci-") {
				return errSetupConflict
			}
		}
	}
	return nil
}

func stoppedUCI104() error { return stoppedUCIWithTrial104(false) }

func stoppedUCIWithTrial104(underTrialLock bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	run := func(path string, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, path, args...)
		cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
		return cmd.Output()
	}
	for _, name := range []string{"wellboard", "wellboard-core", "nikki"} {
		data, err := run("/bin/ubus", "-t", "2", "call", "service", "list", `{"name":"`+name+`"}`)
		if err != nil || !idleService104(name, data) {
			return errSetupConflict
		}
	}
	if pids, err := run("/bin/pidof", "wellboard", "wellboard-core", "mihomo", "nikki-mihomo"); err == nil {
		if !underTrialLock || !trialShellsOnly(pids, func(pid string) bool {
			path := "/proc/" + pid + "/exe"
			exe, e := os.Readlink(path)
			if e != nil || exe != "/bin/busybox" {
				return false
			}
			running, e := os.Stat(path)
			bin, b := os.Stat("/bin/busybox")
			return e == nil && b == nil && os.SameFile(running, bin)
		}) {
			return errSetupConflict
		}
	} else if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 || len(pids) != 0 {
		return errSetupConflict
	}
	for _, path := range []string{"/var/run/nikki/started.flag", "/var/run/nikki/bridge_nf_call_iptables.flag", "/var/run/nikki/bridge_nf_call_ip6tables.flag", "/etc/wellboard/.startup-pending", "/etc/.wellboard-manual-startup-pending", "/var/run/wellboard-net/current"} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return errSetupConflict
		}
	}
	if trials, err := filepath.Glob("/var/run/wellboard/trial.??????"); err != nil || len(trials) != 0 {
		return errSetupConflict
	}
	changes, err := run("/sbin/uci", "-q", "changes")
	if err != nil || len(changes) != 0 {
		return errSetupConflict
	}
	tables, err := run("/usr/sbin/nft", "list", "tables")
	if err != nil || !clearTables104(string(tables)) {
		return errSetupConflict
	}
	return ctx.Err()
}

func clearTables104(tables string) bool {
	for _, line := range strings.Split(strings.TrimSpace(tables), "\n") {
		if line == "" {
			continue
		}
		f := strings.Fields(line)
		if len(f) != 3 || f[0] != "table" || strings.ContainsAny(f[2], `"\\`) || f[2] == "nikki" || f[2] == "wellboard" {
			return false
		}
	}
	return true
}

func runUCI104(args []string, out io.Writer, off, resume, stop, stopNikki func() error) int {
	fail := func(code string) int { json.NewEncoder(out).Encode(map[string]string{"error": code}); return 1 }
	const etc = "/etc"
	var err error
	if (args[0] == "migrate104-recovery-preflight" || args[0] == "migrate104-recovery-swap") && migration.CheckSwapTool104() != nil {
		return fail("migration_apk_unsupported")
	}
	if args[0] == "migrate104-recovery-preflight" {
		if candidateFirewall104() != nil || firewall104(false) != nil {
			return fail("candidate_firewall_unsupported")
		}
		if cleanUCI104() != nil {
			return fail("rollback_config_pending")
		}
		before, err := runningServices104()
		if err != nil || before.WellBoard != 0 {
			return fail("migration_service_conflict")
		}
		budget, err := migration.Preflight104(args[1], args[2])
		if errors.Is(err, migration.ErrNikkiSources104) {
			return fail("migration_nikki_sources_invalid")
		}
		if errors.Is(err, migration.ErrUpgradeSpace104) {
			json.NewEncoder(out).Encode(map[string]any{"error": "migration_space_unavailable", "space": budget})
			return 1
		}
		if err != nil {
			return fail("migration_preflight_failed")
		}
		feeds, e := migration.ReadNikkiSources104()
		if e != nil {
			return fail("migration_nikki_sources_invalid")
		}
		if _, e := migrationGeo104(&feeds, before.NikkiLAN != "" && before.NikkiLAN != "router-only:"); e != nil {
			if errors.Is(e, migration.ErrNikkiRules104) {
				return fail("migration_nikki_rules_invalid")
			}
			return fail("migration_geo_unavailable")
		}
		if after, e := runningServices104(); e != nil || after != before || cleanUCI104() != nil {
			return fail("migration_service_conflict")
		}
		if json.NewEncoder(out).Encode(map[string]any{"ok": true, "space": budget}) != nil {
			return 1
		}
		return 0
	}
	if args[0] != "migrate104-recovery-prepare" && migration.VerifyRecovery104() != nil {
		return fail("rollback_copy_invalid")
	}
	// Once the candidate is gone, its archives must not block legacy restoration.
	swap := args[0] == "migrate104-recovery-swap"
	if (swap || args[0] == "migrate104-recovery-check" || args[0] == "migrate104-uci-save") && migration.VerifyCandidateKit104() != nil {
		return fail("rollback_candidate_invalid")
	}
	if (swap || args[0] == "migrate104-recovery-prepare" || args[0] == "migrate104-uci-save" || args[0] == "migrate104-recovery-check") && candidateFirewall104() != nil {
		return fail("candidate_firewall_unsupported")
	}
	rollback := func() error {
		return migration.RunRollback104(func() error { return guardRollback104(func() error { return migration.Rollback104(off, resume) }) })
	}
	candidate := func() error {
		return guardRollback104(func() error { return migration.RollbackCandidate104(off, resume, stop) })
	}
	switch args[0] {
	case "migrate104-recovery-confirm":
		err = confirmActive104()
		if errors.Is(err, migration.ErrRollbackFailed104) {
			return fail("transit_guard_unverified")
		}
		if err != nil && !errors.Is(err, migration.ErrSnapshotPublished) {
			return fail("candidate_confirmation_refused")
		}
	case "migrate104-recovery-probe":
		if probeTraffic104() != nil {
			return fail("candidate_traffic_unavailable")
		}
	case "migrate104-recovery-active":
		if stableActive104(readActive104) != nil {
			return fail("candidate_not_active")
		}
	case "migrate104-recovery-enable":
		err = migration.InstallWatch104()
	case "migrate104-recovery-tick":
		state, err := migration.RecoverTrial104(candidate)
		if err != nil {
			return fail("rollback_incomplete")
		}
		if json.NewEncoder(out).Encode(map[string]string{"trial": state}) != nil {
			return 1
		}
		return 0
	case "migrate104-recovery-from-candidate":
		if migration.RunRollback104(candidate) != nil {
			return fail("rollback_incomplete")
		}
	case "migrate104-recovery-plan":
		if migration.CheckCandidatePlan104(off) != nil {
			return fail("rollback_plan_rejected")
		}
	case "migrate104-recovery-rollback":
		if rollback() != nil {
			return fail("rollback_incomplete")
		}
	case "migrate104-recovery-prepare":
		err = migration.PrepareRecovery104(args[1], args[2], runningServices104)
		if errors.Is(err, migration.ErrUpgradeSpace104) {
			return fail("migration_space_unavailable")
		}
		if err != nil && !errors.Is(err, migration.ErrRollbackExists) && !errors.Is(err, migration.ErrSnapshotPublished) {
			return fail("rollback_prepare_failed")
		}
	case "migrate104-recovery-install":
		if err = migration.InstallLegacy104(off); err != nil {
			return fail("rollback_install_failed")
		}
	case "migrate104-recovery-check":
	case "migrate104-uci-save", "migrate104-recovery-swap":
		if firewall104(false) != nil {
			return fail("rollback_firewall_unavailable")
		}
		if migration.CheckRecoveryBaseline104() != nil {
			return fail("uci_transition_refused")
		}
		report, checkErr := migration.CheckUpgrade104(migration.Recovery104+"/kit", migration.Recovery104+"/candidate")
		if checkErr != nil {
			return fail("rollback_check_failed")
		}
		if report.CheckSpace104(0) != nil {
			return fail("migration_space_unavailable")
		}
		if migration.CheckPreparedArchive104(swap) != nil {
			return fail("migration_archive_mismatch")
		}
		lan, policy, readErr := migration.PreparedLAN104()
		if readErr != nil {
			return fail("rollback_copy_invalid")
		}
		handoff := handoff104{lan: lan, policy: policy, clean: cleanUCI104, read: runningServices104, off: off, watch: startWatch104, stop: stopNikki, baseline: migration.CheckRecoveryBaseline104, ready: migration.RestoredServices104, pending: migration.PendingTransit104, run: nftTransit104}
		err = migration.SaveOrRollback104(handoff.check, rollback, handoff.begin)
		if err == nil && swap {
			guard := func() error {
				if !migrationStartAllowed104(false) || cleanUCI104() != nil || off() != nil {
					return errSetupConflict
				}
				if handoff.lan != "" {
					return handoff.protected()
				}
				return nil
			}
			if err = migration.SwapPackages104(guard); err != nil {
				if migration.RunRollback104(candidate) != nil {
					return fail("rollback_incomplete")
				}
				return fail("migration_failed_rolled_back")
			}
		}

		if errors.Is(err, migration.ErrReverted104) {
			return fail("migration_failed_rolled_back")
		}
		if errors.Is(err, migration.ErrRollbackFailed104) {
			return fail("rollback_incomplete")
		}
	case "migrate104-uci-check":
		if err = off(); err == nil {
			err = migration.CheckCandidateUCI104(etc)
		}
	case "migrate104-uci-restore":
		if migration.LegacyInstalled104() != nil {
			return fail("rollback_inventory_mismatch")
		}
		err = migration.RestoreWithBoot104(etc, off)
	default:
		return fail("invalid")
	}
	switch err {
	case nil:
		if json.NewEncoder(out).Encode(map[string]bool{"ok": true}) != nil {
			return 1
		}
		return 0
	case migration.ErrSnapshotPublished:
		return fail("snapshot_published_unconfirmed")
	case migration.ErrRollbackExists:
		return fail("migration_copy_retained")
	case migration.ErrAPKConfigConflict:
		return fail("rollback_config_pending")
	default:
		return fail("uci_transition_refused")
	}
}
