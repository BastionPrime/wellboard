package profilecmd

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func TestManualTrialStart(t *testing.T) {
	for _, mode := range []string{"ok", "unarmed", "lost-before", "lost-after", "lost-final", "busy", "prepared", "commit", "other-manifest", "revision", "uci", "crash", "no-auth", "no-manager", "changed-profile"} {
		t.Run(mode, func(t *testing.T) {
			checks, launched, handoffs := 0, 0, 0
			digest := strings.Repeat("d", 64)
			failAt := map[string]int{"unarmed": 1, "lost-before": 2, "lost-after": 3, "lost-final": 4}[mode]
			s := trialStart{handoff: func() error { handoffs++; return nil },
				guard: func() error {
					checks++
					if checks == failAt {
						return errSetupConflict
					}
					return nil
				},
				stopped: func() error {
					if mode == "busy" {
						return errSetupConflict
					}
					return nil
				},
				active: func() error {
					if mode == "uci" {
						return errSetupConflict
					}
					return nil
				},
				launch: func(auth func() error) error {
					if mode == "no-auth" {
						return nil
					}
					if err := auth(); err != nil {
						return err
					}
					launched++
					if mode == "crash" {
						return errSetupConflict
					}
					return nil
				},
				identity: func(started bool) (string, error) {
					if started != (launched == 1) {
						t.Fatal("wrong phase")
					}
					if mode == "prepared" && !started || mode == "commit" && started {
						return "", errSetupConflict
					}
					if mode == "changed-profile" && started {
						return strings.Repeat("e", 64), nil
					}
					return digest, nil
				},
				runtime: func() (active104, error) {
					if mode == "no-manager" {
						return active104{}, errSetupConflict
					}
					a := active104{manager: 5, core: 7, revision: 1, digest: digest}
					if mode == "revision" {
						a.revision++
					}
					if mode == "other-manifest" {
						a.digest = strings.Repeat("f", 64)
					}
					return a, nil
				},
			}
			err := s.run()
			wantStep := map[string]string{
				"unarmed": "start_guard", "lost-before": "start_guard", "lost-after": "start_guard", "lost-final": "start_guard",
				"busy": "start_authorize", "prepared": "start_authorize", "no-auth": "start_authorize", "crash": "start_command",
				"commit": "start_profile", "changed-profile": "start_profile", "other-manifest": "start_manifest",
				"revision": "start_manifest", "uci": "start_uci", "no-manager": "start_runtime",
			}[mode]
			if got := switchFailure(true, err); got != wantStep {
				t.Errorf("start failure %q, want %q", got, wantStep)
			}
			want := 1
			switch mode {
			case "unarmed", "lost-before", "busy", "prepared", "no-auth":
				want = 0
			}
			if (err == nil) != (mode == "ok") || launched != want || mode == "ok" && checks != 4 || (handoffs == 1) != (mode == "ok") {
				t.Fatal(mode, err, launched, checks)
			}
		})
	}
}

func TestTrialCleanupYieldsLocks(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/trial.a0b1c2"
	ok := func() error { return nil }
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := waitForTrialCleanup(dir, ok); !errors.Is(err, errManualBusy) {
		t.Fatal(err)
	}
	if err := waitForTrialCleanup(dir, func() error { return errSetupConflict }); err != errSetupConflict {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := waitForTrialCleanup(dir, ok); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, path); err != nil {
		t.Fatal(err)
	}
	if err := waitForTrialCleanup(dir, ok); err != errSetupConflict {
		t.Fatal(err)
	}
}

func TestAcceptTrial(t *testing.T) {
	for _, mode := range []string{"ok", "other", "two", "link", "armed", "bad-mode", "missing", "hard-link"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			stage := dir + "/trial.Ab1234"
			file := stage + "/committing"
			token := strings.Repeat("d", 32)
			must := func(err error) {
				if err != nil {
					t.Fatal(err)
				}
			}
			must(os.Mkdir(stage, 0700))
			must(os.WriteFile(file, []byte(token), 0600))
			switch mode {
			case "other":
				token = strings.Repeat("e", 32)
			case "two":
				must(os.Mkdir(dir+"/trial.Zz9876", 0700))
			case "link":
				must(os.Rename(file, file+".orig"))
				must(os.Symlink(file+".orig", file))
			case "armed":
				must(os.WriteFile(stage+"/armed", nil, 0600))
			case "bad-mode":
				must(os.Chmod(file, 0644))
			case "missing":
				must(os.Remove(file))
			case "hard-link":
				must(os.Link(file, file+".copy"))
			}
			if err := acceptTrial(dir, token); (err == nil) != (mode == "ok") {
				t.Fatal(mode, err)
			}
			if _, err := os.Lstat(file); errors.Is(err, os.ErrNotExist) != (mode == "missing") {
				t.Fatal("wrong marker after handoff", err)
			}
			if mode == "ok" {
				data, err := os.ReadFile(file)
				if err != nil || string(data) != token {
					t.Fatal("fallback modified")
				}
			}
		})
	}
}
