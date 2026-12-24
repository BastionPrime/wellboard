//go:build wb_manual_fixture && linux

package profilecmd

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/wellboard/wellboard/internal/migration"
	"golang.org/x/sys/unix"
	"net"
	"os"
	"strings"
)

// Only the native packaging probe has this entry point. Never run as root.
func init() {
	watch := len(os.Args) == 3 && os.Args[1] == "test-manual-watch-apk"
	if !watch && (len(os.Args) != 2 || (os.Args[1] != "test-manual-backup" && os.Args[1] != "test-manual-recover" && os.Args[1] != "test-manual-restored" && os.Args[1] != "test-manual-start" && os.Args[1] != "test-manual-confirm" && os.Args[1] != "test-manual-lan-down")) {
		return
	}
	var fs unix.Statfs_t
	if os.Getuid() != 65534 || os.Geteuid() != 65534 || os.Getgid() != 65534 || os.Getegid() != 65534 || unix.Statfs("/tmp", &fs) != nil || fs.Type != unix.TMPFS_MAGIC {
		os.Exit(2)
	}
	stopped := func() error {
		for _, dir := range []string{"/tmp", "/tmp/root", "/tmp/control"} {
			var st unix.Stat_t
			if unix.Lstat(dir, &st) != nil || st.Mode != unix.S_IFDIR|0700 || st.Uid != 65534 {
				return errSetupConflict
			}
		}
		return nil
	}
	if stopped() != nil {
		os.Exit(2)
	}
	if watch {
		file := os.NewFile(3, "test-watch")
		if file == nil {
			os.Exit(1)
		}
		conn, err := net.FileConn(file)
		file.Close()
		if err != nil {
			os.Exit(1)
		}
		var journal migration.ManualStopWatch
		err = serveManualWatch(conn, os.Args[2], func(id string) error {
			return guardedManualRecovery("/tmp/control", "/tmp/control", stopped, func(check func() error) error { return migration.WatchManualFixture(&journal, id, check) })
		})
		if err != nil {
			os.Exit(1)
		}
		fmt.Println("WATCH_FILES_RESTORED")
		os.Exit(0)
	}
	if os.Args[1] == "test-manual-backup" {
		var report migration.ManualBackupReport
		err := guardedManualRecovery("/tmp/control", "/tmp/control", stopped, func(check func() error) error {
			var e error
			report, e = migration.BackupManualFixture(func() (migration.ServicePIDs104, error) {
				return migration.ServicePIDs104{Nikki: 43, NikkiSupervisor: 42, WellBoard: 45, NikkiPolicy: strings.Repeat("a", 64), NikkiLAN: "br-lan"}, nil
			}, check)
			return e
		})
		if err != nil || json.NewEncoder(os.Stdout).Encode(report) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	action, result := migration.RecoverManualFixture, "FILES_RESTORED"
	if os.Args[1] == "test-manual-restored" {
		action, result = migration.VerifyRestoredFixture, "RESTORED_VERIFIED"
	}
	if os.Args[1] == "test-manual-start" {
		action, result = fixtureResume, "SERVICES_RUNNING"
	}
	if os.Args[1] == "test-manual-confirm" || os.Args[1] == "test-manual-lan-down" {
		action, result = fixtureResume, "LINK_CONFIRMED"
	}
	if err := guardedManualRecovery("/tmp/control", "/tmp/control", stopped, action); err != nil {
		os.Exit(1)
	}
	fmt.Println(result)
	os.Exit(0)
}

func fixtureResume(check func() error) error {
	const dir = "/tmp/wb-recovery/control/"
	off := func() error {
		for _, name := range []string{"nikki", "wellboard"} {
			if _, e := os.Lstat(dir + name); !os.IsNotExist(e) {
				return errSetupConflict
			}
		}
		return nil
	}
	read := func() (migration.ServicePIDs104, error) {
		var state migration.ServicePIDs104
		if _, err := os.Lstat(dir + "nikki"); err == nil {
			state.Nikki = 43
			state.NikkiSupervisor = 42
			state.NikkiPolicy = strings.Repeat("a", 64)
			state.NikkiLAN = "br-lan"
		} else if !os.IsNotExist(err) {
			return state, err
		}
		if _, err := os.Lstat(dir + "wellboard"); err == nil {
			state.WellBoard = 45
		} else if !os.IsNotExist(err) {
			return state, err
		}
		return state, nil
	}
	return migration.StartManualFixture(check, off, func(plan migration.ManualServicePlan, guard, verifyOff func() error) error {
		start := func(name string) error {
			if name != "nikki" && name != "wellboard" {
				return errSetupConflict
			}
			f, err := os.OpenFile(dir+name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return err
			}
			if err := f.Close(); err != nil {
				return err
			}
			if name == "nikki" {
				os.Exit(73)
			}
			return nil
		}
		return resumeManualServices(serviceActions104{read: read, start: start, off: verifyOff, pause: func() {}}, plan, guard)
	}, func(plan migration.ManualServicePlan, guard func() error) error {
		if os.Args[1] == "test-manual-start" {
			return observeManualServices(plan, guard, read, func() {})
		}
		return checkManualPaths(context.Background(), plan, guard, read, func(context.Context) error { return nil }, func(context.Context) error {
			if os.Args[1] != "test-manual-confirm" {
				return errManualInternet
			}
			return nil
		})
	}, os.Args[1] != "test-manual-start")
}
