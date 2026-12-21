package migration

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func trialFixture104(t *testing.T) (trial104, *trialClock104) {
	t.Helper()
	etc := legacyBootFixture104(t)
	now := &trialClock104{"cbe7a925-f1e3-48d0-96d2-e17296dda70d", 12345}
	tr := trial104{filepath.Join(etc, ".wellboard-uci104"), filepath.Join(etc, "recovery"), func() (trialClock104, error) { return *now, nil }}
	if os.Mkdir(tr.recovery, 0700) != nil || write104(filepath.Join(tr.recovery, "receipt.json"), []byte("fixture")) != nil {
		t.Fatal("fixture")
	}
	return tr, now
}

func TestTrialClock104(t *testing.T) {
	one, e := currentTrialClock104()
	if e != nil {
		t.Fatal(e)
	}
	two, e := currentTrialClock104()
	if e != nil || one.boot != two.boot || two.nanos < one.nanos {
		t.Fatal("clock")
	}
}

func TestTrialRecovery104(t *testing.T) {
	for _, scenario := range []string{"deadline", "reboot", "backwards", "unreadable", "forced", "retry", "early-failure"} {
		t.Run(scenario, func(t *testing.T) {
			tr, now := trialFixture104(t)
			etc := filepath.Dir(tr.slot)
			calls := 0
			off := func() error { return nil }
			rollback := func() error {
				calls++
				if state, err := tr.status(); err != nil || state != "recovering" {
					t.Fatal("not durably marked", err)
				}
				if calls == 1 && scenario == "retry" {
					return ErrSnapshot
				}
				return rollback104(etc, off, off, off, func() error { return checkRestored104(etc) })
			}
			guard := func() error {
				if _, err := os.Lstat(tr.slot); err == nil {
					if state, err := tr.status(); err != nil || state != "pending" {
						t.Fatal("unprotected mutation", err)
					}
					if scenario == "early-failure" {
						return ErrSnapshot
					}
				}
				return nil
			}
			save := func() error {
				return saveOrRollback104(etc, guard, func() error { _, err := tr.recover(true, rollback); return err }, tr.stage, nil)
			}
			if err := save(); scenario == "early-failure" {
				if !errors.Is(err, ErrReverted104) || calls != 1 {
					t.Fatal(err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				now.nanos += trialLimit104 - 1
				if err := save(); !errors.Is(err, ErrRollbackExists) {
					t.Fatal("deadline could be extended", err)
				}
				if state, err := tr.recover(false, rollback); err != nil || state != "pending" || calls != 0 {
					t.Fatal("premature", err)
				}
				switch scenario {
				case "reboot":
					now.boot = "8281ca7e-c93a-43fc-9ba7-31c3413d5dcc"
				case "backwards":
					now.nanos = 10
				case "unreadable":
					tr.clock = func() (trialClock104, error) { return trialClock104{}, ErrSnapshot }
				case "forced":
				default:
					now.nanos++
				}
				state, err := tr.recover(scenario == "forced", rollback)
				if scenario == "retry" {
					if err == nil || state != "recovering" {
						t.Fatal("failure not retained")
					}
					now.nanos = 12346
					state, err = tr.recover(false, rollback)
				}
				if err != nil || state != "restored" {
					t.Fatal(state, err)
				}
			}
			count := calls
			if state, err := tr.recover(false, rollback); err != nil || state != "restored" || calls != count || checkRestored104(etc) != nil {
				t.Fatal("repeated tick", err)
			}
		})
	}
}

func TestTrialFailClosed104(t *testing.T) {
	for _, scenario := range []string{"no-clock", "receipt", "tampered-time", "malformed", "link", "mode", "overlap", "absent", "changed-manifest"} {
		t.Run(scenario, func(t *testing.T) {
			tr, _ := trialFixture104(t)
			etc := filepath.Dir(tr.slot)
			if scenario == "no-clock" {
				tr.clock = func() (trialClock104, error) { return trialClock104{}, ErrSnapshot }
			}
			off := func() error { return nil }
			err := saveOrRollback104(etc, off, off, tr.stage, nil)
			if scenario == "no-clock" {
				links, e := bootScan104(filepath.Join(etc, "rc.d"))
				if err == nil || e != nil || len(links) != 4 {
					t.Fatal("altered links")
				}
				if _, e := os.Lstat(tr.slot); !os.IsNotExist(e) {
					t.Fatal("published")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(tr.slot, "trial.pending")
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "receipt":
				err = os.WriteFile(filepath.Join(tr.recovery, "receipt.json"), []byte("other"), 0600)
			case "changed-manifest":
				err = os.WriteFile(filepath.Join(tr.slot, "manifest.json"), []byte("{}"), 0600)
			case "tampered-time":
				err = os.WriteFile(file, []byte(strings.Replace(string(data), "12345", "12346", 1)), 0600)
			case "malformed":
				err = os.WriteFile(file, []byte("{"), 0600)
			case "mode":
				err = os.Chmod(file, 0644)
			case "link":
				if err = os.Rename(file, file+".orig"); err == nil {
					err = os.Symlink(file+".orig", file)
				}
			case "overlap":
				err = write104(filepath.Join(tr.slot, "trial.restored"), data)
			case "absent":
				err = os.Remove(file)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tr.recover(true, func() error { t.Fatal("rollback with invalid journal"); return nil }); err == nil {
				t.Fatal("invalid journal accepted")
			}
		})
	}
}

func TestTrialTransit104(t *testing.T) {
	for _, lan := range []string{"off", "core-only", "router-only:", "br-lan,br-extra", "lo", "br-lan,br-lan", "br-lan;bad", ""} {
		t.Run(lan, func(t *testing.T) {
			tr, _ := trialFixture104(t)
			active, wb := lan != "off", false
			policy := strings.Repeat("af", 32)
			name := lan
			if !active {
				policy = ""
				name = ""
			}
			if lan == "core-only" {
				policy = lan
				name = ""
			}
			receipt := recoveryRecord104{Services: serviceStatus104{WellBoard: &wb, Nikki: &active, NikkiPolicy: policy, NikkiLAN: name}}
			raw, err := json.Marshal(receipt)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(tr.recovery, "receipt.json"), raw, 0600); err != nil {
				t.Fatal(err)
			}
			off := func() error { return nil }
			if err := saveOrRollback104(filepath.Dir(tr.slot), off, off, tr.stage, nil); err != nil {
				t.Fatal(err)
			}
			if _, _, err := tr.transit(); err == nil {
				t.Fatal("armed during normal trial")
			}
			pendingLAN, pendingID, pendingErr := tr.transitFor("pending")
			if lan == "br-lan,br-extra" && (pendingErr != nil || pendingLAN != lan || len(pendingID) != 64) {
				t.Fatal("guard missing before stop", pendingErr)
			}
			if err := tr.move("pending", "recovering"); err != nil {
				t.Fatal(err)
			}
			got, id, err := tr.transit()
			switch lan {
			case "off", "core-only", "router-only:":
				if err != nil || got != "" || id != "" {
					t.Fatal("unexpected guard", err)
				}
			case "br-lan,br-extra":
				if err != nil || got != lan || len(id) != 64 || id != pendingID {
					t.Fatal("missing guard", err)
				}
				if _, again, e := tr.transit(); e != nil || again != id {
					t.Fatal("unstable owner")
				}
				if err := tr.move("recovering", "restored"); err != nil {
					t.Fatal(err)
				}
				if lan, id, e := tr.transit(); e != nil || lan != "" || id != "" {
					t.Fatal("rearmed on retry")
				}
			default:
				if err == nil {
					t.Fatal("invalid LAN accepted")
				}
			}
		})
	}
}

func TestTrialConfirm104(t *testing.T) {
	for _, scenario := range []string{"ok", "nil", "unhealthy", "expired", "deadline-during-check", "reboot-during-check", "replaced", "overlap", "restored", "recovering", "changed-binding"} {
		t.Run(scenario, func(t *testing.T) {
			tr, now := trialFixture104(t)
			off := func() error { return nil }
			if err := saveOrRollback104(filepath.Dir(tr.slot), off, off, tr.stage, nil); err != nil {
				t.Fatal(err)
			}
			nextBoot := "8281ca7e-c93a-43fc-9ba7-31c3413d5dcc"
			path := filepath.Join(tr.slot, "trial.pending")
			original, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			checks := 0
			validate := func() error {
				checks++
				if state, e := tr.status(); e != nil || state != "pending" {
					t.Fatal("guard not armed during check", e)
				}
				switch scenario {
				case "unhealthy":
					return ErrAPKConfigConflict
				case "deadline-during-check":
					now.nanos += trialLimit104
				case "reboot-during-check":
					now.boot = nextBoot
				case "changed-binding":
					return os.WriteFile(filepath.Join(tr.slot, "manifest.json"), []byte("{}"), 0600)
				case "overlap":
					return write104(filepath.Join(tr.slot, "trial.confirmed"), original)
				case "replaced":
					now.nanos++
					if err := os.Remove(path); err != nil {
						t.Fatal(err)
					}
					if err := tr.stage(tr.slot); err != nil {
						t.Fatal(err)
					}
				}
				return nil
			}
			switch scenario {
			case "expired":
				now.nanos += trialLimit104
			case "nil":
				validate = nil
			case "restored", "recovering":
				if err := tr.move("pending", scenario); err != nil {
					t.Fatal(err)
				}
			}
			err = tr.confirm(validate)
			switch scenario {
			case "ok":
				if err != nil || checks != 1 {
					t.Fatal("confirmation", err, checks)
				}
				now.boot = nextBoot
				now.nanos = 1
				if err := tr.confirm(validate); err != nil || checks != 1 {
					t.Fatal("retry after reboot", err, checks)
				}
				for _, force := range []bool{false, true} {
					state, e := tr.recover(force, func() error { t.Fatal("reverted confirmed installation"); return nil })
					if state != "confirmed" || force != (e != nil) {
						t.Fatal(state, e)
					}
				}
				if _, _, e := tr.transit(); e == nil {
					t.Fatal("rollback guard rearmed")
				}
			case "nil", "expired", "restored", "recovering":
				if err == nil || checks != 0 {
					t.Fatal("invalid validation", err, checks)
				}
			default:
				if err == nil || checks != 1 {
					t.Fatal("accepted invalid trial", err, checks)
				}
				if _, e := os.Lstat(path); e != nil {
					t.Fatal("lost pending record", e)
				}
				if scenario == "deadline-during-check" || scenario == "reboot-during-check" || scenario == "unhealthy" {
					calls := 0
					state, e := tr.recover(scenario == "unhealthy", func() error { calls++; return nil })
					if e != nil || state != "restored" || calls != 1 {
						t.Fatal("no recovery", state, e, calls)
					}
				}
			}
		})
	}
}
