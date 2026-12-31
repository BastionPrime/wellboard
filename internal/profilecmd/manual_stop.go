package profilecmd

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/wellboard/wellboard/internal/migration"
)

func stopManualServices(want migration.ServicePIDs104, read func() (migration.ServicePIDs104, error), guard func() error, stop func(string) error, off func() error) error {
	if read == nil || guard == nil || stop == nil || off == nil {
		return errSetupConflict
	}
	if _, err := want.ManualPlan(); err != nil {
		return err
	}
	verify := func() error {
		if err := guard(); err != nil {
			return err
		}
		current, err := read()
		if err != nil {
			return err
		}
		if current != want {
			return errSetupConflict
		}
		return guard()
	}
	for _, name := range []string{"wellboard", "nikki"} {
		if name == "wellboard" && want.WellBoard == 0 || name == "nikki" && want.Nikki == 0 {
			continue
		}
		if err := verify(); err != nil {
			return err
		}
		if err := stop(name); err != nil {
			return err
		}
		if name == "wellboard" {
			want.WellBoard = 0
		} else {
			want = migration.ServicePIDs104{}
		}
		if err := verify(); err != nil {
			return err
		}
	}
	if err := verify(); err != nil {
		return err
	}
	if err := off(); err != nil {
		return err
	}
	return verify()
}

func (l serviceLocks104) stopManualProcd(ctx context.Context, want migration.ServicePIDs104, authorized, verifySelection func() error) error {
	if ctx == nil || authorized == nil || verifySelection == nil || l["wellboard-install"] == nil || l["procd_wellboard-core"] == nil {
		return errSetupConflict
	}
	plan, err := want.ManualPlan()
	if err != nil {
		return err
	}
	guard := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := authorized(); err != nil {
			return err
		}
		return checkManualResumeLAN(ctx, plan)
	}
	read := func() (migration.ServicePIDs104, error) { return runningServicesContext104(ctx) }
	stop := func(name string) error {
		if name != "wellboard" && name != "nikki" {
			return errSetupConflict
		}
		file := l["procd_"+name]
		if file == nil || file.Name() != "/var/lock/procd_"+name+".lock" || l["wellboard-migration104"] == nil {
			return errSetupConflict
		}
		held, err := file.Stat()
		if err != nil {
			return errSetupConflict
		}
		current, err := os.Lstat(file.Name())
		if err != nil || !os.SameFile(held, current) || !current.Mode().IsRegular() {
			return errSetupConflict
		}
		c, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		cmd := exec.CommandContext(c, "/etc/init.d/"+name, "stop")
		cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
		// OpenWrt procd_lock reuses an inherited flock on fd 1000. Keep the parent copy throughout stop.
		const procdFD = 1000
		cmd.ExtraFiles = make([]*os.File, procdFD-3+1)
		cmd.ExtraFiles[procdFD-3] = file
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
		if name == "nikki" {
			if err := verifySelection(); err != nil {
				return err
			}
		}
		if err := cmd.Run(); err != nil {
			if c.Err() != nil {
				return c.Err()
			}
			return err
		}
		for i := 0; i < 24; i++ {
			select {
			case <-c.Done():
				return c.Err()
			case <-time.After(250 * time.Millisecond):
			}
			cur, err := runningServicesContext104(c)
			if err != nil {
				continue
			}
			if name == "wellboard" && cur.WellBoard == 0 || name == "nikki" && cur.Nikki == 0 {
				return nil
			}
		}
		return errSetupConflict
	}
	return stopManualServices(want, read, guard, stop, manualServicesStopped)
}

var errManualRollbackPending = errors.New("active trial ended; recovery pending")

type manualBeforeStop func(migration.ServicePIDs104, func() error) error

func runWatchedTrial(ctx context.Context, input migration.ManualInstallInput, before manualBeforeStop, action func(func() error) error, probe func(context.Context) error) (<-chan error, error) {
	return runWatchedSwitch(ctx, input, before, action, probe, nil)
}

type manualPromotion func(token string, observed active104, check func() error, identity func(bool) (string, error)) error

func runWatchedSwitch(ctx context.Context, input migration.ManualInstallInput, before manualBeforeStop, action func(func() error) error, probe func(context.Context) error, keep manualPromotion) (<-chan error, error) {
	if ctx == nil || ctx.Err() != nil || before == nil || action == nil || probe == nil {
		return nil, errSetupConflict
	}
	watch, err := startManualWatchFor(input.ID, keep != nil)
	if err != nil {
		return nil, atSwitchStep("watch_start", err)
	}
	defer watch.Close()
	ready := func(id string) error {
		if id != input.ID {
			return errSetupConflict
		}
		return manualWatchReady(watch, id)
	}
	if err := switchWithManualWatch(ctx, input, ready, func(token string) error { return sendTrialHandoff(watch, input.ID, token) }, before, action, probe, keep); err != nil {
		return watch.done, err
	}
	if keep != nil {
		return watch.done, nil
	}
	return watch.done, errManualRollbackPending
}

func stopWithManualWatch(ctx context.Context, input migration.ManualInstallInput, ready func(string) error, handoff func(string) error, before manualBeforeStop, action func(func() error) error, probe func(context.Context) error) error {
	return switchWithManualWatch(ctx, input, ready, handoff, before, action, probe, nil)
}

func switchWithManualWatch(ctx context.Context, input migration.ManualInstallInput, ready func(string) error, handoff func(string) error, before manualBeforeStop, action func(func() error) error, probe func(context.Context) error, keep manualPromotion) error {
	if ctx == nil || ready == nil || handoff == nil || before == nil || action == nil || probe == nil || os.Getuid() != 0 || os.Geteuid() != 0 {
		return errSetupConflict
	}
	return lockedManualRecovery("/var/run", "/var/lock", func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return cleanUCI104()
	}, func(locks serviceLocks104, check func() error) error {
		if err := migration.CheckSwapTool104(); err != nil {
			return err
		}
		network := manualNetwork{inspect: inspectManualTopology}
		return migration.WithActiveManual(input, func() (migration.ServicePIDs104, error) { return runningServicesContext104(ctx) }, check, ready, func(want migration.ServicePIDs104, authorized, verifySelection func() error) error {
			return locks.stopManualProcd(ctx, want, func() error {
				if err := authorized(); err != nil {
					return err
				}
				return network.verify(ctx)
			}, verifySelection)
		}, manualServicesStopped, network.compile, network.installed, func(candidateReady func() error, identity func(bool) (string, error)) error {
			verified := func() error {
				if err := candidateReady(); err != nil {
					return err
				}
				return network.verify(ctx)
			}
			if err := network.verify(ctx); err != nil {
				return err
			}
			if err := action(verified); err != nil {
				return err
			}
			if err := verified(); err != nil {
				return err
			}
			guard := func(ctx context.Context) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				if err := check(); err != nil {
					return err
				}
				if err := network.verify(ctx); err != nil {
					return err
				}
				return ready(input.ID)
			}
			var token string
			if err := startManualTrial(ctx, locks, func() error { return guard(ctx) }, identity, func(t string) error {
				if err := handoff(t); err != nil {
					return err
				}
				token = t
				return nil
			}); err != nil {
				return err
			}
			var observed active104
			read := func(c context.Context) (active104, error) {
				v, err := readTrialRuntime(c)
				if err == nil {
					observed = v
				}
				return v, err
			}
			if err := runManualTrialProbe(ctx, manualTrialProbeLimit, guard, identity, read, probe); err != nil || keep == nil {
				return err
			}
			return keep(token, observed, func() error { return guard(ctx) }, identity)
		}, func(want migration.ServicePIDs104, stable func() error) error {
			return before(want, func() error {
				if err := stable(); err != nil {
					return err
				}
				return network.verify(ctx)
			})
		})
	})
}
