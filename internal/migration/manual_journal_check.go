package migration

import (
	"bytes"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

type ManualJournalReport struct {
	PackagePhase      string `json:"package_phase"`
	InventoryOnly     bool   `json:"inventory_only"`
	InstallAuthorized bool   `json:"install_authorized"`
}

// A read-only inventory, not authorization to modify packages or start services.
func InspectManualJournal(keyDir string) (ManualJournalReport, error) {
	var empty ManualJournalReport
	if os.Geteuid() != os.Getuid() || os.Getegid() != os.Getgid() || !privateDir(keyDir) {
		return empty, ErrSnapshot
	}
	if os.Geteuid() == 0 && !manualBackupPath("/root", keyDir) {
		return empty, ErrSnapshot
	}
	candidate, records, err := manualBuildPins()
	if err != nil {
		return empty, err
	}
	lock, err := os.OpenFile(keyDir, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return empty, ErrSnapshot
	}
	defer lock.Close()
	if unix.Flock(int(lock.Fd()), unix.LOCK_SH|unix.LOCK_NB) != nil {
		return empty, ErrSnapshot
	}
	j, err := readManualJournal(keyDir)
	if err != nil {
		return empty, err
	}
	if os.Geteuid() == 0 && j.Root != "/" {
		return empty, ErrSnapshot
	}
	if os.Geteuid() != 0 && !privateDir(j.Root) {
		return empty, ErrSnapshot
	}
	return inspectManualJournalInventory(keyDir, j, candidate, records, checkManualProgramBoot)
}

// The caller holds the journal directory lock and supplies the boot verifier for its stage.
func inspectManualJournalInventory(keyDir string, j manualJournal, candidate []package104, records map[string]string, boot func(string) error) (ManualJournalReport, error) {
	var empty ManualJournalReport
	read := func() (manualState, error) {
		config := filepath.Join(j.Root, "etc/config")
		if _, e := os.Lstat(config); os.IsNotExist(e) {
			return readManualPackageState(j.Root)
		}
		if !bootDir104(config) {
			return manualState{}, ErrAPKInventory
		}
		return readManualState(j.Root)
	}
	before, err := read()
	if err != nil {
		return empty, err
	}
	binding, err := manualReceiptBinding(j.Archive, keyDir, j.ProgramSHA, j.ControllerSHA)
	if err != nil {
		return empty, err
	}
	baseline, err := readManualReceipt(j.Receipt, j.Pin, binding)
	if err != nil {
		return empty, err
	}
	baseline.hold = j.Hold
	phase, err := manualPackagePhase(baseline, before, candidate, records)
	if err != nil {
		return empty, err
	}
	if (phase == "original" || phase == "held") && !bootDir104(filepath.Join(j.Root, "etc/config")) {
		return empty, ErrAPKInventory
	}
	if err := checkManualKit(j.Kit, manualKit()); err != nil {
		return empty, err
	}
	if err := verifyJournalProgramWithBoot(j, phase, boot); err != nil {
		return empty, err
	}
	after, err := read()
	if err != nil || before.nikki != after.nikki || before.wellboard != after.wellboard || !bytes.Equal(before.arch, after.arch) || !bytes.Equal(before.db, after.db) || !bytes.Equal(before.world, after.world) {
		return empty, ErrAPKInventory
	}
	return ManualJournalReport{PackagePhase: phase, InventoryOnly: true}, nil
}

func verifyJournalProgram(j manualJournal, phase string) error {
	return verifyJournalProgramWithBoot(j, phase, checkManualProgramBoot)
}

func verifyJournalProgramWithBoot(j manualJournal, phase string, boot func(string) error) error {
	return withManualProgram(j.Backup, j.ProgramSHA, j.ControllerSHA, func(m manualProgram, _ []string) error {
		if err := m.verifyManualSlot(j.Root, j.Slot, phase == "original"); err != nil {
			return err
		}
		if err := boot(j.Root); err != nil {
			return err
		}
		entries, err := os.ReadDir(j.Slot)
		if err != nil {
			return ErrSnapshot
		}
		if len(entries) == len(manualMoveOrder()) {
			for _, link := range manualProgramLinks {
				if _, e := os.Lstat(filepath.Join(j.Root, link)); !os.IsNotExist(e) {
					return ErrAPKConfigConflict
				}
			}
		}
		return nil
	})
}
