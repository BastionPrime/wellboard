package profilecmd

import (
	"strings"
	"testing"
)

func TestManualKeepRPC(t *testing.T) {
	const active = `{"manager_running":true,"core_running":true,"configured":true,"off_verified":false,"enabled":true}`
	if !activeManualRPC([]byte(active)) {
		t.Fatal("valid active setup rejected")
	}
	for _, bad := range []string{"", `{}`, strings.Replace(active, `"off_verified":false`, `"wrong":false`, 1), strings.Replace(active, `false`, `true`, 1), strings.Replace(active, `true`, `false`, 1), strings.Replace(active, `true`, `null`, 1), strings.Replace(active, `true`, `true,"enabled":true`, 1), active + active} {
		if activeManualRPC([]byte(bad)) {
			t.Fatal("malformed status accepted")
		}
	}
	for _, reload := range []bool{false, true} {
		for _, fail := range []string{"", "before", "reload", "wait_for", "call", "late"} {
			if !reload && fail == "reload" {
				continue
			}
			calls := []string{}
			checks := 0
			check := func() error {
				checks++
				if fail == "before" || fail == "late" && len(calls) > 0 && calls[len(calls)-1] == "call" {
					return errSetupConflict
				}
				return nil
			}
			err := checkManualRPC(reload, check, func(path string, args ...string) ([]byte, error) {
				op := args[0]
				if path == "/bin/ubus" {
					op = args[2]
				} else if path != "/etc/init.d/rpcd" {
					t.Fatal(path)
				}
				calls = append(calls, op)
				if fail == op {
					return nil, errSetupConflict
				}
				if op == "call" {
					return []byte(active), nil
				}
				return nil, nil
			})
			if (err == nil) != (fail == "") || (fail == "before" && len(calls) > 0) || checks == 0 {
				t.Fatal(fail, calls, err)
			}
			if fail == "" {
				want := "wait_for,call"
				if reload {
					want = "reload," + want
				}
				if strings.Join(calls, ",") != want {
					t.Fatal(calls)
				}
			}
		}
	}
	for _, v := range []string{"", "session\n", "service\n", "service\nsession\nwellboard\n", "service\nwellboard.setup\nsession\n"} {
		if restoredManualRPC([]byte(v)) {
			t.Fatal("stale rpcd accepted")
		}
	}
	if !restoredManualRPC([]byte("service\nsession\nnetwork\n")) {
		t.Fatal("restored rpcd rejected")
	}
}
