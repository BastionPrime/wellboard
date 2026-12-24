package profilecmd

import (
	"fmt"
	"strings"
	"testing"
)

func TestFirewall104(t *testing.T) {
	var entries []string
	for _, hook := range []string{"input", "forward", "output"} {
		entries = append(entries, fmt.Sprintf(`{"chain":{"family":"inet","table":"fw4","name":"%[1]s","type":"filter","hook":"%[1]s","prio":0,"policy":"drop"}}`, hook))
	}
	full := `{"nftables":[` + strings.Join(entries, ",") + `]}`
	for _, tc := range []struct {
		name       string
		repair, ok bool
		reload     int
	}{
		{"healthy", true, true, 0}, {"preflight", false, false, 0}, {"missing", true, true, 1},
		{"stale", true, true, 1}, {"stale-preflight", false, false, 0}, {"disabled", true, false, 0},
		{"pending", true, false, 0}, {"check-failed", true, false, 0}, {"reload-failed", true, false, 1},
		{"still-missing", true, false, 1}, {"incomplete", true, false, 0}, {"wrong-hook", true, false, 0},
		{"duplicate", true, false, 0}, {"corrupt", true, false, 0}, {"read-failed", true, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reload := 0
			run := func(path string, args ...string) ([]byte, error) {
				switch path + " " + strings.Join(args, " ") {
				case "/etc/init.d/firewall enabled":
					if tc.name == "disabled" {
						return nil, errSetupConflict
					}
				case "/usr/sbin/nft list tables":
					if tc.name == "read-failed" {
						return nil, errSetupConflict
					}
					if (reload == 0 && (tc.name == "missing" || tc.name == "preflight" || tc.name == "pending" || tc.name == "check-failed" || tc.name == "reload-failed")) || tc.name == "still-missing" {
						return []byte("table inet other\n"), nil
					}
					return []byte("table inet fw4\n"), nil
				case "/usr/sbin/nft -j list table inet fw4":
					result := full
					switch tc.name {
					case "incomplete":
						result = strings.Replace(full, entries[1]+",", "", 1)
					case "wrong-hook":
						result = strings.Replace(full, `"hook":"input"`, `"hook":"output"`, 1)
					case "duplicate":
						result = strings.Replace(full, entries[0], entries[0]+","+entries[0], 1)
					case "corrupt":
						result = "not JSON"
					case "stale", "stale-preflight":
						if reload == 0 {
							result = strings.TrimSuffix(full, "]}") + `,{"rule":{"family":"inet","table":"fw4","chain":"input","comment":"wellboard:tproxy"}}]}`
						}
					}
					return []byte(result), nil
				case "/sbin/uci -q changes":
					if tc.name == "pending" {
						return []byte("pending"), nil
					}
				case "/sbin/fw4 check":
					if tc.name == "check-failed" {
						return nil, errSetupConflict
					}
				case "/etc/init.d/firewall reload":
					reload++
					if tc.name == "reload-failed" {
						return nil, errSetupConflict
					}
				default:
					t.Fatal(path, args)
				}
				return nil, nil
			}
			err := checkFirewall104(run, tc.repair)
			if (err == nil) != tc.ok || reload != tc.reload {
				t.Fatal(err, reload)
			}
		})
	}
}

func TestManualFirewallIdle(t *testing.T) {
	var entries []string
	for _, hook := range []string{"input", "forward", "output"} {
		entries = append(entries, fmt.Sprintf(`{"chain":{"family":"inet","table":"fw4","name":%q,"type":"filter","hook":%q,"prio":0,"policy":"drop"}}`, hook, hook))
	}
	base := `{"nftables":[` + strings.Join(entries, ",")
	withComment := func(chain, comment string) string {
		return base + fmt.Sprintf(`,{"rule":{"family":"inet","table":"fw4","chain":%q,"comment":%q}}]}`, chain, comment)
	}
	type scenario struct {
		name, json    string
		failAt, reads int
		ok            bool
	}
	cases := []scenario{
		{name: "three hooks", json: base + `]}`, reads: 3, ok: true},
		{name: "unrelated comment", json: withComment("input", "other:tproxy"), reads: 3, ok: true},
		{name: "missing hook", json: `{"nftables":[` + strings.Join(entries[:2], ",") + `]}`, reads: 3},
		{name: "malformed JSON", json: `{"nftables":[`, reads: 3},
		{name: "missing fw4", reads: 2},
		{name: "list tables fails", failAt: 2, reads: 2},
		{name: "read fw4 fails", failAt: 3, reads: 3},
	}
	for _, chain := range []string{"input", "forward", "output", "synthetic_custom"} {
		for _, comment := range []string{"wellboard:tproxy", "wellboard:redirect"} {
			cases = append(cases, scenario{name: chain + "/" + comment, json: withComment(chain, comment), reads: 3})
		}
	}
	commands := []string{"/etc/init.d/firewall enabled", "/usr/sbin/nft list tables", "/usr/sbin/nft -j list table inet fw4"}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reads := 0
			run := func(path string, args ...string) ([]byte, error) {
				call := path + " " + strings.Join(args, " ")
				if reads >= tc.reads || call != commands[reads] {
					t.Fatalf("unexpected firewall command: %s", call)
				}
				reads++
				if reads == tc.failAt {
					return nil, errSetupConflict
				}
				switch reads {
				case 2:
					if tc.name == "missing fw4" {
						return []byte("table inet other\n"), nil
					}
					return []byte("table inet fw4\n"), nil
				case 3:
					return []byte(tc.json), nil
				default:
					return nil, nil
				}
			}
			err := manualFirewallIdle(run)
			if (err == nil) != tc.ok || reads != tc.reads {
				t.Fatalf("manual firewall check: err=%v, read %d commands, want success=%t and %d reads", err, reads, tc.ok, tc.reads)
			}
		})
	}
}
