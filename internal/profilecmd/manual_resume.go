package profilecmd

import "github.com/wellboard/wellboard/internal/migration"

func resumeManualServices(a serviceActions104, want migration.ManualServicePlan, guard func() error) error {
	if !want.Valid() || guard == nil || a.read == nil || a.off == nil || a.pause == nil || a.start == nil {
		return errSetupConflict
	}
	read, start := a.read, a.start
	a.plan = func() (migration.ServicePlan104, error) {
		if err := guard(); err != nil {
			return migration.ServicePlan104{}, err
		}
		return migration.ServicePlan104{WellBoard: want.WellBoard, Nikki: want.Nikki, NikkiPolicy: want.NikkiPolicy}, nil
	}
	var last migration.ServicePIDs104
	a.read = func() (migration.ServicePIDs104, error) {
		current, err := read()
		if err != nil {
			return current, err
		}
		observed, err := current.ManualPlan()
		if err != nil || observed.WellBoard && !want.WellBoard || observed.Nikki && (!want.Nikki || observed.NikkiPolicy != want.NikkiPolicy || observed.NikkiLAN != want.NikkiLAN) {
			return current, errSetupConflict
		}
		last = current
		return current, nil
	}
	a.start = func(name string) error {
		if err := guard(); err != nil {
			return err
		}
		current, err := read()
		if err != nil || current != last {
			return errSetupConflict
		}
		return start(name)
	}
	if err := a.resume(); err != nil {
		return err
	}
	if err := guard(); err != nil {
		return err
	}
	current, err := read()
	if err != nil || current != last {
		return errSetupConflict
	}
	return nil
}

func observeManualServices(want migration.ManualServicePlan, guard func() error, read func() (migration.ServicePIDs104, error), pause func()) error {
	if !want.Valid() || guard == nil || read == nil || pause == nil {
		return errSetupConflict
	}
	if err := guard(); err != nil {
		return err
	}
	before, err := read()
	if err != nil {
		return err
	}
	plan, err := before.ManualPlan()
	if err != nil || plan != want {
		return errSetupConflict
	}
	pause()
	if err := guard(); err != nil {
		return err
	}
	after, err := read()
	if err != nil || after != before {
		return errSetupConflict
	}
	return nil
}
