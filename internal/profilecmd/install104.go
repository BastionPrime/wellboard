package profilecmd

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/wellboard/wellboard/internal/cli"
	"github.com/wellboard/wellboard/internal/migration"
	"github.com/wellboard/wellboard/internal/model"
)

func (h helper) upgrade104(args []string, in io.Reader, out io.Writer) int {
	return cli.RunMigration(args, in, out, func(source, candidate string, password []byte) (migration.Inventory104, error) {
		var empty migration.Inventory104
		var reply bytes.Buffer
		staged := h.runExchange([]string{"migrate104-recovery-stage", source, candidate}, bytes.NewReader(password), &reply) == 0
		if !staged {
			var failure struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if json.Unmarshal(reply.Bytes(), &failure) != nil {
				return empty, migration.ErrSnapshot
			}
			switch failure.Error.Code {
			case "migration_nikki_sources_invalid":
				return empty, migration.ErrNikkiSources104
			case "migration_space_unavailable":
				return empty, migration.ErrUpgradeSpace104
			case "migration_copy_retained":
				if migration.CheckUnstarted104() != nil {
					return empty, migration.ErrRollbackExists
				}
			default:
				return empty, migration.ErrSnapshot
			}
		} else if _, ok := decodeInventory104(reply.Bytes()); !ok {
			return empty, migration.ErrSnapshot
		}
		if migration.VerifyStagedProgram104() != nil {
			return empty, migration.ErrSnapshot
		}
		ctx, cancel := context.WithTimeout(context.Background(), 9*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, migration.Recovery104+"/profile", "migrate104-recovery-activate")
		cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
		cmd.Stdin = bytes.NewReader(password)
		cmd.WaitDelay = time.Second
		reply.Reset()
		cmd.Stdout = &reply
		err := cmd.Run()
		phase, readErr := migration.WatchState104()
		if readErr != nil {
			var failure struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if err != nil && json.Unmarshal(reply.Bytes(), &failure) == nil {
				switch failure.Error.Code {
				case "migration_nikki_fetch_failed":
					return empty, migration.ErrNikkiFetch104
				case "migration_nikki_rules_invalid":
					return empty, migration.ErrNikkiRules104
				case "migration_geo_unavailable":
					return empty, migration.ErrGeo104
				}
			}
			return empty, migration.ErrSnapshot
		}
		return activationResult104(phase, err, reply.Bytes())
	})
}

// Both ends use the same verified executable. A partial reply must not decode as zero counts.
func decodeInventory104(raw []byte) (migration.Inventory104, bool) {
	var result migration.Inventory104
	if len(raw) > 512 || json.Unmarshal(raw, &result) != nil || result.Subscriptions < 0 || result.Servers < 0 || result.Groups < 0 || result.Routes < 0 || result.Templates < 0 || result.GroupsForReview < 0 || result.GroupsForReview > result.Groups {
		return migration.Inventory104{}, false
	}
	canonical, err := json.Marshal(result)
	return result, err == nil && bytes.Equal(bytes.TrimSpace(raw), canonical)
}

func activationResult104(phase string, runErr error, raw []byte) (migration.Inventory104, error) {
	var empty migration.Inventory104
	switch phase {
	case "confirmed":
		report, ok := decodeInventory104(raw)
		if runErr != nil || !ok {
			return empty, migration.ErrSnapshotPublished
		}
		return report, nil
	case "restored":
		return empty, migration.ErrReverted104
	default:
		return empty, migration.ErrRollbackFailed104
	}
}

type activation104 struct {
	state                                                  func() (string, error)
	guard, links, refresh, apply, start, confirm, rollback func() error
}

func (a activation104) finish() error {
	for _, step := range []func() error{a.links, a.refresh, a.apply, a.start, a.confirm} {
		if a.guard() != nil || step() != nil {
			break
		}
	}
	state, err := a.state()
	if err != nil {
		return migration.ErrRollbackFailed104
	}
	switch state {
	case "confirmed":
		// Re-sync the journal after a lost response, without repeating activation.
		if a.confirm() != nil {
			return migration.ErrSnapshotPublished
		}
		return nil
	case "restored":
		return migration.ErrReverted104
	case "pending", "due", "recovering":
		if a.rollback() != nil {
			return migration.ErrRollbackFailed104
		}
		if phase, e := a.state(); e != nil || phase != "restored" {
			return migration.ErrRollbackFailed104
		}
		return migration.ErrReverted104
	default:
		return migration.ErrRollbackFailed104
	}
}

func trialCommand104(timeout time.Duration, path string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	// The rollback worker uses setsid and must survive cancellation of this trial.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
	return cmd.Run()
}

func (h helper) activate104(locks serviceLocks104, resume func() error, archive, live string, password []byte) (migration.Inventory104, error) {
	var report migration.Inventory104
	feeds, feedErr := migration.ReadNikkiSources104()
	if feedErr != nil {
		return report, feedErr
	}
	if migration.CheckUnstarted104() != nil {
		return report, migration.ErrSnapshot
	}
	prepared, err := migration.PrepareSwitch104(archive, live, password)
	if err != nil {
		return report, err
	}
	defer prepared.Close()
	if cleanUCI104() != nil {
		return report, migration.ErrSnapshot
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if err := feeds.LoadNew104(ctx); err != nil {
		return report, err
	}
	lan, _, err := migration.PreparedLAN104()
	if err != nil {
		return report, err
	}
	geo, err := migrationGeo104(&feeds, lan != "")
	if err != nil {
		return report, err
	}
	stageGeo := func(dest string, p model.Profile) error {
		if err := geo.validate(p); err != nil {
			return err
		}
		return geo.write(dest)
	}
	if err := feeds.CheckRules104(); err != nil {
		return report, err
	}
	if cleanUCI104() != nil || prepared.Check() != nil || migration.InstallWatch104() != nil {
		return report, migration.ErrSnapshot
	}
	stopNikki := func() error {
		if err := prepared.Check(); err != nil {
			return err
		}
		if err := feeds.CheckRules104(); err != nil {
			return err
		}
		return locks.stopNikki()
	}
	run := func(op string) error {
		if runUCI104([]string{"migrate104-recovery-" + op}, io.Discard, stoppedUCI104, resume, locks.stopTrial, stopNikki) != 0 {
			return errSetupConflict
		}
		return nil
	}
	if err := run("swap"); err != nil {
		if phase, e := migration.WatchState104(); e == nil {
			if phase == "restored" {
				return report, migration.ErrReverted104
			}
			if phase == "recovering" {
				return report, migration.ErrRollbackFailed104
			}
		}
		return report, err
	}
	guard := func() error {
		if !migrationStartAllowed104(false) || cleanUCI104() != nil {
			return errSetupConflict
		}
		lan, owner, err := migration.PendingTransit104()
		if err != nil {
			return err
		}
		if lan != "" {
			return verifyTransit104(lan, owner)
		}
		return nil
	}
	off := func() error {
		if guard() != nil {
			return errSetupConflict
		}
		return stoppedUCI104()
	}
	a := activation104{state: migration.WatchState104, guard: guard,
		links: func() error { return migration.EnableCandidateBoot104(off) },
		refresh: func() error {
			for _, cmd := range [][]string{{"/etc/init.d/rpcd", "reload"}, {"/bin/ubus", "-t", "10", "wait_for", "wellboard.setup"}, {"/sbin/fw4", "check"}, {"/etc/init.d/firewall", "reload"}} {
				if guard() != nil || trialCommand104(20*time.Second, cmd[0], cmd[1:]...) != nil {
					return errSetupConflict
				}
			}
			return migration.CheckCandidatePlan104(off)
		},
		apply: func() error {
			var err error
			report, err = feeds.SwitchPrepared104(prepared, archive, live, h.prepareCategories104(stageGeo, inspectSetup, checkInitialNetwork), func() error {
				if guard() != nil {
					return errSetupConflict
				}
				return verifyOff104()
			})
			return err
		},
		start: func() error {
			return locks.withTrialStop("/var/lock", func() error { return trialCommand104(180*time.Second, "/etc/init.d/wellboard", "vpn_on") })
		},
		confirm: confirmActive104,
		rollback: func() error {
			if locks["procd_wellboard"] == nil || locks["procd_wellboard-core"] == nil {
				return errSetupConflict
			}
			if err := run("from-candidate"); err != nil {
				return err
			}
			return trialCommand104(15*time.Second, "/etc/init.d/rpcd", "reload")
		},
	}
	if err := a.finish(); err != nil {
		return migration.Inventory104{}, err
	}
	return report, nil
}

func verifyTransit104(lan, owner string) error {
	g := transit104{run: nftTransit104, lan: strings.Split(lan, ","), owner: owner}
	_, want, err := g.rules()
	if err != nil {
		return err
	}
	id, err := g.handle()
	if err != nil {
		return err
	}
	return g.verify(id, want)
}
