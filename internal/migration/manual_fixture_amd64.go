//go:build wb_manual_fixture && linux

package migration

import (
	"errors"
	"os"
)

func BackupManualFixture(read func() (ServicePIDs104, error), check func() error) (ManualBackupReport, error) {
	if os.Getuid() != 65534 || os.Geteuid() != 65534 || !privateDir("/tmp") || !privateDir("/tmp/root") {
		return ManualBackupReport{}, ErrSnapshot
	}
	if _, _, err := manualBuildPins(); err != nil {
		return ManualBackupReport{}, err
	}
	return prepareManualBackup("/tmp", "/tmp/root/etc", read, check)
}

func RecoverManualFixture(check func() error) error { return recoverFixture(nil, "", check) }
func WatchManualFixture(w *ManualStopWatch, id string, check func() error) error {
	if w == nil || !validManualBackupID(id) {
		return ErrSnapshot
	}
	return recoverFixture(w, id, check)
}
func recoverFixture(w *ManualStopWatch, id string, check func() error) error {
	if os.Getuid() != 65534 || os.Geteuid() != 65534 || !privateDir("/tmp") || !privateDir("/tmp/root") {
		return ErrSnapshot
	}
	absent := func() error {
		if _, e := os.Lstat("/tmp/root/usr/share/nftables.d/chain-pre/input/95-wellboard.nft"); !errors.Is(e, os.ErrNotExist) {
			return ErrSnapshot
		}
		return nil
	}
	firewall := func(guard func() error) error {
		if err := guard(); err != nil {
			return err
		}
		return absent()
	}
	if w != nil {
		const root = "/tmp/root"
		const control = "/tmp/wb-recovery/control"
		stage, err := w.watchStage(root, control, id)
		if err != nil || stage != "active.json" {
			return ErrSnapshot
		}
		return w.restoreIfActive(root, control, id, check, firewall, absent)
	}
	return recoverActiveManual("/tmp/root", "/tmp/wb-recovery/control", check, firewall, absent)
}

func VerifyRestoredFixture(check func() error) error {
	if os.Getuid() != 65534 || os.Geteuid() != 65534 || !privateDir("/tmp") || !privateDir("/tmp/root") {
		return ErrSnapshot
	}
	_, err := verifyRestoredManual("/tmp/root", "/tmp/wb-recovery/control", check)
	return err
}

func StartManualFixture(check, stopped func() error, start func(ManualServicePlan, func() error, func() error) error, observe func(ManualServicePlan, func() error) error, confirm bool) error {
	if os.Getuid() != 65534 || os.Geteuid() != 65534 || !privateDir("/tmp") || !privateDir("/tmp/root") {
		return ErrSnapshot
	}
	return startRestoredManual("/tmp/root", "/tmp/wb-recovery/control", check, stopped, start, observe, confirm)
}
