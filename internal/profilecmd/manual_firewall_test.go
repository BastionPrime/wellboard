package profilecmd

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

const (
	manualFWEnabled = "/etc/init.d/firewall enabled"
	manualFWTables  = "/usr/sbin/nft list tables"
	manualFWTable   = "/usr/sbin/nft -j list table inet fw4"
	manualFWChanges = "/sbin/uci -q changes"
	manualFWCheck   = "/sbin/fw4 check"
	manualFWReload  = "/etc/init.d/firewall reload"
)

func manualFWFixture(rules ...[2]string) string {
	var entries []string
	for _, hook := range []string{"input", "forward", "output"} {
		entries = append(entries, fmt.Sprintf(`{"chain":{"family":"inet","table":"fw4","name":%q,"type":"filter","hook":%q,"prio":0,"policy":"drop"}}`, hook, hook))
	}
	for _, r := range rules {
		mark, second := 65536, `{"left":{"socket":{"key":"transparent"}},"op":"==","right":1}`
		if r[1] == "wellboard:redirect" {
			mark, second = 196608, `{"left":{"ct":{"key":"status"}},"op":"in","right":"dnat"}`
		}
		entries = append(entries, fmt.Sprintf(`{"rule":{"family":"inet","table":"fw4","chain":%q,"comment":%q,"expr":[{"match":{"left":{"&":[{"meta":{"key":"mark"}},983040]},"op":"==","right":%d}},{"match":%s},{"counter":{"packets":42,"bytes":3000}},{"accept":null}]}}`, r[0], r[1], mark, second))
	}
	return `{"nftables":[` + strings.Join(entries, ",") + `]}`
}

func TestManualFirewallReady(t *testing.T) {
	tp := [2]string{"input", "wellboard:tproxy"}
	rd := [2]string{"input", "wellboard:redirect"}
	for _, tc := range []struct {
		name, json  string
		missing, ok bool
	}{
		{name: "clean", json: manualFWFixture(), ok: true},
		{name: "legacy pair in input", json: manualFWFixture(tp, rd), ok: true},
		{name: "missing fw4", missing: true},
		{name: "single tproxy", json: manualFWFixture(tp)},
		{name: "single redirect", json: manualFWFixture(rd)},
		{name: "wrong chain", json: manualFWFixture(tp, [2]string{"forward", rd[1]})},
		{name: "duplicate tproxy", json: manualFWFixture(tp, rd, tp)},
		{name: "duplicate redirect", json: manualFWFixture(tp, rd, rd)},
		{name: "wrong verdict", json: strings.Replace(manualFWFixture(tp, rd), "accept", "drop", 1)},
		{name: "different mark", json: strings.Replace(manualFWFixture(tp, rd), "65536", "65537", 1)},
		{name: "other match", json: strings.Replace(manualFWFixture(tp, rd), "dnat", "snat", 1)},
		{name: "missing counter", json: strings.Replace(manualFWFixture(tp, rd), "counter", "other", 1)},
		{name: "broken JSON", json: `{"nftables":[`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := []string{manualFWEnabled, manualFWTables, manualFWTable}
			if tc.missing {
				want = want[:2]
			}
			n := 0
			err := manualFirewallReady(func(path string, args ...string) ([]byte, error) {
				call := path + " " + strings.Join(args, " ")
				if n >= len(want) || call != want[n] {
					t.Fatalf("unexpected command: %s", call)
				}
				n++
				switch call {
				case manualFWTables:
					if tc.missing {
						return []byte("table inet other\n"), nil
					}
					return []byte("table inet fw4\n"), nil
				case manualFWTable:
					return []byte(tc.json), nil
				}
				return nil, nil
			})
			if (err == nil) != tc.ok || n != len(want) {
				t.Fatalf("ready returned %v after %d commands; want success=%t and %d reads", err, n, tc.ok, len(want))
			}
		})
	}
}

func TestRestoreManualFirewall(t *testing.T) {
	clean := manualFWFixture()
	legacy := manualFWFixture([2]string{"input", "wellboard:tproxy"}, [2]string{"input", "wellboard:redirect"})
	reads := []string{manualFWEnabled, manualFWTables, manualFWTable}
	for _, tc := range []struct {
		name                   string
		clean, stillLegacy, ok bool
		failGuard              string
		failAt                 int
	}{
		{name: "clean needs no reload", clean: true, ok: true},
		{name: "reload and verify", ok: true},
		{name: "reload leaves legacy rules", stillLegacy: true},
		{name: "include present initially", failGuard: "absent", failAt: 1},
		{name: "services not stopped initially", failGuard: "check", failAt: 1},
		{name: "include reappears before reload", failGuard: "absent", failAt: 2},
		{name: "locks or services change before reload", failGuard: "check", failAt: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls, events []string
			guards := map[string]int{}
			reloaded, guardFailed := false, false
			guard := func(name string) func() error {
				return func() error {
					events = append(events, name)
					guards[name]++
					if name == tc.failGuard && guards[name] == tc.failAt {
						guardFailed = true
						return errSetupConflict
					}
					return nil
				}
			}
			run := func(path string, args ...string) ([]byte, error) {
				call := path + " " + strings.Join(args, " ")
				calls = append(calls, call)
				switch call {
				case manualFWEnabled, manualFWCheck:
				case manualFWChanges:
					if guardFailed || guards["absent"] == 0 || guards["check"] == 0 {
						t.Fatal("repair preflight ran without initial guards")
					}
				case manualFWTables:
					return []byte("table inet fw4\n"), nil
				case manualFWTable:
					if tc.clean || (reloaded && !tc.stillLegacy) {
						return []byte(clean), nil
					}
					return []byte(legacy), nil
				case manualFWReload:
					if reloaded || tc.clean || tc.failGuard != "" || guardFailed || guards["absent"] < 2 || guards["check"] < 2 {
						t.Fatal("unexpected or unguarded reload")
					}
					n := len(events)
					if n < 3 || events[n-3] != manualFWCheck ||
						!((events[n-2] == "absent" && events[n-1] == "check") || (events[n-2] == "check" && events[n-1] == "absent")) {
						t.Fatal("both guards must run immediately before reload")
					}
					reloaded = true
				default:
					t.Fatalf("unexpected firewall command: %s", call)
				}
				events = append(events, call)
				return nil, nil
			}
			err := restoreManualFirewall(run, guard("absent"), guard("check"))
			if (err == nil) != tc.ok {
				t.Fatalf("restore returned %v; want success=%t", err, tc.ok)
			}
			want := slices.Clone(reads)
			switch tc.failAt {
			case 1:
				if !guardFailed || len(calls) > len(reads) || !slices.Equal(calls, reads[:len(calls)]) {
					t.Fatal("initial guard failure did not prevent repair")
				}
				return
			case 2:
				if !guardFailed {
					t.Fatal("missing second guard check")
				}
				want = append(want, manualFWChanges, manualFWCheck)
			default:
				if guards["absent"] == 0 || guards["check"] == 0 {
					t.Fatal("missing initial guards")
				}
				if !tc.clean {
					want = append(want, manualFWChanges, manualFWCheck, manualFWReload)
					want = append(want, reads...)
				}
			}
			if !slices.Equal(calls, want) {
				t.Fatalf("unexpected firewall command sequence: %v", calls)
			}
		})
	}
}
