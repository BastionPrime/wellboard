package profilecmd

import (
	"strings"
	"testing"
)

func TestManualRunningTrialStop(t *testing.T) {
	for _, mode := range []string{"running", "stopped", "guard", "journal", "foreign", "wrong-sha", "revision", "manager", "pid-change", "config-change", "lost-marker", "failure", "still-running", "off-status", "lost-lock", "changed-marker", "changed-uci"} {
		t.Run(mode, func(t *testing.T) {
			var calls, reads, guards, marks, verifies int
			sha := strings.Repeat("a", 64)
			s := trialStop{
				uci: func(retry bool) error {
					if retry || mode == "changed-uci" {
						return errSetupConflict
					}
					return nil
				},
				check: func() error {
					guards++
					if mode == "guard" && guards == 2 || mode == "lost-lock" && guards == 3 {
						return errSetupConflict
					}
					return nil
				},
				marker: func() error {
					marks++
					if mode == "lost-marker" && marks == 2 || mode == "changed-marker" && marks == 4 {
						return errSetupConflict
					}
					return nil
				},
				stopped: func() error {
					if mode == "stopped" || calls == 1 && mode != "still-running" {
						return nil
					}
					return errSetupConflict
				},
				identity: func(retry bool) (string, error) {
					if retry {
						t.Fatal("unexpected retry")
					}
					if mode == "journal" {
						return "", errSetupConflict
					}
					if mode == "wrong-sha" {
						return strings.Repeat("b", 64), nil
					}
					return sha, nil
				},
				runtime: func() (active104, error) {
					reads++
					a := active104{manager: 5, core: 7, revision: 1, digest: sha}
					switch mode {
					case "foreign":
						return active104{}, errSetupConflict
					case "revision":
						a.revision++
					case "manager":
						a.manager = a.core
					case "pid-change":
						a.core += reads
					case "config-change":
						if reads == 2 {
							a.digest = strings.Repeat("d", 64)
						}
					}
					return a, nil
				},
				disable: func(auth func() error) error {
					if err := auth(); err != nil {
						return err
					}
					calls++
					if mode == "failure" {
						return errSetupConflict
					}
					return nil
				},
				verify: func() error {
					verifies++
					if mode == "off-status" {
						return errSetupConflict
					}
					return nil
				},
			}
			err := s.run()
			if (err == nil) != (mode == "running" || mode == "stopped") {
				t.Fatal(mode, err)
			}
			want := 0
			switch mode {
			case "running", "failure", "still-running", "off-status", "lost-lock", "changed-marker":
				want = 1
			}
			if calls != want || mode == "running" && (verifies != 1 || reads != 2) || mode == "stopped" && reads != 0 {
				t.Fatal(mode, calls, reads, verifies)
			}
		})
	}
}

func TestTrialInterruptedStop(t *testing.T) {
	for _, mode := range []string{"commit", "ended", "foreign", "restarted", "different-core", "lock", "again", "no-commit", "journal", "re-enabled"} {
		t.Run(mode, func(t *testing.T) {
			sha := strings.Repeat("d", 64)
			n, rechecks, verified := 0, 0, false
			s := trialStop{
				uci: func(retry bool) error {
					if retry != (n == 1) {
						t.Fatal("wrong phase")
					}
					if retry && mode == "re-enabled" {
						return errSetupConflict
					}
					return nil
				},
				check: func() error {
					if mode == "lock" && n > 0 {
						return errSetupConflict
					}
					return nil
				},
				marker: func() error {
					if mode == "journal" && n > 0 {
						return errSetupConflict
					}
					return nil
				},
				stopped: func() error {
					if n == 2 || mode == "ended" && n == 1 {
						return nil
					}
					return errSetupConflict
				},
				verify: func() error { verified = true; return nil },
				identity: func(retry bool) (string, error) {
					if retry {
						rechecks++
						if n != 1 {
							t.Fatal("unarmed")
						}
						if mode == "no-commit" {
							return "", errSetupConflict
						}
						if mode == "different-core" {
							return strings.Repeat("e", 64), nil
						}
					}
					return sha, nil
				},
				runtime: func() (active104, error) {
					a := active104{manager: 5, core: 7, revision: 1, digest: sha}
					if n > 0 {
						if mode == "foreign" {
							return active104{}, errSetupConflict
						}
						if mode == "restarted" {
							a.manager++
						}
					}
					return a, nil
				},
				disable: func(auth func() error) error {
					if err := auth(); err != nil {
						return err
					}
					n++
					if n == 1 || mode == "again" {
						return errTrialCommandFailed
					}
					return nil
				},
			}
			err := s.run()
			ok := mode == "commit" || mode == "ended"
			want := 1
			if mode == "commit" || mode == "again" {
				want = 2
			}
			if (err == nil) != ok || verified != ok || n != want || rechecks > 1 || n == 2 && rechecks != 1 {
				t.Fatal(mode, err, n, rechecks, verified)
			}
		})
	}
}

func TestTrialRestoreYieldsBeforeAPK(t *testing.T) {
	ok := func() error { return nil }
	conflict := func() error { return errSetupConflict }
	if beforeTrialRestore(conflict, ok) != errManualBusy {
		t.Fatal("did not yield locks to waiting init")
	}
	if beforeTrialRestore(conflict, conflict) != errSetupConflict {
		t.Fatal("ignored live process")
	}
	if beforeTrialRestore(ok, conflict) != nil {
		t.Fatal("strict verification rejected")
	}
}
