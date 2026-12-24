package migration

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestManualKeepDecision(t *testing.T) {
	for _, mode := range []string{"success", "before boot", "partial boot", "lost pre-disarm", "lost post-disarm", "lost after publication", "lost sync", "wrong id", "substitute", "competing", "foreign approval", "unarmed"} {
		t.Run(mode, func(t *testing.T) {
			root, control, id, key, _ := manualConfirmFixture(t, "")
			active := filepath.Join(control, "active.json")
			installed := filepath.Join(control, manualInstalled)
			manualUCIMust(t, os.Rename(filepath.Join(control, "checking.json"), active))
			rec, err := currentManualRecord(control)
			manualUCIMust(t, err)
			w := &ManualStopWatch{observedStopping: true, active: true, pinned: rec}
			defer w.CloseManualInstall()
			etc := filepath.Join(root, "etc")
			manualUCIMust(t, os.MkdirAll(filepath.Join(etc, "rc.d"), 0700))
			pending := filepath.Join(etc, ManualStartupPending)
			approval := filepath.Join(key, ManualApproval)
			manualUCIMust(t, write104(pending, []byte("boot-proof")))
			if mode == "unarmed" {
				w.observedStopping = false
				if w.pinManualInstall(root, control, id) == nil {
					t.Fatal("unarmed watcher accepted")
				}
				return
			}
			manualUCIMust(t, w.pinManualInstall(root, control, id))
			if w.pinManualInstall(root, control, id) == nil {
				t.Fatal("replay accepted")
			}
			disarmed, committed := false, false
			cut := errors.New("cut")
			guard := func() error {
				if mode == "before boot" || mode == "lost post-disarm" && disarmed {
					return cut
				}
				if mode == "partial boot" {
					if _, err := os.Lstat(filepath.Join(etc, "rc.d/S18wellboard")); err == nil {
						return cut
					}
				}
				return nil
			}
			disarm := func() error {
				if mode == "lost pre-disarm" {
					return cut
				}
				disarmed = true
				return nil
			}
			commit := func(dir *os.File) error {
				if !disarmed {
					t.Fatal("committed before disarm")
				}
				manualUCIMust(t, unix.Renameat2(unix.AT_FDCWD, pending, int(dir.Fd()), ManualApproval, unix.RENAME_NOREPLACE))
				committed = true
				if mode == "lost after publication" {
					return ErrSnapshotPublished
				}
				return nil
			}
			if mode == "foreign approval" {
				manualUCIMust(t, write104(approval, []byte("other")))
			}
			if mode == "competing" {
				manualUCIMust(t, write104(installed, []byte("foreign")))
			}
			err = publishManualInstall(root, control, rec, guard, disarm, commit)
			switch mode {
			case "before boot", "partial boot", "lost pre-disarm", "lost post-disarm":
				if !errors.Is(err, cut) || committed {
					t.Fatal(mode, err)
				}
			case "lost after publication":
				if !committed || !errors.Is(err, ErrSnapshotPublished) {
					t.Fatal(err)
				}
			case "foreign approval", "competing":
				if err == nil || disarmed {
					t.Fatal("conflict ignored")
				}
			default:
				manualUCIMust(t, err)
			}
			if mode == "wrong id" {
				id = strings.Repeat("d", 32)
			}
			if mode == "substitute" {
				manualUCIMust(t, os.Rename(approval, approval+".old"))
				manualUCIMust(t, write104(approval, []byte("boot-proof")))
			}
			syncDir := func(dir string) error {
				if mode == "lost sync" && dir == control {
					return cut
				}
				return sync104(dir)
			}
			kept, err := w.resolveManualInstall(root, control, id, keepBootOK, syncDir)
			switch mode {
			case "success", "lost after publication":
				if !kept || err != nil || !keepSameFile(w.approval.active, installed) || !keepMissing(active) {
					t.Fatal("lost decision", kept, err)
				}
				manualUCIMust(t, checkManualKeepBoot(etc, filepath.Join(key, "keep-boot")))
				if watchCanRegister(control, key) == nil || advanceManualMarker(control, key, manualRestored, sync104) == nil {
					t.Fatal("reopened committed transaction")
				}
				if _, err := w.watchStage(root, control, id); err == nil {
					t.Fatal("watcher may not undo installed state")
				}
			case "lost sync":
				if kept || !errors.Is(err, ErrSnapshotPublished) || !keepSameFile(w.approval.active, installed) {
					t.Fatal("uncertain commit reported as clean", err)
				}
			case "wrong id", "substitute", "competing", "foreign approval":
				if err == nil || kept || !keepSameFile(w.approval.active, active) {
					t.Fatal("accepted interference", err)
				}
			default:
				if kept || err != nil || !keepMissing(installed) || !keepMissing(approval) || !keepMissing(filepath.Join(etc, "rc.d/S18wellboard")) {
					t.Fatal(fmt.Sprintf("rollback failed: %v %v", kept, err))
				}
				manualUCIMust(t, manualKeepBootReady(etc))
				manualUCIMust(t, advanceManualMarker(control, key, manualRestored, sync104))
			}
		})
	}
}
