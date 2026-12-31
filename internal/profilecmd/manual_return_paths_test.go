package profilecmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/wellboard/wellboard/internal/migration"
)

func TestDelayedReturnConnectivity(t *testing.T) {
	for _, tc := range []struct{ name, order string }{{"router", "RRL"}, {"lan", "RLRL"}} {
		t.Run(tc.name, func(t *testing.T) {
			state := migration.ServicePIDs104{Nikki: 43, NikkiSupervisor: 42, NikkiPolicy: "core-only", WellBoard: 45}
			plan, err := state.ManualPlan()
			if err != nil {
				t.Fatal(err)
			}
			var order string
			failed := false
			probe := func(name, marker string) func(context.Context) error {
				return func(ctx context.Context) error {
					order += marker
					if _, ok := ctx.Deadline(); !ok || ctx.Err() != nil {
						t.Fatal("probe without live deadline")
					}
					if !failed && name == tc.name {
						failed = true
						return errManualProbeMiss
					}
					return nil
				}
			}
			confirm := func(ctx context.Context) error {
				return checkRestoredPaths(ctx, plan, func() error { return nil }, func() (migration.ServicePIDs104, error) {
					return state, nil
				}, probe("router", "R"), probe("lan", "L"), time.Millisecond)
			}
			primary := diagnosticPaths(t, true, "lan")
			if !errors.Is(primary, errManualInternet) {
				t.Fatal("missing active failure")
			}
			got := finishManualTrial(manualTrialResult{BeforeVerified: true}, primary,
				func(context.Context) error { return errManualAwaitingProbes }, confirm)
			if !got.BeforeVerified || !got.ReturnVerified || got.TrialVerified || got.InstallAuthorized || got.Error != "trial_connectivity_unverified" || got.SwitchFailure != "active_lan" || got.ReturnFailure != "" || order != tc.order {
				t.Fatalf("delayed recovery: order=%s error=%s return_verified=%t", order, got.Error, got.ReturnVerified)
			}
		})
	}
}

func returnServices(t *testing.T) (migration.ServicePIDs104, migration.ManualServicePlan) {
	t.Helper()
	state := migration.ServicePIDs104{Nikki: 43, NikkiSupervisor: 42, WellBoard: 45, NikkiPolicy: strings.Repeat("a", 64), NikkiLAN: "br-lan"}
	plan, err := state.ManualPlan()
	if err != nil {
		t.Fatal(err)
	}
	return state, plan
}

func TestReturnConnectivityRounds(t *testing.T) {
	state, plan := returnServices(t)
	read := func() (migration.ServicePIDs104, error) { return state, nil }
	guard := func() error { return nil }
	for _, tc := range []struct{ name, order, failure string }{
		{"first", "RL", ""},
		{"router", strings.Repeat("R", 24), "router"},
		{"lan", strings.Repeat("RL", 24), "lan"},
		{"alternating", strings.Repeat("RLR", 12), "router"},
		{"last", strings.Repeat("R", 24) + "L", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var order string
			round := 0
			router := func(context.Context) error {
				order += "R"
				round++
				if tc.name == "router" || tc.name == "alternating" && round%2 == 0 || tc.name == "last" && round < 24 {
					return errManualProbeMiss
				}
				return nil
			}
			lan := func(context.Context) error {
				order += "L"
				if tc.name == "lan" || tc.name == "alternating" {
					return errManualProbeMiss
				}
				return nil
			}
			confirm := func(ctx context.Context) error {
				return checkRestoredPaths(ctx, plan, guard, read, router, lan, time.Millisecond)
			}
			result := finishManualTrial(manualTrialResult{BeforeVerified: true}, diagnosticPaths(t, true, "lan"),
				func(context.Context) error { return errManualAwaitingProbes }, confirm)
			got := diagnosticOutput(t, false, result)
			if order != tc.order || got["before_verified"] != true || got["trial_verified"] != false || got["switch_failure"] != "active_lan" {
				t.Fatalf("order=%s switch=%v", order, got["switch_failure"])
			}
			if tc.failure == "" {
				if got["return_verified"] != true || got["return_failure"] != nil || got["error"] != "trial_connectivity_unverified" {
					t.Fatal("lost the original failure on recovery")
				}
			} else if got["return_verified"] != false || got["return_failure"] != tc.failure || got["error"] != "return_connectivity_unverified" {
				t.Fatal("lost a failure or combined results from different rounds")
			}
		})
	}
}

func TestReturnServiceIdentity(t *testing.T) {
	state, plan := returnServices(t)
	for _, tc := range []struct {
		name   string
		change func(*migration.ServicePIDs104)
	}{
		{"Nikki", func(s *migration.ServicePIDs104) { s.Nikki++ }},
		{"supervisor", func(s *migration.ServicePIDs104) { s.NikkiSupervisor = 55 }},
		{"WellBoard", func(s *migration.ServicePIDs104) { s.WellBoard++ }},
		{"policy", func(s *migration.ServicePIDs104) { s.NikkiPolicy = strings.Repeat("b", 64) }},
		{"LAN", func(s *migration.ServicePIDs104) { s.NikkiLAN = "br-other" }},
		{"read", nil},
	} {
		for _, at := range []int{2, 3, 4} {
			t.Run(fmt.Sprintf("%s/read-%d", tc.name, at), func(t *testing.T) {
				reads, attempts := 0, 0
				read := func() (migration.ServicePIDs104, error) {
					reads++
					current := state
					if reads >= at {
						if tc.change == nil {
							return current, errSetupConflict
						}
						tc.change(&current)
					}
					return current, nil
				}
				router := func(context.Context) error {
					attempts++
					if attempts == 1 {
						return errManualProbeMiss
					}
					return nil
				}
				err := checkRestoredPaths(context.Background(), plan, func() error { return nil }, read, router,
					func(context.Context) error { return nil }, time.Millisecond)
				if err != errSetupConflict || reads != at || attempts != at/2 {
					t.Fatalf("continued after service change: reads=%d attempts=%d err=%v", reads, attempts, err)
				}
			})
		}
	}
}

func TestReturnGuardStopsRetry(t *testing.T) {
	state, plan := returnServices(t)
	read := func() (migration.ServicePIDs104, error) { return state, nil }
	for _, n := range []int{1, 2, 3, 4, 5, 6, 7} {
		t.Run(fmt.Sprintf("guard-%d", n), func(t *testing.T) {
			checks := 0
			var order string
			guard := func() error {
				checks++
				if checks == n {
					return atSwitchStep("router", errManualProbeMiss)
				}
				return nil
			}
			router := func(context.Context) error {
				order += "R"
				if order == "R" {
					return errManualProbeMiss
				}
				return nil
			}
			lan := func(context.Context) error { order += "L"; return nil }
			err := checkRestoredPaths(context.Background(), plan, guard, read, router, lan, time.Millisecond)
			if err == nil || order != []string{"", "", "R", "R", "R", "RR", "RRL"}[n-1] {
				t.Fatalf("guard %d: order=%q error=%v", n, order, err)
			}
		})
	}
}

func TestReturnOnlyRetriesCompletedMiss(t *testing.T) {
	state, plan := returnServices(t)
	read := func() (migration.ServicePIDs104, error) { return state, nil }
	guard := func() error { return nil }
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"peer", errManualInternet}, {"guard", errSetupConflict},
		{"mixed", errors.Join(errManualProbeMiss, errSetupConflict)},
		{"wrapped", fmt.Errorf("wrapper: %w", errManualProbeMiss)},
		{"deadline", context.DeadlineExceeded}, {"same text", errors.New(errManualProbeMiss.Error())},
	} {
		t.Run(tc.name, func(t *testing.T) {
			attempts := 0
			lan := func(context.Context) error { attempts++; return tc.err }
			err := checkRestoredPaths(context.Background(), plan, guard, read,
				func(context.Context) error { return nil }, lan, time.Millisecond)
			if attempts != 1 || failureSite(err) != "lan" {
				t.Fatalf("unexpected attempts=%d err=%v", attempts, err)
			}
		})
	}
	for _, phase := range []string{"before", "active"} {
		t.Run(phase, func(t *testing.T) {
			var order string
			router := func(context.Context) error { order += "R"; return nil }
			lan := func(context.Context) error { order += "L"; return errManualProbeMiss }
			var err error
			if phase == "before" {
				err = checkManualPaths(context.Background(), plan, guard, read, router, lan)
			} else {
				err = checkTrialActivePaths(context.Background(), func(context.Context) (string, error) { return "same", nil }, router, lan)
			}
			if order != "RL" || switchFailure(phase == "active", err) != phase+"_lan" {
				t.Fatalf("%s: order=%s err=%v", phase, order, err)
			}
		})
	}
}

func TestReturnBudget(t *testing.T) {
	state, plan := returnServices(t)
	read := func() (migration.ServicePIDs104, error) { return state, nil }
	for _, name := range []string{"reserve", "long delay", "cancel on miss", "cancel in pause", "cancel on success"} {
		t.Run(name, func(t *testing.T) {
			budget, delay := 3*time.Minute, time.Millisecond
			switch name {
			case "reserve":
				budget = 30 * time.Second
			case "long delay":
				delay = 2 * time.Minute
			case "cancel in pause":
				delay = time.Second
			}
			ctx, cancel := context.WithTimeout(context.Background(), budget)
			defer cancel()
			attempts := 0
			router := func(context.Context) error {
				attempts++
				switch name {
				case "cancel on miss":
					cancel()
				case "cancel in pause":
					time.AfterFunc(5*time.Millisecond, cancel)
				case "cancel on success":
					return nil
				}
				return errManualProbeMiss
			}
			lan := func(context.Context) error { cancel(); return nil }
			err := checkRestoredPaths(ctx, plan, func() error { return nil }, read, router, lan, delay)
			if err == nil || attempts != 1 || strings.HasPrefix(name, "cancel") && ctx.Err() == nil {
				t.Fatalf("attempts=%d err=%v", attempts, err)
			}
		})
	}
}

func TestReturnPeerAddress(t *testing.T) {
	p := manualPeer{clientIndex: 2, gateway: netip.MustParsePrefix("192.168.1.1/24")}
	const address = `{"family":"inet","local":"192.168.1.22","prefixlen":24,"scope":"global"}`
	const link = `{"ifindex":2,"ifname":"wbclient","flags":["UP","LOWER_UP"],"addr_info":[` + address + `]}`
	const raw = `[` + link + `]`
	original, err := p.returnPeer([]byte(raw))
	if err != nil || original.client != netip.MustParsePrefix("192.168.1.22/24") || original.manualPeer != p {
		t.Fatal("valid peer rejected")
	}
	next, err := p.returnPeer([]byte(strings.Replace(raw, ".22", ".23", 1)))
	if err != nil || next == original {
		t.Fatal("peer address change hidden")
	}
	for _, bad := range []string{"", "[]", "{}", raw + raw, `[` + link + `,` + link + `]`,
		strings.Replace(raw, address, "", 1), strings.Replace(raw, address, address+","+address, 1),
		strings.Replace(raw, `"ifindex":2`, `"ifindex":3`, 1), strings.Replace(raw, "wbclient", "other", 1),
		strings.Replace(raw, "LOWER_UP", "DOWN", 1), strings.Replace(raw, `"UP"`, `"DOWN"`, 1),
		strings.Replace(raw, "global", "link", 1), strings.Replace(raw, "inet", "inet6", 1),
		strings.Replace(raw, "24", "23", 1), strings.Replace(raw, ".1.22", ".2.22", 1),
		strings.Replace(raw, ".22", ".0", 1), strings.Replace(raw, ".22", ".255", 1), strings.Replace(raw, ".22", ".1", 1)} {
		if _, err := p.returnPeer([]byte(bad)); err == nil {
			t.Fatal("invalid peer accepted")
		}
	}
}

func TestReturnPeerProtocol(t *testing.T) {
	miss := exec.Command("sh", "-c", "exit 42").Run()
	other := exec.Command("sh", "-c", "exit 1").Run()
	for _, tc := range []struct {
		err         error
		out, stderr string
		want        error
	}{
		{nil, manualPeerResult, "", nil}, {miss, manualPeerMiss, "", errManualProbeMiss},
		{nil, "", "", errManualInternet}, {nil, manualPeerMiss, "", errManualInternet},
		{miss, "", "", errManualInternet}, {miss, manualPeerResult, "", errManualInternet},
		{other, manualPeerMiss, "", errManualInternet}, {other, manualPeerResult, "", errManualInternet},
		{miss, manualPeerMiss + manualPeerResult, "", errManualInternet},
		{nil, manualPeerResult + manualPeerMiss, "", errManualInternet},
		{miss, manualPeerMiss, "error", errManualInternet}, {nil, manualPeerResult, "error", errManualInternet},
		{fmt.Errorf("exec: %w", miss), manualPeerMiss, "", errManualInternet},
	} {
		if got := manualPeerOutcome(tc.err, []byte(tc.out), []byte(tc.stderr)); got != tc.want {
			t.Fatalf("exit=%v out=%q stderr=%q: got %v", tc.err, tc.out, tc.stderr, got)
		}
	}
	for _, tc := range []struct {
		err  error
		rc   int
		text string
	}{
		{nil, 0, manualPeerResult}, {errManualProbeMiss, 42, manualPeerMiss},
		{errManualInternet, 1, ""}, {errors.Join(errManualProbeMiss, errSetupConflict), 1, ""},
	} {
		var out bytes.Buffer
		if rc := manualPeerExit(tc.err, &out); rc != tc.rc || out.String() != tc.text || manualPeerExit(tc.err, nil) != 1 {
			t.Fatal("ambiguous worker response")
		}
	}
}

func TestReturnHTTPSMiss(t *testing.T) {
	for _, tc := range []struct {
		successes int
		want      error
	}{{0, errManualProbeMiss}, {1, errManualProbeMiss}, {2, nil}} {
		err := probeManualInternet(context.Background(), func(_ context.Context, address string) error {
			if tc.successes > 0 && address == manualApple || tc.successes > 1 && address == manualCloudflare {
				return nil
			}
			return errManualInternet
		})
		if err != tc.want || err != nil && !errors.Is(err, errManualInternet) {
			t.Fatalf("%d successes: unexpected classification", tc.successes)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	err := probeManualInternet(ctx, func(context.Context, string) error { cancel(); return errManualInternet })
	if err != errManualInternet || manualLANInternet(nil, netip.MustParseAddr("192.168.1.1")) != errManualInternet {
		t.Fatal("cancellation or invalid context retried")
	}
}
