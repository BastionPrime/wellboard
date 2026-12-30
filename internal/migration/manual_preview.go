package migration

func previewManualTransition(root, kit, dir string, baseline manualState, check func() error) error {
	if check == nil || check() != nil {
		return ErrSnapshot
	}
	pkgs, _, err := manualBuildPins()
	if err != nil {
		return err
	}
	forward := func(base string, args ...string) ([]byte, error) {
		if err := check(); err != nil {
			return nil, err
		}
		return runManualForwardAPK(root, kit, dir, base, args...)
	}
	reverse := func(base string, args ...string) ([]byte, error) {
		if err := check(); err != nil {
			return nil, err
		}
		return runManualAPK(root, kit, base, args...)
	}
	return previewManualSteps(baseline, kit, dir, pkgs, forward, reverse)
}

func previewManualSteps(baseline manualState, kit, dir string, pkgs []package104, forward, reverse func(string, ...string) ([]byte, error)) error {
	hold, err := manualHoldFor(baseline)
	if err != nil {
		return err
	}
	baseline.hold = hold
	held, names, err := manualHeldState(baseline)
	if err != nil {
		return err
	}
	if len(names) != 0 {
		if err := previewManualPlan(baseline, append([]string{"add"}, names...), forward, func(plan []byte) bool {
			return manualHoldPlanMatches(plan, names, false)
		}); err != nil {
			return err
		}
		if err := previewManualPlan(held, append([]string{"del"}, names...), reverse, func(plan []byte) bool {
			return manualHoldPlanMatches(plan, names, true)
		}); err != nil {
			return err
		}
	}
	del, add := manualForwardArgs(dir, pkgs)
	if err := previewManualPlan(held, del, forward, func(plan []byte) bool {
		return manualPlanMatches(plan, "Purging", indexedPackages())
	}); err != nil {
		return err
	}
	if err := previewManualAdd(baseline, add, pkgs, forward); err != nil {
		return err
	}
	return previewManualReinstall(baseline, manualReinstallArgs(kit), reverse)
}
