package migration

import (
	"errors"
	"os"
	"path/filepath"
)

type ManualServicePlan struct {
	Recorded, Nikki, WellBoard bool
	NikkiPolicy, NikkiLAN      string
}

func (p ManualServicePlan) Valid() bool {
	return p.Recorded && (serviceStatus104{Nikki: &p.Nikki, WellBoard: &p.WellBoard, NikkiPolicy: p.NikkiPolicy, NikkiLAN: p.NikkiLAN}).valid()
}

func (p ServicePIDs104) ManualPlan() (ManualServicePlan, error) {
	s, err := p.status()
	if err != nil {
		return ManualServicePlan{}, err
	}
	return ManualServicePlan{Recorded: true, Nikki: *s.Nikki, WellBoard: *s.WellBoard, NikkiPolicy: s.NikkiPolicy, NikkiLAN: s.NikkiLAN}, nil
}

const serviceProduct = "wellboard-manual-services-v1"

// Persist the plan with the backup, before preparing the package receipt.
func captureManualServices(keyDir string, read func() (ServicePIDs104, error), guard func() error) (ManualServicePlan, error) {
	var empty ManualServicePlan
	if read == nil || guard == nil || !privateDir(keyDir) || guard() != nil {
		return empty, ErrSnapshot
	}
	if _, err := os.Lstat(filepath.Join(keyDir, "journal.wbk")); !errors.Is(err, os.ErrNotExist) {
		return empty, ErrRollbackExists
	}
	before, err := read()
	if err != nil {
		return empty, err
	}
	plan, err := before.ManualPlan()
	if err != nil {
		return empty, err
	}
	stable := func() error {
		after, err := read()
		if err != nil || after != before || guard() != nil {
			return ErrSnapshot
		}
		return nil
	}
	if err := writeManualRecord(keyDir, manualJournal{Services: plan}, serviceProduct, "services.wbk", sync104, stable); err != nil {
		return empty, err
	}
	return plan, nil
}

func savedManualServices(keyDir string) (ManualServicePlan, error) {
	rec, err := readManualRecord[manualJournal](keyDir, serviceProduct, "services.wbk")
	if err != nil {
		return ManualServicePlan{}, err
	}
	return rec.Services, nil
}
