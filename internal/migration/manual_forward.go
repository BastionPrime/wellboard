package migration

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

func manualForwardArgs(candidateDir string, pkgs []package104) ([]string, []string) {
	del := []string{"del", "luci-i18n-nikki-ru", "luci-app-nikki", "nikki"}
	add := []string{"add"}
	for _, pkg := range pkgs {
		add = append(add, filepath.Join(candidateDir, pkg.filename()))
	}
	return del, add
}

func runManualForwardAPK(root, kit, candidateDir, base string, args ...string) ([]byte, error) {
	pkgs, _, err := manualBuildPins()
	if err != nil {
		return nil, err
	}
	if root == kit || root == candidateDir || kit == candidateDir || base == kit || base == candidateDir || (root != "/" && !privateDir(root)) || !bootDir104(root) {
		return nil, ErrAPKKit
	}
	del, add := manualForwardArgs(candidateDir, pkgs)
	simulate := len(args) > 0 && args[0] == "--simulate"
	if simulate {
		args = args[1:]
	}
	installing := slices.Equal(args, add)
	if !installing && !slices.Equal(args, del) && !manualHoldArgs(args, "add") {
		return nil, ErrAPKSolver
	}
	if base != root && (!simulate || filepath.Dir(base) != "/tmp" || !strings.HasPrefix(filepath.Base(base), "wb-apk-preview-") || !privateDir(base)) {
		return nil, ErrAPKSolver
	}
	if err := checkManualKit(kit, manualKit()); err != nil {
		return nil, err
	}
	if err := VerifyManualCandidateKit(candidateDir); err != nil {
		return nil, err
	}
	options := manualAPKOptions(base)
	ctx := context.Background()
	if simulate {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		options = append(options, "--simulate")
	}
	if installing {
		options = append(options, "--allow-untrusted")
	}
	return runAPK104(ctx, append(options, args...))
}

func installActiveManual(control string, record manualActive, j manualJournal, candidateDir string, check func() error, run func(string, ...string) ([]byte, error)) error {
	if check == nil || run == nil {
		return ErrSnapshot
	}
	guard := func() error {
		if err := check(); err != nil {
			return err
		}
		current, err := currentManualRecord(control)
		if err != nil || current != record {
			return ErrSnapshot
		}
		return nil
	}
	if err := guard(); err != nil {
		return err
	}
	saved, err := readManualJournal(record.KeyDir)
	if err != nil || saved != j || !manualReceiptLayout(j.Root, j.Receipt, j.Backup, j.Slot, j.Archive, record.KeyDir, j.Scratch, j.Kit, candidateDir) || !manualReceiptPath(j.Root, control, j.Receipt, j.Backup, j.Slot, j.Archive, record.KeyDir, j.Scratch, j.Kit, candidateDir) {
		return ErrSnapshot
	}
	binding, err := manualReceiptBinding(j.Archive, record.KeyDir, j.ProgramSHA, j.ControllerSHA)
	if err != nil {
		return err
	}
	baseline, err := readManualReceipt(j.Receipt, j.Pin, binding)
	if err != nil {
		return err
	}
	baseline.hold = j.Hold
	hold, err := manualHoldFor(baseline)
	if err != nil || hold != baseline.hold {
		return ErrAPKInventory
	}
	verify := func(phase string) error {
		if err := guard(); err != nil {
			return err
		}
		report, err := InspectManualJournal(record.KeyDir)
		if err != nil {
			return err
		}
		if report.PackagePhase != phase {
			return ErrAPKInventory
		}
		if entries, e := os.ReadDir(j.Slot); e != nil || len(entries) != len(manualMoveOrder()) {
			return ErrSnapshot
		}
		if err := verifyParkedSettings(j, record.KeyDir); err != nil {
			return err
		}
		if phase == "original" || phase == "held" {
			if err := j.checkNikkiPage(); err != nil {
				return err
			}
		}
		return guard()
	}
	if err := verify("original"); err != nil {
		return err
	}
	execute := func(base string, args ...string) ([]byte, error) {
		if len(args) == 0 {
			return nil, ErrAPKSolver
		}
		if args[0] != "--simulate" {
			phase := "original"
			switch {
			case manualHoldArgs(args, "add"):
				if strings.Join(args[1:], " ") != baseline.hold {
					return nil, ErrAPKSolver
				}
			case args[0] == "add":
				phase = "removed"
			case baseline.hold != "":
				phase = "held"
			}
			if err := verify(phase); err != nil {
				return nil, err
			}
		} else if err := guard(); err != nil {
			return nil, err
		}
		return run(base, args...)
	}
	if err := installManualPackages(j.Root, j.Kit, candidateDir, baseline, guard, execute); err != nil {
		return err
	}
	return verify("candidate")
}

func verifyParkedSettings(j manualJournal, keyDir string) error {
	key, err := manualKey(filepath.Join(keyDir, "uci.key"))
	if err != nil {
		return err
	}
	defer clear(key)
	binding, err := manualDataKey(j.Archive, key)
	if err != nil {
		return err
	}
	defer clear(binding)
	bundle, err := openManualUCI(filepath.Join(j.Archive, "uci.wbk"), key)
	if err != nil {
		return err
	}
	defer clearBundle104(bundle)
	config := manualConfigStage(j.Scratch, binding)
	data := manualDataStage(j.Scratch, binding)
	if !privateDir(config) || !privateDir(data) || !matchManualUCI(config, bundle) {
		return ErrManualUCIChanged
	}
	if entries, e := os.ReadDir(config); e != nil || len(entries) != len(bundle.Secrets) {
		return ErrManualUCIChanged
	}
	if entries, e := os.ReadDir(j.Scratch); e != nil || len(entries) != 2 {
		return ErrSnapshot
	}
	change, err := readShutdown(j, keyDir)
	if err != nil {
		return err
	}
	if err := processStoppedTree(filepath.Join(j.Archive, "data.wbk"), data, binding, func(manualTree) (map[string]bool, error) {
		return map[string]bool{"nikki": true, "wellboard": true}, nil
	}, true, change); err != nil {
		return err
	}
	if !sameManualPair(j.Archive, keyDir, binding) {
		return ErrSnapshot
	}
	return nil
}

func installManualPackages(root, kit, candidateDir string, baseline manualState, check func() error, run func(string, ...string) ([]byte, error)) error {
	if check == nil || run == nil {
		return ErrSnapshot
	}
	candidate, records, err := manualBuildPins()
	if err != nil {
		return err
	}
	del, add := manualForwardArgs(candidateDir, candidate)
	verify := func(phase string) error {
		if err := check(); err != nil {
			return err
		}
		if err := checkManualKit(kit, manualKit()); err != nil {
			return err
		}
		if err := VerifyManualCandidateKit(candidateDir); err != nil {
			return err
		}
		cur, err := readManualPackageState(root)
		if err != nil {
			return err
		}
		got, err := manualPackagePhase(baseline, cur, candidate, records)
		if err != nil || got != phase {
			return ErrAPKInventory
		}
		if phase == "candidate" {
			if err := verifyManualCandidateFiles(root, candidateDir); err != nil {
				return err
			}
		} else {
			for _, name := range []string{"nikki", "wellboard", "config/nikki", "config/nikki.apk-new", "config/wellboard", "config/wellboard.apk-new"} {
				if _, err := os.Lstat(filepath.Join(root, "etc", name)); !errors.Is(err, os.ErrNotExist) {
					return ErrAPKConfigConflict
				}
			}
		}
		return check()
	}
	if err := verify("original"); err != nil {
		return err
	}
	if err := previewManualAdd(baseline, add, candidate, run); err != nil {
		return err
	}
	reverse := manualReinstallArgs(kit)
	if err := previewManualReinstall(baseline, reverse, func(base string, args ...string) ([]byte, error) {
		if err := check(); err != nil {
			return nil, err
		}
		return runManualAPK(root, kit, base, args...)
	}); err != nil {
		return err
	}
	_, holds, err := manualHeldState(baseline)
	if err != nil {
		return err
	}
	type stepPlan struct {
		before, after, action string
		args                  []string
		pkgs                  []package104
	}
	steps := []stepPlan{
		{"original", "removed", "Purging", del, indexedPackages()},
		{"removed", "candidate", "Installing", add, candidate},
	}
	if len(holds) != 0 {
		steps[0].before = "held"
		steps = slices.Insert(steps, 0, stepPlan{"original", "held", "", append([]string{"add"}, holds...), nil})
	}
	for _, step := range steps {
		matches := func(plan []byte) bool {
			if step.after == "held" {
				return manualHoldPlanMatches(plan, holds, false)
			}
			return manualPlanMatches(plan, step.action, step.pkgs)
		}
		if err := verify(step.before); err != nil {
			return err
		}
		plan, err := run(root, append([]string{"--simulate"}, step.args...)...)
		if err != nil || !matches(plan) {
			return ErrAPKSolver
		}
		if err := verify(step.before); err != nil {
			return err
		}
		actual, err := run(root, step.args...)
		if err != nil || !matches(actual) {
			if err == nil {
				err = ErrAPKSolver
			}
			cur, readErr := readManualPackageState(root)
			if readErr != nil {
				return errors.Join(err, readErr)
			}
			phase, phaseErr := manualPackagePhase(baseline, cur, candidate, records)
			if phaseErr != nil || (phase != step.before && phase != step.after) {
				return errors.Join(err, ErrAPKInventory)
			}
			return errors.Join(err, verify(phase))
		}
		if err := verify(step.after); err != nil {
			return err
		}
	}
	return nil
}

func verifyManualCandidateFiles(root, dir string) error {
	return verifyManualClientFiles(root, dir, factoryClient104)
}

func verifyManualClientFiles(root, dir, expected string) error {
	if expected != factoryClient104 && expected != activeClient104 && expected != committedClient104 {
		return ErrAPKConfigConflict
	}
	pkgs, _, err := manualBuildPins()
	if err != nil {
		return err
	}
	if err := VerifyManualCandidateKit(dir); err != nil {
		return err
	}
	paths := maps.Clone(candidatePaths104)
	for _, path := range []string{"lib/apk/packages/flock.alternatives", "lib/apk/packages/flock.list", "usr/bin/util-linux-flock"} {
		if _, ok := paths[path]; ok {
			return ErrAPKKit
		}
		paths[path] = "flock"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if err := checkPackageFiles104(ctx, root, dir, pkgs, paths, expected == activeClient104, expected == factoryClient104); err != nil {
		return err
	}
	state, err := manualReturnState(filepath.Join(root, "etc/config/wellboard"))
	if err != nil || state.Digest != expected || state.Mode != 0644 {
		return ErrAPKConfigConflict
	}
	for _, name := range []string{"config/nikki", "config/nikki.apk-new", "config/wellboard.apk-new", "rc.d/S99wellboard", "rc.d/K10wellboard"} {
		if _, err := os.Lstat(filepath.Join(root, "etc", name)); !errors.Is(err, os.ErrNotExist) {
			return ErrAPKConfigConflict
		}
	}
	if err := checkManualProgramBoot(root); err != nil {
		return err
	}
	if !bootDir104(filepath.Join(root, "bin")) {
		return ErrAPKConfigConflict
	}
	target, err := os.Lstat(filepath.Join(root, "bin/busybox"))
	if err != nil || !target.Mode().IsRegular() || target.Size() == 0 || target.Mode().Perm()&0122 != 0100 || target.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return ErrAPKConfigConflict
	}
	if link, err := os.Readlink(filepath.Join(root, "usr/bin/flock")); err != nil || link != "../../bin/busybox" {
		return ErrAPKConfigConflict
	}
	return VerifyManualCandidateKit(dir)
}
