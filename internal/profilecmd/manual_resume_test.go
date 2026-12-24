package profilecmd

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/migration"
)

func TestResumeManualServices(t *testing.T) {
	type plan = migration.ManualServicePlan
	type state = migration.ServicePIDs104
	policy := strings.Repeat("a", 64)
	neither := plan{Recorded: true}
	nikki := plan{Recorded: true, Nikki: true, NikkiPolicy: policy, NikkiLAN: "br-lan,eth0.2"}
	wb := plan{Recorded: true, WellBoard: true}
	both := nikki
	both.WellBoard = true
	nk := state{Nikki: 43, NikkiSupervisor: 42, NikkiPolicy: policy, NikkiLAN: nikki.NikkiLAN}
	full := nk
	full.WellBoard = 44
	wrongLAN := nk
	wrongLAN.NikkiLAN = "br-other"
	wrongPolicy := nk
	wrongPolicy.NikkiPolicy = strings.Repeat("b", 64)
	noSupervisor := nk
	noSupervisor.NikkiSupervisor = 0
	badPID := nk
	badPID.Nikki = 1
	sentinel := errors.New("synthetic guard refusal")
	for _, tc := range []struct {
		name   string
		want   plan
		before state
		starts []string
		reject bool
	}{
		{name: "neither", want: neither},
		{name: "Nikki only", want: nikki, starts: []string{"nikki"}},
		{name: "WellBoard only", want: wb, starts: []string{"wellboard"}},
		{name: "both", want: both, starts: []string{"nikki", "wellboard"}},
		{name: "Nikki already running", want: both, before: nk, starts: []string{"wellboard"}},
		{name: "WellBoard already running", want: both, before: state{WellBoard: 44}, starts: []string{"nikki"}},
		{name: "both already running", want: both, before: full},
		{name: "different LAN", want: both, before: wrongLAN, reject: true},
		{name: "different policy", want: both, before: wrongPolicy, reject: true},
		{name: "missing supervisor", want: both, before: noSupervisor, reject: true},
		{name: "invalid Nikki PID", want: both, before: badPID, reject: true},
		{name: "supervisor missing after start", want: both, starts: []string{"nikki"}, reject: true},
		{name: "guard refuses before launch", want: both, reject: true},
		{name: "guard refuses after first launch", want: both, starts: []string{"nikki"}, reject: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current := tc.before
			var started []string
			refused := false
			a := serviceActions104{
				read:  func() (state, error) { return current, nil },
				off:   func() error { return nil },
				pause: func() {},
				start: func(name string) error {
					started = append(started, name)
					switch name {
					case "nikki":
						current.Nikki, current.NikkiSupervisor = nk.Nikki, nk.NikkiSupervisor
						current.NikkiPolicy, current.NikkiLAN = nk.NikkiPolicy, nk.NikkiLAN
						if tc.name == "supervisor missing after start" {
							current.NikkiSupervisor = 0
						}
					case "wellboard":
						current.WellBoard = 44
					default:
						t.Fatal("unexpected service")
					}
					return nil
				},
			}
			guard := func() error {
				if tc.name == "guard refuses before launch" || tc.name == "guard refuses after first launch" && len(started) > 0 {
					refused = true
					return sentinel
				}
				return nil
			}
			err := resumeManualServices(a, tc.want, guard)
			if (err != nil) != tc.reject || !slices.Equal(started, tc.starts) {
				t.Fatalf("unexpected result: rejected=%t, launches=%v", err != nil, started)
			}
			if strings.HasPrefix(tc.name, "guard refuses") && !refused {
				t.Fatal("guard was not checked")
			}
			if !tc.reject {
				if err := resumeManualServices(a, tc.want, guard); err != nil || !slices.Equal(started, tc.starts) {
					t.Fatal("retry failed or started an already running service")
				}
			}
		})
	}
}

func TestResumeManualServicesValidatesLAN(t *testing.T) {
	for i, lan := range []string{"", "lo", "br-lan,br-lan", "br-lan,", "br-lan, eth0", "-lan", "lan/eth0", strings.Repeat("a", 16)} {
		want := migration.ManualServicePlan{Recorded: true, Nikki: true, NikkiPolicy: strings.Repeat("a", 64), NikkiLAN: lan}
		a := serviceActions104{
			read: func() (migration.ServicePIDs104, error) { return migration.ServicePIDs104{}, nil },
			off:  func() error { return nil }, pause: func() {},
			start: func(string) error {
				t.Fatalf("invalid LAN fixture %d reached service launch", i)
				return errSetupConflict
			},
		}
		if resumeManualServices(a, want, func() error { return nil }) == nil {
			t.Fatalf("accepted invalid LAN fixture %d", i)
		}
	}
}

func TestObserveManualServices(t *testing.T) {
	type state = migration.ServicePIDs104
	initial := state{WellBoard: 31, Nikki: 41, NikkiSupervisor: 40, NikkiPolicy: strings.Repeat("d", 64), NikkiLAN: "br-lan"}
	want, e := initial.ManualPlan()
	if e != nil {
		t.Fatal(e)
	}
	for _, scenario := range []string{"stable", "unexpected stop", "replaced supervisor", "changed LAN", "changed policy", "lost lock", "pid change", "read failed"} {
		t.Run(scenario, func(t *testing.T) {
			current := initial
			reads := 0
			paused := false
			read := func() (state, error) {
				reads++
				if scenario == "read failed" && paused {
					return state{}, errSetupConflict
				}
				return current, nil
			}
			guard := func() error {
				if scenario == "lost lock" && paused {
					return errSetupConflict
				}
				return nil
			}
			pause := func() {
				paused = true
				switch scenario {
				case "unexpected stop":
					current.WellBoard = 0
				case "replaced supervisor":
					current.NikkiSupervisor++
				case "changed LAN":
					current.NikkiLAN = "br-other"
				case "changed policy":
					current.NikkiPolicy = strings.Repeat("c", 64)
				case "pid change":
					current.WellBoard++
				}
			}
			err := observeManualServices(want, guard, read, pause)
			if (err == nil) != (scenario == "stable") || !paused || (reads != 2 && scenario != "lost lock") {
				t.Fatal("wrong observation outcome", err, reads)
			}
		})
	}
}
