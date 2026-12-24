package profilecmd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/migration"
)

func TestManualResumeLAN(t *testing.T) {
	type plan = migration.ManualServicePlan
	policy := strings.Repeat("a", 64)
	lanPlan := plan{Recorded: true, Nikki: true, NikkiPolicy: policy, NikkiLAN: "br-lan"}
	lan := setupInterface{Name: "lan", Device: "br-lan", Up: true}
	dump := func(links ...setupInterface) []byte {
		t.Helper()
		raw, err := json.Marshal(struct {
			Interfaces []setupInterface `json:"interface"`
		}{Interfaces: links})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	for _, tc := range []struct {
		name string
		want plan
		raw  []byte
		ok   bool
	}{
		{"Nikki was off", plan{Recorded: true, WellBoard: true}, nil, true},
		{"core only", plan{Recorded: true, Nikki: true, NikkiPolicy: "core-only"}, nil, true},
		{"router only", plan{Recorded: true, Nikki: true, NikkiPolicy: policy, NikkiLAN: "router-only:"}, nil, true},
		{"unrecorded plan", plan{}, nil, false},
		{"Nikki off with LAN", plan{Recorded: true, NikkiLAN: "br-lan"}, nil, false},
		{"core only with LAN", plan{Recorded: true, Nikki: true, NikkiPolicy: "core-only", NikkiLAN: "br-lan"}, nil, false},
		{"router only with invalid policy", plan{Recorded: true, Nikki: true, NikkiPolicy: "bad", NikkiLAN: "router-only:"}, nil, false},
		{"matching LAN without WAN", lanPlan, dump(lan), true},
		{"other unique logical names", lanPlan, dump(lan, setupInterface{Name: "guest", Device: "br-guest", Up: true}, setupInterface{Name: "wanb6", Device: "eth1"}), true},
		{"missing LAN", lanPlan, dump(setupInterface{Name: "guest", Device: lan.Device, Up: true}), false},
		{"LAN down", lanPlan, dump(setupInterface{Name: "lan", Device: lan.Device}), false},
		{"different LAN device", lanPlan, dump(setupInterface{Name: "lan", Device: "eth0.2", Up: true}), false},
		{"missing LAN device", lanPlan, dump(setupInterface{Name: "lan", Up: true}), false},
		{"empty dump", lanPlan, nil, false},
		{"malformed dump", lanPlan, []byte(`{"interface":[`), false},
		{"duplicate LAN name", lanPlan, dump(lan, lan), false},
		{"duplicate unrelated name", lanPlan, dump(lan, setupInterface{Name: "guest", Device: "eth2"}, setupInterface{Name: "guest", Device: "eth3"}), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := manualResumeLAN(tc.want, tc.raw); (err == nil) != tc.ok {
				t.Fatalf("manualResumeLAN success=%t, want %t", err == nil, tc.ok)
			}
		})
	}
	for _, name := range []string{"wan", "wan6", "wanb", "wanb6", "uplink_custom"} {
		t.Run("LAN also assigned to down "+name, func(t *testing.T) {
			if manualResumeLAN(lanPlan, dump(lan, setupInterface{Name: name, Device: lan.Device})) == nil {
				t.Fatal("accepted a shared LAN/WAN device")
			}
		})
	}
	for _, name := range []string{"lo", "bad/device", "br-lan,eth0.2"} {
		t.Run("invalid single LAN device "+name, func(t *testing.T) {
			want := lanPlan
			want.NikkiLAN = name
			if manualResumeLAN(want, dump(setupInterface{Name: "lan", Device: name, Up: true})) == nil {
				t.Fatal("accepted an invalid or multiple LAN devices")
			}
		})
	}
}
