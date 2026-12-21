package profilecmd

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/store"
)

func TestActiveProcesses104(t *testing.T) {
	const raw = `{"wellboard-core":{"instances":{"manager":{"running":true,"pid":42,"command":["/usr/bin/wellboard","serve"],"env":{"WB_BASELINE":"/etc/wellboard/baseline.json"}},"core":{"running":true,"pid":43,"command":["/usr/bin/wellboard-core","-d","/var/run/wellboard","-f","/var/run/wellboard/config.yaml"]}}}}`
	for _, tc := range []struct{ name, from, to, ready string }{
		{"ok", "", "", "42\n"}, {"stale", "", "", "41"}, {"duplicate", "\"pid\":43", "\"pid\":42,\"pid\":43", "42"}, {"same-pid", ":43", ":42", "42"}, {"missing", "\"manager\"", "\"old\"", "42"}, {"stopped", "true", "false", "42"}, {"bad-file", "config.yaml", "unrelated.yaml", "42"}, {"bad-command", "serve", "other", "42"}, {"wrong-exe", "", "", "42"}, {"extra", "\"manager\":", "\"extra\":{},\"manager\":", "42"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, err := activeProcesses104([]byte(strings.Replace(raw, tc.from, tc.to, 1)), tc.ready, func(pid int, path string) bool {
				return tc.name != "wrong-exe" && (pid == 42 && path == "/usr/bin/wellboard" || pid == 43 && path == "/usr/bin/wellboard-core")
			})
			if (err == nil) != (tc.name == "ok") || err == nil && (a.core != 43 || a.manager != 42) {
				t.Fatal(err)
			}
		})
	}
	if !sameProcess104(os.Getpid(), "/proc/self/exe") || sameProcess104(os.Getpid(), "/bin/sh") {
		t.Fatal("wrong executable match")
	}
}

func TestActiveNetwork104(t *testing.T) {
	const status = `{"profile_id":"home","revision":4,"drift":false,"guards_ready":true,"mesh_ready":false,"wan_up":["wan"],"conflicts":[]}`
	const plan = `{"contract":{"profile_id":"home","revision":4,"standalone":true,"fail_closed":true,"wan_binding_ids":[]},"meshFailClosedApproved":true,"lan":["br-lan"],"wan1":{"network":"wan"},"wan2":null}`
	for _, tc := range []struct{ name, from, to string }{
		{"ok", "", ""}, {"drift", "\"drift\":false", "\"drift\":true"}, {"missing-drift", "\"drift\":false,", ""}, {"wan-down", "[\"wan\"]", "[]"}, {"other-wan", "\"wan\"", "\"wanb\""}, {"conflict", "[]", "[\"rpdb\"]"}, {"guard", "\"guards_ready\":true", "\"guards_ready\":false"}, {"stale", ":4", ":3"}, {"other-id", "home", "wrong"}, {"pending", "", ""}, {"wrong-lan", "", ""}, {"other-revision", "", ""}, {"open", "", ""}, {"mesh-down", "", ""}, {"empty-journal", "", ""}, {"single-default", `["wan"]`, `[]`}, {"wrong-source", `["wan"]`, `[]`}, {"pin-missing", `["wan"]`, `[]`}, {"second-wan", `["wan"]`, `["wanb"]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := store.Journal{Result: "COMMITTED", History: []store.Snapshot{{ID: "home", Revision: 4}}}
			p := plan
			switch tc.name {
			case "pin-missing":
				p = strings.Replace(p, `"wan_binding_ids":[]`, `"wan_binding_ids":["wan"]`, 1)
			case "second-wan":
				p = strings.Replace(p, `"wan2":null`, `"wan2":{"network":"wanb"}`, 1)
			case "pending":
				j.Pending = true
			case "empty-journal":
				j.History = nil
			case "wrong-lan":
				p = strings.Replace(p, "br-lan", "br-extra", 1)
			case "other-revision":
				p = strings.Replace(p, ":4", ":2", 1)
			case "open":
				p = strings.Replace(p, "\"fail_closed\":true", "\"fail_closed\":false", 1)
			case "mesh-down":
				p = strings.Replace(p, "\"standalone\":true", "\"standalone\":false", 1)
			}
			err := activeNetwork104([]byte(strings.Replace(status, tc.from, tc.to, 1)), []byte(p), j, "br-lan", func(path string, args ...string) ([]byte, error) {
				if tc.name == "wan-down" {
					return nil, errSetupConflict
				}
				if path == "/bin/ubus" {
					return []byte(`{"up":true,"l3_device":"pppoe-wan","ipv4-address":[{"address":"192.0.2.3"}]}`), nil
				}
				if tc.name == "wrong-source" {
					return []byte(`[{"dev":"pppoe-wan","prefsrc":"192.0.2.4"}]`), nil
				}
				return []byte(`[{"dev":"pppoe-wan","prefsrc":"192.0.2.3"}]`), nil
			})
			if (err == nil) != (tc.name == "ok" || tc.name == "single-default" || tc.name == "second-wan") {
				t.Fatal(err)
			}
		})
	}
}

func TestStableActive104(t *testing.T) {
	good := active104{manager: 42, core: 43, profile: "home", revision: 2, digest: "one", plan: "original"}
	for _, change := range []string{"ok", "pid", "plan", "digest", "failed-read"} {
		t.Run(change, func(t *testing.T) {
			calls := 0
			err := stableActive104(func() (active104, error) {
				calls++
				next := good
				if calls == 2 {
					switch change {
					case "pid":
						next.core++
					case "plan":
						next.plan = "new"
					case "digest":
						next.digest = "two"
					case "failed-read":
						return active104{}, errSetupConflict
					}
				}
				return next, nil
			})
			if calls != 2 || (err == nil) != (change == "ok") {
				t.Fatal(err, calls)
			}
		})
	}
	if !activeTables104("table inet fw4\ntable inet wellboard\n") {
		t.Fatal("missing active")
	}
	for _, tables := range []string{"table inet fw4", "table ip wellboard", "table inet wellboard\ntable inet nikki", "table inet wellboard\ntable inet wellboard"} {
		if activeTables104(tables) {
			t.Fatal(tables)
		}
	}
}

func TestProbeActive104(t *testing.T) {
	for _, tc := range []string{"ok", "offline", "changed", "not-ready"} {
		t.Run(tc, func(t *testing.T) {
			reads, probes := 0, 0
			err := probeActive104(func() (active104, error) {
				reads++
				if tc == "not-ready" {
					return active104{}, errSetupConflict
				}
				s := active104{core: 43, manager: 44, revision: 7}
				if tc == "changed" && reads == 2 {
					s.core++
				}
				return s, nil
			}, func(ctx context.Context, rev uint64) error {
				probes++
				if rev != 7 {
					t.Fatal(rev)
				}
				if tc == "offline" {
					return errSetupConflict
				}
				return nil
			})
			if (err == nil) != (tc == "ok") || tc == "not-ready" && probes != 0 || tc != "not-ready" && probes != 1 {
				t.Fatal(err, reads, probes)
			}
		})
	}
}
