package migration

import (
	"bytes"
	"context"
	"path/filepath"
	"time"

	"github.com/wellboard/wellboard/internal/model"
)

func checkSwapKits104(candidate, legacy func() error) error {
	legacyDone := make(chan error, 1)
	go func() { legacyDone <- legacy() }()
	candidateErr := candidate()
	legacyErr := <-legacyDone
	if candidateErr != nil {
		return candidateErr
	}
	return legacyErr
}

func swapPackages104(root, dir, kit string, r recoveryRecord104, guard func() error) error {
	if !candidateBound104() || guard == nil {
		return ErrAPKKit
	}
	pkgs := recoveryPackages104(r.Engine)
	if len(pkgs) != 6 {
		return ErrAPKInventory
	}
	base := []string{"--root", root, "--root-tmpfs=no", "--no-network", "--no-cache", "--repositories-file", "/dev/null", "--no-progress", "--no-logfile"}
	remove := append(base, "del", "--no-scripts", "--no-commit-hooks", "luci-app-wellboard", "wellboard", "luci-i18n-nikki-ru", "luci-app-nikki", "nikki")
	add := append(base, "add", "--no-scripts", "--no-commit-hooks", "--allow-untrusted")
	for _, pkg := range candidatePackages104 {
		add = append(add, filepath.Join(dir, pkg.filename()))
	}
	run := func(args []string, expected []package104, action apkPlan104, original bool) error {
		check := func() error {
			if err := checkSwapKits104(func() error {
				_, err := candidateKit104(dir)
				return err
			}, func() error {
				_, err := legacyArgs104(root, kit, r)
				return err
			}); err != nil {
				return err
			}
			if err := verifyParkedTarget104(root, r, guard, original); err != nil {
				return err
			}
			return guard()
		}
		if err := check(); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		plan, err := runAPK104(ctx, append(args, "--simulate"))
		if err != nil || !validateAPKPlan104(plan, expected, action) {
			return ErrAPKSolver
		}
		if err := check(); err != nil {
			return err
		}
		actual, err := runAPK104(ctx, args)
		if err != nil || !bytes.Equal(actual, plan) || !validateAPKPlan104(actual, expected, action) {
			return ErrAPKSolver
		}
		if original {
			if err := ensureParkedConfig104(root, r); err != nil {
				return err
			}
		}
		return guard()
	}
	if err := run(remove, pkgs, removeLegacy104, true); err != nil {
		return err
	}
	if err := run(add, candidatePackages104, installCandidate104, false); err != nil {
		return err
	}
	if err := checkCandidatePlan104(root, dir, r, guard); err != nil {
		return err
	}
	return guard()
}

func SwapPackages104(guard func() error) error {
	if VerifyRecovery104() != nil || CheckWatch104() != nil || guard == nil {
		return ErrAPKKit
	}
	raw, err := readLegacy(filepath.Join(Recovery104, "receipt.json"), 1024, true)
	var record recoveryRecord104
	if err != nil || !model.StrictJSON(raw, &record) || record.Archive == "" || checkArchive104("/etc/wellboard", Recovery104, record) != nil {
		return ErrSnapshot
	}
	return swapPackages104("/", candidateDir104, filepath.Join(Recovery104, "kit"), record, guard)
}
