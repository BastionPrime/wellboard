package migration

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestManualRefreshInterrupted(t *testing.T) {
	for _, phase := range []string{"before_exchange", "after_exchange", "empty_prepare"} {
		t.Run(phase, func(t *testing.T) {
			c := refreshFixture(t)
			prepared := filepath.Join(c.control, "prepared")
			if phase == "empty_prepare" {
				dir, err := os.MkdirTemp(c.control, ".prepare-*")
				manualUCIMust(t, err)
				before, err := os.Lstat(dir)
				manualUCIMust(t, err)
				foreign := filepath.Join(dir, "prepared")
				manualUCIMust(t, write104(foreign, []byte(c.id)))
				if got, e := c.retry(c.id, refreshReady); !errors.Is(e, ErrManualRefreshInterrupted) || got != (ManualBackupReport{}) || !refreshMarker(foreign, c.id) {
					t.Fatal("foreign preparation was ignored or modified", e)
				}
				manualUCIMust(t, os.Remove(foreign))
				result, err := c.retry(c.id, refreshReady)
				if err != nil || !result.RestoreVerified || result.InstallAuthorized || result.ID == c.id {
					t.Fatal("empty preparation prevented a safe refresh", err)
				}
				after, err := os.Lstat(dir)
				if err != nil || !os.SameFile(before, after) {
					t.Fatal("removed foreign directory")
				}
				return
			}
			second, err := c.retry(c.id, refreshReady)
			manualUCIMust(t, err)
			stage := filepath.Join(c.control, ".refresh-"+second.ID)
			manualUCIMust(t, os.Rename(filepath.Join(c.control, "retired-"+c.id), stage))
			current, unused := second.ID, c.id
			if phase == "before_exchange" {
				manualUCIMust(t, unix.Renameat2(unix.AT_FDCWD, stage, unix.AT_FDCWD, prepared, unix.RENAME_EXCHANGE))
				current, unused = c.id, second.ID
			}
			pids, e := c.read()
			manualUCIMust(t, e)
			plan, e := pids.ManualPlan()
			manualUCIMust(t, e)
			slot, scratch := manualInstallDirs(c.control, current)
			req := manualBindRequest{root: c.home, control: c.control, id: current, services: plan, slot: slot, scratch: scratch, backup: filepath.Join(c.home, "backup"), kit: filepath.Join(c.home, "kit")}
			for _, dir := range []string{req.backup, req.kit} {
				manualUCIMust(t, os.Mkdir(dir, 0700))
			}
			e = withManualBinding(req, refreshReady, func(string, string, string, func() error) error {
				t.Fatal("installation permitted with unresolved refresh")
				return nil
			})
			if !errors.Is(e, ErrManualRefreshInterrupted) {
				t.Fatal("missing interrupted state at installation guard", e)
			}
			old, e := keepFile(stage)
			manualUCIMust(t, e)
			defer old.Close()
			reject := func(id string) {
				t.Helper()
				if got, e := c.retry(id, refreshReady); e == nil || got != (ManualBackupReport{}) || !refreshMarker(prepared, current) || !keepSameFile(old, stage) {
					t.Fatal("reconciled ambiguous state")
				}
			}
			reject(unused)
			retired := filepath.Join(c.control, "retired-"+unused)
			for _, path := range []string{retired, filepath.Join(c.control, "active.json"), filepath.Join(c.base, "wb-receipt-"+unused), filepath.Join(c.base, "wb-keys-"+unused, "journal.wbk"), filepath.Join(c.control, ".refresh-"+strings.Repeat("d", 32))} {
				manualUCIMust(t, write104(path, []byte("occupied")))
				reject(current)
				manualUCIMust(t, os.Remove(path))
			}
			if phase == "before_exchange" {
				got, e := c.retry(c.id, refreshReady)
				if e != nil || !got.RestoreVerified || got.InstallAuthorized || got.ID == c.id || got.ID == second.ID || !refreshMarker(prepared, got.ID) || !refreshMarker(filepath.Join(c.control, "retired-"+c.id), c.id) {
					t.Fatal("could not create fresh verified backup after interrupted staging", e)
				}
			} else if got, e := c.retry("", refreshReady); e != nil || got != second || !refreshMarker(prepared, second.ID) {
				t.Fatal("could not confirm published backup", e)
			}
			if !keepMissing(stage) || !keepSameFile(old, retired) || !refreshMarker(retired, unused) {
				t.Fatal("interrupted exchange left unresolved evidence")
			}
			c.checkRestore(t, c.id, "old cache")
			c.checkRestore(t, second.ID, "new cache")
		})
	}
}
