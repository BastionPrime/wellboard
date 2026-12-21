package profilecmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/migration"
)

func TestHandoff104(t *testing.T) {
	for _, scenario := range []string{"ok", "watch", "changed-plan", "changed-service", "changed-owner", "foreign", "failed-stop", "still-running", "deadline", "missing-rule", "no-lan", "draft-before", "draft-after-watch", "draft-at-stop", "draft-no-lan"} {
		t.Run(scenario, func(t *testing.T) {
			owner := strings.Repeat("ab", 32)
			lan := "br-lan"
			policy := strings.Repeat("cd", 32)
			running, watching, armed, stopCalled := true, false, false, false
			if scenario == "no-lan" || scenario == "draft-no-lan" {
				lan = ""
				running = false
			}
			if scenario == "foreign" {
				armed = true
			}
			sentinel := errors.New("test refusal")
			h := handoff104{lan: lan, policy: policy, baseline: func() error { return nil }}
			h.clean = func() error {
				if scenario == "draft-before" || scenario == "draft-no-lan" || scenario == "draft-after-watch" && watching || scenario == "draft-at-stop" && armed {
					return sentinel
				}
				return nil
			}
			h.watch = func() error {
				if scenario == "watch" {
					return sentinel
				}
				watching = true
				return nil
			}
			h.read = func() (migration.ServicePIDs104, error) {
				pid := 43
				if armed && scenario == "changed-service" {
					pid++
				}
				return migration.ServicePIDs104{Nikki: pid, NikkiSupervisor: 42, NikkiPolicy: policy, NikkiLAN: lan}, nil
			}
			h.ready = func() (migration.ServicePlan104, error) {
				if !watching || stopCalled {
					t.Fatal("preflight order")
				}
				return migration.ServicePlan104{Nikki: scenario != "changed-plan", NikkiPolicy: policy}, nil
			}
			h.pending = func() (string, string, error) {
				if scenario == "deadline" && stopCalled {
					return "", "", sentinel
				}
				if scenario == "changed-owner" && armed {
					return lan, "mismatch", nil
				}
				return lan, owner, nil
			}
			h.run = func(input string, args ...string) ([]byte, error) {
				if !watching || lan == "" {
					t.Fatal("unexpected nft call")
				}
				switch strings.Join(args, " ") {
				case "-j list tables":
					if !armed {
						return []byte(`{"nftables":[]}`), nil
					}
					tag := owner
					if scenario == "foreign" {
						tag = "foreign"
					}
					return []byte(fmt.Sprintf(`{"nftables":[{"table":{"family":"inet","name":"wb_return104","comment":"wb:trial:%s","handle":123}}]}`, tag)), nil
				case "-f -":
					if armed || !strings.Contains(input, `iifname "br-lan" drop`) {
						t.Fatal("wrong guard")
					}
					armed = true
					return nil, nil
				case "-s -nn list table inet wb_return104":
					if scenario == "missing-rule" && stopCalled {
						return nil, sentinel
					}
					_, want, err := h.guard.rules()
					return []byte(want), err
				case "delete table inet handle 123":
					if !running {
						t.Fatal("released before service returned")
					}
					armed = false
					return nil, nil
				default:
					t.Fatal("unexpected operation", args)
					return nil, sentinel
				}
			}
			h.stop = func() error {
				if !armed || !watching || stopCalled || h.id != 123 {
					t.Fatal("unguarded stop")
				}
				stopCalled = true
				if scenario == "failed-stop" {
					return sentinel
				}
				running = scenario == "still-running"
				return nil
			}
			h.off = func() error {
				if running {
					return sentinel
				}
				return nil
			}
			if scenario == "draft-before" || scenario == "draft-no-lan" {
				if h.check() == nil || watching || armed || stopCalled {
					t.Fatal("draft accepted before publication")
				}
				return
			}
			if err := h.check(); err != nil {
				t.Fatal(err)
			}
			err := h.begin()
			if scenario == "draft-after-watch" && armed {
				t.Fatal("guard installed with pending edits")
			}
			if scenario == "draft-at-stop" && !armed {
				t.Fatal("missed late edit case")
			}
			expectStop := scenario == "ok" || scenario == "failed-stop" || scenario == "still-running" || scenario == "deadline" || scenario == "missing-rule"
			if stopCalled != expectStop || (err == nil) != (scenario == "ok" || scenario == "no-lan") {
				t.Fatal("unexpected transition", err, stopCalled)
			}
			if expectStop && !armed {
				t.Fatal("lost protection")
			}
			if scenario == "ok" {
				if err := h.check(); err != nil {
					t.Fatal(err)
				}
				if err := h.guard.protect(func() error { running = true; return nil }); err != nil || armed {
					t.Fatal("retry", err)
				}
			}
		})
	}
}

func TestHandoffEarlyFailure104(t *testing.T) {
	for _, scenario := range []string{"watch-failure", "still-active", "already-guarded", "not-running", "different-owner"} {
		t.Run(scenario, func(t *testing.T) {
			owner := strings.Repeat("ba", 32)
			present := scenario == "already-guarded" || scenario == "different-owner"
			created, deleted, called := false, false, false
			g := transit104{lan: []string{"br-lan"}, owner: owner}
			g.run = func(input string, args ...string) ([]byte, error) {
				switch strings.Join(args, " ") {
				case "-j list tables":
					if !present {
						return []byte(`{"nftables":[]}`), nil
					}
					tag := owner
					if scenario == "different-owner" {
						tag = "foreign"
					}
					return []byte(fmt.Sprintf(`{"nftables":[{"table":{"family":"inet","name":"wb_return104","comment":"wb:trial:%s","handle":123}}]}`, tag)), nil
				case "-f -":
					created = true
					present = true
					return nil, nil
				case "-s -nn list table inet wb_return104":
					_, want, err := g.rules()
					return []byte(want), err
				case "delete table inet handle 123":
					deleted = true
					present = false
					return nil, nil
				default:
					t.Fatal(args)
					return nil, errSetupConflict
				}
			}
			err := g.recover(func() error {
				called = true
				if scenario == "watch-failure" {
					return errSetupConflict
				}
				if (scenario != "still-active") != present {
					t.Fatal("guard state at rollback", present)
				}
				return nil
			}, func() bool { return scenario != "not-running" })
			if created != (scenario == "not-running") || deleted != (scenario == "not-running" || scenario == "already-guarded") || called != (scenario != "different-owner") || present != (scenario == "different-owner") || (err != nil) != (scenario == "watch-failure" || scenario == "different-owner") {
				t.Fatal(err, created, deleted, called, present)
			}
		})
	}
}

func TestUCIReady104(t *testing.T) {
	for _, scenario := range []string{"no-rpcd", "clean", "global", "uci-failed", "second-session", "empty-delta", "snapshot-files", "snapshot-delta", "link", "bad-dir"} {
		t.Run(scenario, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "rpcd")
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			if scenario != "no-rpcd" {
				must(os.MkdirAll(filepath.Join(dir, "uci-first"), 0700))
			}
			switch scenario {
			case "second-session", "snapshot-files", "snapshot-delta", "empty-delta":
				name := scenario
				if scenario == "second-session" || scenario == "empty-delta" {
					name = "uci-second"
				}
				delta := []byte("network.lan.proto='static'\n")
				if scenario == "empty-delta" {
					delta = nil
				}
				must(os.Mkdir(filepath.Join(dir, name), 0700))
				must(os.WriteFile(filepath.Join(dir, name, "network"), delta, 0600))
			case "link":
				must(os.Symlink("uci-first", filepath.Join(dir, "uci-linked")))
			case "bad-dir":
				must(os.WriteFile(filepath.Join(dir, "uci-bad"), nil, 0600))
			}
			err := uciReady104(dir, func(path string, args ...string) ([]byte, error) {
				if path != "/sbin/uci" || strings.Join(args, " ") != "-q changes" {
					t.Fatal("must check all packages")
				}
				if scenario == "global" {
					return []byte("firewall.lan.input='DROP'"), nil
				}
				if scenario == "uci-failed" {
					return nil, errSetupConflict
				}
				return nil, nil
			})
			want := scenario == "no-rpcd" || scenario == "clean" || scenario == "empty-delta"
			if (err == nil) != want {
				t.Fatal("unexpected result", err)
			}
		})
	}
}
