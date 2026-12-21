package profilecmd

import (
	"context"
	"github.com/wellboard/wellboard/internal/migration"
	"golang.org/x/sys/unix"
	"os"
	"os/exec"
	"time"
)

type serviceLocks104 map[string]*os.File

func (l serviceLocks104) close() {
	for _, f := range l {
		f.Close()
	}
}
func (l serviceLocks104) acquire(dir, name string) error {
	return l.acquireUntil(dir, name, time.Time{})
}

func (l serviceLocks104) acquireUntil(dir, name string, deadline time.Time) error {
	f, err := os.OpenFile(dir+"/"+name+".lock", os.O_CREATE|os.O_WRONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if err != nil {
		return errSetupConflict
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		f.Close()
		return errSetupConflict
	}
	for {
		err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			break
		}
		if err != unix.EWOULDBLOCK || !time.Now().Before(deadline) {
			f.Close()
			return errSetupConflict
		}
		time.Sleep(25 * time.Millisecond)
	}
	current, err := os.Lstat(f.Name())
	if err != nil || !os.SameFile(st, current) {
		f.Close()
		return errSetupConflict
	}
	l[name] = f
	return nil
}

func (l serviceLocks104) withService(dir, name string, start func() error) error {
	key := "procd_" + name
	if l["wellboard-migration104"] == nil || l[key] == nil || (name != "nikki" && name != "wellboard") {
		return errSetupConflict
	}
	f := l[key]
	delete(l, key)
	if f.Close() != nil {
		return errSetupConflict
	}
	err := start()
	if l.acquire(dir, key) != nil {
		return errSetupConflict
	}
	return err
}

func (l serviceLocks104) start(name string) error {
	return l.withService("/var/lock", name, func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "/etc/init.d/"+name, "start")
		cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
		if err := cmd.Run(); err != nil {
			return err
		}
		return waitRunning104(ctx, name, runningServices104, 250*time.Millisecond)
	})
}

// procd's asynchronous rc.common running hook needs this service's lock too.
func waitRunning104(ctx context.Context, name string, read func() (migration.ServicePIDs104, error), interval time.Duration) error {
	var previous migration.ServicePIDs104
	attempts := 20
	if name == "nikki" {
		attempts = 160
	}
	for i := 0; i < attempts; i++ {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
		current, err := read()
		if err != nil || name == "nikki" && current.Nikki == 0 || name == "wellboard" && current.WellBoard == 0 {
			previous = migration.ServicePIDs104{}
			continue
		}
		if current == previous {
			return nil
		}
		previous = current
	}
	return errSetupConflict
}

type serviceActions104 struct {
	plan  func() (migration.ServicePlan104, error)
	read  func() (migration.ServicePIDs104, error)
	off   func() error
	start func(string) error
	pause func()
}

func (a serviceActions104) resume() error {
	want, err := a.plan()
	if err != nil {
		return err
	}
	current, err := a.read()
	if err != nil {
		return err
	}
	if want.Nikki != (want.NikkiPolicy != "") || current.Nikki != 0 && (!want.Nikki || current.NikkiPolicy != want.NikkiPolicy) || current.WellBoard != 0 && !want.WellBoard {
		return errSetupConflict
	}
	if current == (migration.ServicePIDs104{}) && a.off() != nil {
		return errSetupConflict
	}
	for _, name := range []string{"nikki", "wellboard"} {
		if name == "nikki" && (!want.Nikki || current.Nikki != 0) || name == "wellboard" && (!want.WellBoard || current.WellBoard != 0) {
			continue
		}
		if next, err := a.plan(); err != nil || next != want {
			return errSetupConflict
		}
		if before, err := a.read(); err != nil || before != current {
			return errSetupConflict
		}
		if err := a.start(name); err != nil {
			return err
		}
		started := false
		for i := 0; i < 20; i++ {
			a.pause()
			after, err := a.read()
			if err != nil {
				continue
			}
			if name == "nikki" {
				if after.WellBoard != current.WellBoard {
					return errSetupConflict
				}
				started = after.Nikki != 0 && after.NikkiPolicy == want.NikkiPolicy
			} else {
				if after.Nikki != current.Nikki || after.NikkiSupervisor != current.NikkiSupervisor || after.NikkiPolicy != current.NikkiPolicy {
					return errSetupConflict
				}
				started = after.WellBoard != 0
			}
			if started {
				current = after
				break
			}
		}
		if !started {
			return errSetupConflict
		}
	}
	a.pause()
	last, err := a.read()
	if err != nil || last != current || last.NikkiPolicy != want.NikkiPolicy || (last.Nikki != 0) != want.Nikki || (last.WellBoard != 0) != want.WellBoard {
		return errSetupConflict
	}
	return nil
}

func (l serviceLocks104) withTrialStop(dir string, stop func() error) error {
	if stop == nil || l["wellboard-migration104"] == nil || l["wellboard-install"] == nil || l["procd_nikki"] == nil || l["procd_wellboard"] == nil || l["procd_wellboard-core"] == nil {
		return errSetupConflict
	}
	for _, key := range []string{"procd_wellboard-core", "procd_wellboard"} {
		file := l[key]
		delete(l, key)
		if file.Close() != nil {
			return errSetupConflict
		}
	}
	err := stop()
	// rc.common may still dispatch recover_trial after vpn_on returns.
	deadline := time.Now().Add(2 * time.Second)
	if l.acquireUntil(dir, "procd_wellboard", deadline) != nil || l.acquireUntil(dir, "procd_wellboard-core", deadline) != nil {
		return errSetupConflict
	}
	return err
}

func (l serviceLocks104) stopTrial() error {
	state, err := migration.WatchState104()
	if err != nil || state != "recovering" {
		return errSetupConflict
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	run := func(path string, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, path, args...)
		cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
		return cmd.Output()
	}
	changes, err := run("/sbin/uci", "-q", "changes")
	if err != nil || len(changes) != 0 {
		return errSetupConflict
	}
	for _, name := range []string{"nikki", "wellboard"} {
		raw, err := run("/bin/ubus", "-t", "2", "call", "service", "list", `{"name":"`+name+`"}`)
		if err != nil || !idleService104(name, raw) {
			return errSetupConflict
		}
	}
	if err := l.withTrialStop("/var/lock", func() error {
		_, err := run("/etc/init.d/wellboard", "vpn_off")
		return err
	}); err != nil {
		return err
	}
	if stoppedUCI104() != nil || verifyOff104() != nil {
		return errSetupConflict
	}
	return nil
}
