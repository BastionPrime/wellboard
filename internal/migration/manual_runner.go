package migration

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func manualAPKOptions(base string) []string {
	return []string{"--root", base, "--root-tmpfs=no", "--arch", bpiArch104, "--no-network", "--no-cache", "--repositories-file", "/dev/null", "--no-progress", "--no-logfile", "--no-scripts", "--no-commit-hooks"}
}

func manualAPKArgs(root, kit, base string, args ...string) ([]string, error) {
	if !privateDir(kit) || kit == root || kit == base || (root != "/" && !privateDir(root)) || (root == "/" && !bootDir104(root)) {
		return nil, ErrAPKKit
	}
	simulate := len(args) > 0 && args[0] == "--simulate"
	if simulate {
		args = args[1:]
	}
	add := slices.Equal(args, manualReinstallArgs(kit))
	del := slices.Equal(args, []string{"del", "luci-app-wellboard", "wellboard", "wellboard-core", "flock"})
	release := manualHoldArgs(args, "del")
	if !add && !del && !release {
		return nil, ErrAPKSolver
	}
	if base != root && (!simulate || (!add && !release) || filepath.Dir(base) != "/tmp" || !strings.HasPrefix(filepath.Base(base), "wb-apk-preview-") || !privateDir(base)) {
		return nil, ErrAPKSolver
	}
	options := manualAPKOptions(base)
	if simulate {
		options = append(options, "--simulate")
	}
	if add {
		if exists, err := manualPending(args[1]); err != nil || !exists {
			return nil, ErrAPKKit
		}
		options = append(options, "--allow-untrusted")
	}
	return append(options, args...), nil
}

// Only the hash-checked local rollback index may be used for installation.
func runManualAPK(root, kit, base string, args ...string) ([]byte, error) {
	options, err := manualAPKArgs(root, kit, base, args...)
	if err != nil {
		return nil, err
	}
	if err := checkManualKit(kit, manualKit()); err != nil {
		return nil, err
	}
	ctx := context.Background()
	// Do not kill apk in the middle of a database write.
	if args[0] == "--simulate" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
	}
	return runAPK104(ctx, options)
}

func rollbackBoundManual(root, backupDir, slot, programSHA, controllerSHA, archiveDir, keyDir, scratch, kit, receipt, pin, hold string, stopped func() error, firewall func(func() error) error) error {
	if stopped == nil || stopped() != nil {
		return ErrSnapshot
	}
	if !manualReceiptLayout(root, receipt, backupDir, slot, archiveDir, keyDir, scratch, kit) {
		return ErrSnapshot
	}
	binding, err := manualReceiptBinding(archiveDir, keyDir, programSHA, controllerSHA)
	if err != nil {
		return err
	}
	baseline, err := readManualReceipt(receipt, pin, binding)
	if err != nil {
		return err
	}
	baseline.hold = hold
	if _, _, err := manualHeldState(baseline); err != nil {
		return err
	}
	candidate, records, err := manualBuildPins()
	if err != nil {
		return err
	}
	if err := CheckSwapTool104(); err != nil {
		return err
	}
	if err := checkManualKit(kit, manualKit()); err != nil {
		return err
	}
	restore := func() error {
		current, err := readManualPackageState(root)
		if err != nil {
			return err
		}
		phase, err := manualPackagePhase(baseline, current, candidate, records)
		if err != nil {
			return err
		}
		if phase == "candidate" {
			if err := trialUCIPhase(root, keyDir, pin, stopped, true); err != nil {
				return err
			}
			if err := exchangeManualTrial(root, keyDir, pin, false, stopped); err != nil {
				return err
			}
		}
		return restoreManualPackages(root, kit, baseline, candidate, records, stopped, func(base string, args ...string) ([]byte, error) {
			if err := stopped(); err != nil {
				return nil, err
			}
			if base == root && slices.Equal(args, manualReinstallArgs(kit)) && !keepMissing(filepath.Join(root, nikkiPageDir, "app.js")) {
				return nil, ErrAPKConfigConflict
			}
			if base == root && slices.Equal(args, []string{"del", "luci-app-wellboard", "wellboard", "wellboard-core", "flock"}) {
				if err := parkTrialUCI(root, keyDir, pin, stopped); err != nil {
					return nil, err
				}
			}
			return runManualAPK(root, kit, base, args...)
		})
	}
	return rollbackManualInstall(root, backupDir, slot, programSHA, controllerSHA, archiveDir, keyDir, scratch, baseline, stopped, restore, firewall)
}
