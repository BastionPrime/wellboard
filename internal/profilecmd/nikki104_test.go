package profilecmd

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/migration"
)

func policyRunner104(t *testing.T, mode string, nft firewallRun104) firewallRun104 {
	t.Helper()
	return func(path string, args ...string) ([]byte, error) {
		if path == "/usr/sbin/nft" {
			return nft(path, args...)
		}
		switch strings.Join(args, " ") {
		case "-q changes nikki":
			if mode == "pending" {
				return []byte("change"), nil
			}
			return nil, nil
		case "-q get nikki.config.core_only":
			if mode == "core-only" {
				return []byte("1"), nil
			}
			return []byte("0"), nil
		case "-q get nikki.proxy.enabled", "-q get nikki.proxy.lan_proxy":
			return []byte("1"), nil
		case "-q get nikki.proxy.router_proxy":
			return []byte("0"), nil
		default:
			t.Fatalf("unexpected query %s %v", path, args)
			return nil, errSetupConflict
		}
	}
}

func TestNikkiPolicy104(t *testing.T) {
	const table = `{"nftables":[{"chain":{"family":"inet","table":"nikki","name":"dstnat","type":"nat","hook":"prerouting","prio":-99}},{"chain":{"family":"inet","table":"nikki","name":"mangle_prerouting_lan","type":"filter","hook":"prerouting","prio":-150}},{"rule":{"family":"inet","table":"nikki","chain":"dstnat","handle":5,"expr":[{"match":{"op":"==","left":{"meta":{"key":"iifname"}},"right":"@lan_inbound_device"}},{"jump":{"target":"lan_redirect"}}]}},{"rule":{"family":"inet","table":"nikki","chain":"lan_redirect","expr":[{"redirect":{"port":7892}}]}}]}`
	const devices = `{"nftables":[{"set":{"family":"inet","table":"nikki","name":"lan_inbound_device","type":"ifname","elem":["br-lan"]}}]}`
	get := func(mode string) (string, error) {
		return nikkiPolicy104(policyRunner104(t, mode, func(path string, args ...string) ([]byte, error) {
			switch strings.Join(args, " ") {
			case "list tables":
				if mode == "missing" || mode == "core-only" {
					return []byte("table inet fw4\n"), nil
				}
				if mode == "overlap" {
					return []byte("table inet wellboard\ntable inet nikki\n"), nil
				}
				return []byte("table inet fw4\ntable inet nikki\n"), nil
			case "-s -t -nn -j list table inet nikki":
				raw := table
				switch mode {
				case "broken":
					raw = "{"
				case "wrong-hook":
					raw = strings.Replace(raw, "prerouting", "output", 1)
				case "wrong-prio":
					raw = strings.Replace(raw, "-99", "-101", 1)
				case "missing-match":
					raw = strings.Replace(raw, "@lan_inbound_device", "@foreign", 1)
				case "new-handle":
					raw = strings.Replace(raw, `"handle":5`, `"handle":123`, 1)
				case "different-rule":
					raw = strings.Replace(raw, "7892", "7893", 1)
				}
				return []byte(raw), nil
			case "-s -nn -j list set inet nikki lan_inbound_device":
				raw := devices
				switch mode {
				case "no-lan":
					raw = strings.Replace(raw, `"br-lan"`, "", 1)
				case "changed-lan":
					raw = strings.Replace(raw, "br-lan", "br-guest", 1)
				case "unsafe-lan":
					raw = strings.Replace(raw, "br-lan", "lo", 1)
				}
				return []byte(raw), nil
			}
			t.Fatalf("unexpected nft operation %v", args)
			return nil, errSetupConflict
		}))
	}
	want, err := get("original")
	if err != nil || len(want) != 64 {
		t.Fatal(err)
	}
	for _, mode := range []string{"pending", "missing", "overlap", "broken", "wrong-hook", "wrong-prio", "missing-match", "no-lan", "unsafe-lan"} {
		t.Run(mode, func(t *testing.T) {
			if _, err := get(mode); err == nil {
				t.Fatal("accepted invalid state")
			}
		})
	}
	for _, mode := range []string{"core-only", "new-handle", "different-rule", "changed-lan"} {
		t.Run(mode, func(t *testing.T) {
			policy, err := get(mode)
			if err != nil || (mode == "new-handle") != (policy == want) {
				t.Fatal("wrong fingerprint", err)
			}
			a := serviceActions104{
				plan: func() (migration.ServicePlan104, error) {
					return migration.ServicePlan104{Nikki: true, NikkiPolicy: want}, nil
				},
				read: func() (migration.ServicePIDs104, error) {
					return migration.ServicePIDs104{Nikki: 43, NikkiSupervisor: 42, NikkiPolicy: policy}, nil
				},
				start: func(string) error { t.Fatal("unexpected restart"); return nil }, pause: func() {},
			}
			if (a.resume() == nil) != (mode == "new-handle") {
				t.Fatal("incorrect readiness")
			}
		})
	}
}

func TestNikkiPolicyNetns104(t *testing.T) {
	if os.Getenv("WB_TEST_NIKKI_NETNS") != "1" {
		t.Skip("requires an isolated nft fixture")
	}
	run := policyRunner104(t, "lan", func(path string, args ...string) ([]byte, error) { return exec.Command(path, args...).Output() })
	got, err := nikkiPolicy104(run)
	if err != nil {
		t.Fatal(err)
	}
	t.Log("signature", got)
}
