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
