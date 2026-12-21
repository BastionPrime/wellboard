package migration

import (
	"github.com/wellboard/wellboard/internal/model"
	"os"
	"path/filepath"
)

type ServicePlan104 struct {
	Nikki, WellBoard bool
	NikkiPolicy      string
}

func checkRestored104(etc string) error {
	u, err := uciPaths104(etc)
	if err != nil {
		return err
	}
	if !defaultsReady104(etc) || !originalInit104(etc) {
		return ErrAPKConfigConflict
	}
	_, held, err := bootPair104(etc, u.slot)
	if err != nil || len(held) != 0 {
		return ErrAPKConfigConflict
	}
	sums, err := u.manifest()
	if err != nil {
		return err
	}
	for _, name := range uciNames104 {
		state, err := configState104(filepath.Join(u.dir, name))
		if err != nil || state != sums[name] {
			return ErrAPKConfigConflict
		}
	}
	return checkDataState104(etc, false)
}

func checkEngine104(engine string) error {
	digest := map[string]string{"mihomo-meta": "e225074d0ae4620f2558cc679e027e39da84fd261bb05ca0f0eb4e5976473031", "mihomo-alpha": "d64c8634a9fcc6630a5216cb9509a73b33ac286ade97a2c3f6a681e1800aab60"}[engine]
	for _, dir := range []string{"/usr/libexec", "/etc/nikki", "/etc/nikki/scripts"} {
		if !bootDir104(dir) {
			return ErrAPKConfigConflict
		}
	}
	path, err := filepath.EvalSymlinks("/usr/bin/mihomo")
	if err != nil || path != "/usr/libexec/mihomo" {
		return ErrAPKInventory
	}
	st, err := os.Lstat(path)
	if err != nil || st.Mode() != 0755 {
		return ErrAPKInventory
	}
	for file, want := range map[string]string{path: digest, "/etc/nikki/scripts/include.sh": "7e6d35d1c0f2d4341aa3b0e628c5a78838dcc5e5cf12e9185864c85671563f01", "/etc/nikki/scripts/firewall_include.sh": "e318294b7f12607d0e62ea0eee7fc11bbfcb85de430694092035adb9627520c4"} {
		if _, err := checkAPK104(file, want); err != nil {
			return err
		}
	}
	return nil
}

func RestoredServices104() (ServicePlan104, error) {
	var plan ServicePlan104
	if VerifyRecovery104() != nil || CheckRecoveryBaseline104() != nil || LegacyInstalled104() != nil {
		return plan, ErrAPKInventory
	}
	raw, err := readLegacy(filepath.Join(Recovery104, "receipt.json"), 1024, true)
	var record recoveryRecord104
	if err != nil || !model.StrictJSON(raw, &record) || !record.Services.valid() {
		return plan, ErrAPKKit
	}
	if err := checkRestored104("/etc"); err != nil {
		return plan, err
	}
	if err := ensureOwners104("/", nil, false); err != nil {
		return plan, err
	}
	if *record.Services.Nikki {
		if err := checkEngine104(record.Engine); err != nil {
			return plan, err
		}
	}
	return ServicePlan104{Nikki: *record.Services.Nikki, WellBoard: *record.Services.WellBoard, NikkiPolicy: record.Services.NikkiPolicy}, nil
}

func PreparedLAN104() (string, string, error) {
	raw, err := readLegacy(filepath.Join(Recovery104, "receipt.json"), 1024, true)
	var r recoveryRecord104
	if err != nil || !model.StrictJSON(raw, &r) || !r.Services.valid() {
		return "", "", ErrAPKKit
	}
	lan := r.Services.NikkiLAN
	if lan == "" || lan == "router-only:" {
		return "", "", nil
	}
	return lan, r.Services.NikkiPolicy, nil
}
