package profilecmd

import (
	"context"
	"errors"
	"github.com/wellboard/wellboard/internal/migration"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestTransitRejectsInvalid104(t *testing.T) {
	for _, devs := range []string{"", "lo", "br-lan,br-lan", "lan*", "br-lan;flush ruleset", "br-lan\n", "0123456789abcdef"} {
		g := transit104{owner: strings.Repeat("ac", 32), lan: strings.Split(devs, ","), run: func(string, ...string) ([]byte, error) { t.Fatal("nft invoked"); return nil, nil }}
		if g.protect(func() error { t.Fatal("rollback invoked"); return nil }) == nil {
			t.Fatal(devs)
		}
	}
}

func TestTransitNetns104(t *testing.T) {
	if os.Getenv("WB_TEST_TRANSIT_NETNS") != "1" {
		t.Skip("requires disposable netns")
	}
	if raw, err := nftTransit104("", "list", "tables"); err != nil || string(raw) != "table inet fixture115\n" {
		t.Fatal("not in test namespace")
	}
	packet := func(mode string) {
		t.Helper()
		if out, err := exec.Command("python3", "packets.py", mode).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", mode, err, out)
		}
	}
	g := transit104{owner: strings.Repeat("ac", 32), lan: []string{"br-lan", "br-extra"}, run: nftTransit104}
	packet("lan-direct")
	interrupted := errors.New("interrupted")
	if err := g.protect(func() error { packet("lan-blocked"); return interrupted }); !errors.Is(err, interrupted) {
		t.Fatal("interrupted", err)
	}
	packet("lan-blocked")
	id, err := g.handle()
	if err != nil || id == 0 {
		t.Fatal("missing guard", err)
	}
	reject := func(other transit104) {
		t.Helper()
		if other.protect(func() error { t.Fatal("accepted foreign guard"); return nil }) == nil {
			t.Fatal("unsafe reuse")
		}
		if now, err := g.handle(); err != nil || now != id {
			t.Fatal("guard replaced")
		}
		packet("lan-blocked")
	}
	other := g
	other.owner = strings.Repeat("bd", 32)
	reject(other)
	other = g
	other.lan = []string{"br-other"}
	reject(other)
	for _, scenario := range []string{"foreign", "probe-failed", "changed-profile", "expired", "post-release", "publish-failed", "confirmed-sync", "ok"} {
		t.Run(scenario, func(t *testing.T) {
			if _, _, err := g.acquire(); err != nil {
				t.Fatal(err)
			}
			reads, checked := 0, 0
			state := "pending"
			c := confirmation104{
				confirm: func(validate func() error) error {
					if err := validate(); err != nil {
						return err
					}
					packet("lan-direct")
					if scenario == "publish-failed" {
						return migration.ErrSnapshot
					}
					state = "confirmed"
					if scenario == "confirmed-sync" {
						return migration.ErrSnapshotPublished
					}
					return nil
				},
				state: func() (string, error) { return state, nil },
				pending: func() (string, string, error) {
					if scenario == "expired" && checked != 0 {
						return "", "", migration.ErrSnapshot
					}
					owner := g.owner
					if scenario == "foreign" {
						owner = strings.Repeat("bd", 32)
					}
					return strings.Join(g.lan, ","), owner, nil
				},
				run: g.run,
				read: func() (active104, error) {
					reads++
					a := active104{manager: 5, core: 6, revision: 7}
					if scenario == "changed-profile" && reads == 2 {
						a.revision++
					}
					if scenario == "post-release" && reads == 3 {
						return active104{}, errSetupConflict
					}
					return a, nil
				},
				probe: func(ctx context.Context, rev uint64) error {
					checked++
					if rev != 7 {
						t.Fatal("wrong revision")
					}
					packet("lan-blocked")
					if scenario == "probe-failed" {
						return errSetupConflict
					}
					return nil
				},
			}
			err := c.apply()
			if (scenario == "ok") != (err == nil) || (scenario == "foreign") != (checked == 0) {
				t.Fatal(err, checked)
			}
			if scenario == "confirmed-sync" && !errors.Is(err, migration.ErrSnapshotPublished) {
				t.Fatal("lost sync error")
			}
			if scenario == "ok" || scenario == "confirmed-sync" {
				packet("lan-direct")
			} else {
				packet("lan-blocked")
			}
		})
	}
	if _, _, err := g.acquire(); err != nil {
		t.Fatal(err)
	}
	if err := g.protect(func() error { packet("lan-blocked"); return nil }); err != nil {
		t.Fatal("retry", err)
	}
	packet("lan-direct")
	if raw, err := nftTransit104("", "list", "tables"); err != nil || string(raw) != "table inet fixture115\n" {
		t.Fatal("cleanup", err)
	}
	if err := g.protect(func() error {
		if _, err := nftTransit104("add rule inet wb_return104 transit iifname \"br-other\" drop\n", "-f", "-"); err != nil {
			t.Fatal(err)
		}
		return nil
	}); err == nil {
		t.Fatal("removed modified table")
	}
	id, err = g.handle()
	if err != nil || id == 0 {
		t.Fatal("modified table missing")
	}
	reject(g)
}

func TestConfirmationWithoutGuard104(t *testing.T) {
	for _, scenario := range []string{"no-lan", "missing", "retry", "late-table", "no-owner", "unknown-state"} {
		t.Run(scenario, func(t *testing.T) {
			reads, probes, queries := 0, 0, 0
			c := confirmation104{confirm: func(check func() error) error {
				if scenario == "retry" {
					return nil
				}
				return check()
			},
				state: func() (string, error) { t.Fatal("unexpected guard restore"); return "", errSetupConflict },
				pending: func() (string, string, error) {
					switch scenario {
					case "missing":
						return "br-lan", strings.Repeat("ab", 32), nil
					case "no-owner":
						return "br-lan", "", nil
					case "unknown-state":
						return "", "", errSetupConflict
					}
					return "", "", nil
				},
				run: func(input string, args ...string) ([]byte, error) {
					if strings.Join(args, " ") != "-j list tables" {
						t.Fatal("unexpected mutation", args)
					}
					queries++
					if scenario == "late-table" && queries == 2 {
						return []byte(`{"nftables":[{"table":{"family":"inet","name":"wb_return104","handle":123}}]}`), nil
					}
					return []byte(`{"nftables":[]}`), nil
				},
				read:  func() (active104, error) { reads++; return active104{revision: 2}, nil },
				probe: func(context.Context, uint64) error { probes++; return nil },
			}
			err := c.apply()
			if (err == nil) != (scenario == "no-lan" || scenario == "retry") {
				t.Fatal(err)
			}
			if scenario == "no-lan" || scenario == "late-table" {
				if reads != 3 || probes != 1 {
					t.Fatal(reads, probes)
				}
			} else if reads != 0 || probes != 0 {
				t.Fatal(reads, probes)
			}
		})
	}
}
