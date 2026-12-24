package profilecmd

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/wellboard/wellboard/internal/migration"
)

func manualResumeLAN(want migration.ManualServicePlan, raw []byte) error {
	if !want.Valid() {
		return errSetupConflict
	}
	if !want.Nikki || want.NikkiPolicy == "core-only" || want.NikkiLAN == "router-only:" {
		return nil
	}
	var dump struct {
		Links []setupInterface `json:"interface"`
	}
	if len(raw) > 1<<20 || !wanNamePattern.MatchString(want.NikkiLAN) || json.Unmarshal(raw, &dump) != nil {
		return errSetupConflict
	}
	seen := map[string]bool{}
	for _, l := range dump.Links {
		if l.Name == "" || seen[l.Name] {
			return errSetupConflict
		}
		seen[l.Name] = true
		switch l.Name {
		case "lan":
			if !l.Up || l.Device != want.NikkiLAN {
				return errSetupConflict
			}
		default:
			if l.Device == want.NikkiLAN {
				return errSetupConflict
			}
		}
	}
	if !seen["lan"] {
		return errSetupConflict
	}
	return nil
}

func checkManualResumeLAN(parent context.Context, want migration.ManualServicePlan) error {
	if !want.Valid() {
		return errSetupConflict
	}
	if manualResumeLAN(want, nil) == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(parent, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/ubus", "-t", "2", "call", "network.interface", "dump")
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
	raw, err := cmd.Output()
	if err != nil {
		return errSetupConflict
	}
	return manualResumeLAN(want, raw)
}

func resumeManualProcd(ctx context.Context, lanProbe func(context.Context) error) error {
	return resumeManualProcdFor(ctx, lanProbe, "", nil)
}

func resumeManualProcdFor(ctx context.Context, lanProbe func(context.Context) error, stopID string, journal *migration.ManualStopWatch) error {
	if ctx == nil || ctx.Err() != nil {
		return errSetupConflict
	}
	if os.Getuid() != 0 || os.Geteuid() != 0 {
		return errSetupConflict
	}
	watching := stopID != ""
	if watching && (!validWatchID(stopID) || !journal.Armed() || lanProbe != nil) || !watching && journal != nil {
		return errSetupConflict
	}
	restoring := watching
	ready := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := cleanUCI104(); err != nil {
			return err
		}
		if restoring {
			return nil
		}
		return firewall104(false)
	}
	return lockedManualRecovery("/var/run", "/var/lock", ready, func(locks serviceLocks104, check func() error) error {
		if watching {
			kept, err := journal.ResolveManualInstall(stopID, check)
			if err != nil {
				return err
			}
			if kept {
				return errManualInstalled
			}
			stopped := func() error {
				if err := check(); err != nil {
					return err
				}
				return manualPackageStopped()
			}
			if errors.Is(journal.Check(stopID, false), migration.ErrRollbackExists) {
				// recover_trial must acquire the outer procd lock before it can
				// clean up a just-finished or interrupted vpn_on. Yield all five locks.
				if err := waitForTrialCleanup("/var/run/wellboard", func() error { return journal.CheckTrialMarker(stopID) }); err != nil {
					return err
				}
				if err := stopRunningTrial(ctx, locks, check, func() error { return journal.CheckTrialMarker(stopID) }, func(retry bool) (string, error) { return journal.RunningTrialSHA(stopID, retry) }); err != nil {
					return err
				}
				if err := beforeTrialRestore(stopped, func() error {
					if err := check(); err != nil {
						return err
					}
					if err := journal.CheckTrialMarker(stopID); err != nil {
						return err
					}
					return trialOffVerified()
				}); err != nil {
					return err
				}
			}
			if err := journal.RestoreIfActive(stopID, stopped, manualFirewallTransition, manualServicesStopped); err != nil {
				return err
			}
			restoring = false
			if err := check(); err != nil {
				return err
			}
			if err := journal.Check(stopID, false); err != nil {
				return err
			}
		}
		startServices := func(want migration.ManualServicePlan, authorized, verifyOff func() error) error {
			guard := func() error {
				if err := authorized(); err != nil {
					return err
				}
				return checkManualResumeLAN(ctx, want)
			}
			start := func(name string) error {
				err := locks.start(name)
				if err != nil && stopID != "" && ctx.Err() == nil && check() == nil && journal.Check(stopID, false) == nil {
					return errors.Join(errManualStartTransient, err)
				}
				return err
			}
			a := serviceActions104{read: runningServices104, off: verifyOff, start: start, pause: func() { time.Sleep(250 * time.Millisecond) }}
			return resumeManualServices(a, want, guard)
		}
		if watching {
			return journal.ResumeToChecking(stopID, check, manualServicesStopped, startServices, func(want migration.ManualServicePlan, authorized func() error) error {
				return observeManualReturn(ctx, want, authorized, runningServicesContext104)
			})
		}
		return migration.StartRestoredManual(check, manualServicesStopped, startServices, func(want migration.ManualServicePlan, authorized func() error) error {
			return checkManualPaths(ctx, want, func() error {
				if err := authorized(); err != nil {
					return err
				}
				return checkManualResumeLAN(ctx, want)
			}, runningServices104, manualRouterInternet, lanProbe)
		})
	})
}

func observeManualReturn(ctx context.Context, want migration.ManualServicePlan, authorized func() error, read func(context.Context) (migration.ServicePIDs104, error)) error {
	if ctx == nil || ctx.Err() != nil || authorized == nil || read == nil {
		return errSetupConflict
	}
	guard := func() error {
		if err := authorized(); err != nil {
			return err
		}
		return checkManualResumeLAN(ctx, want)
	}
	if err := observeManualServices(want, guard, func() (migration.ServicePIDs104, error) {
		return read(ctx)
	}, func() {}); err != nil {
		return err
	}
	return ctx.Err()
}

func waitForTrialCleanup(dir string, marker func() error) error {
	paths, err := filepath.Glob(filepath.Join(dir, "trial.??????"))
	if err != nil || len(paths) > 1 {
		return errSetupConflict
	}
	if len(paths) == 0 {
		return nil
	}
	if err := marker(); err != nil {
		return err
	}
	st, err := os.Lstat(paths[0])
	if err != nil || st.Mode() != os.ModeDir|0700 {
		return errSetupConflict
	}
	return errManualBusy
}

func beforeTrialRestore(strict, underLock func() error) error {
	if err := strict(); err != nil {
		if underLock() != nil {
			return err
		}
		return errManualBusy
	}
	return nil
}
