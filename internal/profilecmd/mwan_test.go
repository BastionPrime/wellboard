package profilecmd

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/model"
)

func TestMWANTables(t *testing.T) {
	const rules = `1001: from all iif up1 lookup 1
1003: from all iif up2 lookup 3
2001: from all fwmark 0x100/0x3f00 lookup 1
2003: from all fwmark 0x300/0x3f00 lookup 3`
	const routes = `[{"dst":"default","dev":"up1","table":"1"},{"dst":"default","dev":"up2","table":3},{"dst":"default","dev":"up1"}]`
	const other = `[{"dst":"default","dev":"other","table":3}]`
	for _, tc := range []struct {
		dev  [2]string
		want [2]int
	}{{[2]string{"up1", "up2"}, [2]int{1, 3}}, {[2]string{"up2", "up1"}, [2]int{3, 1}}, {[2]string{"up2", ""}, [2]int{3, 0}}} {
		got, e := mwanTables(tc.dev, rules, []byte(routes), []byte("[]"))
		if e != nil || got != tc.want {
			t.Fatal(tc, got, e)
		}
	}
	for _, bad := range []struct{ rules, v4, v6 string }{
		{rules + "\n" + rules, routes, "[]"}, {strings.Replace(rules, "0x300", "0x100", 1), routes, "[]"}, {strings.Replace(rules, "0x3f00", "0xff00", 1), routes, "[]"},
		{strings.Replace(rules, "up1", "unknown", 1), routes, "[]"}, {rules, other, "[]"}, {rules, routes, other}, {rules, routes, "null"}, {rules, "[]", "[]"},
		{rules, strings.Replace(routes, `"up2"`, `"up2","flags":["linkdown"]`, 1), "[]"}, {rules, strings.Replace(routes, `"up2"`, `"up1"`, 1), "[]"},
	} {
		if _, err := mwanTables([2]string{"up1", "up2"}, bad.rules, []byte(bad.v4), []byte(bad.v6)); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}

func TestMWANDHCPPPPoEReconnect(t *testing.T) {
	const dump = `{"interface":[{"interface":"lan","up":true,"l3_device":"br-lan"},{"interface":"wan","up":true,"l3_device":"wan"},{"interface":"wanb","up":true,"l3_device":"pppoe-wanb"}]}`
	const rules = `1001: from all iif pppoe-wanb lookup 1
1003: from all iif wan lookup 3
2001: from all fwmark 0x100/0x3f00 lookup 1
2003: from all fwmark 0x300/0x3f00 lookup 3`
	const dhcp = `{"dst":"default","gateway":"192.0.2.1","dev":"wan","table":"3"}`
	const pppoe = `{"dst":"default","dev":"pppoe-wanb","table":1}`
	const v4 = `[` + dhcp + `,` + pppoe + `]`
	const v6 = `[{"dst":"default","dev":"pppoe-wanb","table":1}]`
	const v6Empty = `[]`
	const newDev = "pppoe-wanb-new"
	reconnect := func(s string) string { return strings.ReplaceAll(s, "pppoe-wanb", newDev) }
	for _, tc := range []struct {
		name, dump, rules, v4, v6 string
		conflict                  bool
	}{
		{"both WANs up", dump, rules, v4, v6, false},
		{"netifd has new PPPoE device before MWAN", reconnect(dump), rules, v4, v6, true},
		{"PPPoE iif updated but IPv4 default still stale", reconnect(dump), reconnect(rules), v4, reconnect(v6), true},
		{"PPPoE IPv4 default updated but iif still stale", reconnect(dump), rules, reconnect(v4), reconnect(v6), true},
		{"PPPoE IPv6 default still stale", reconnect(dump), reconnect(rules), reconnect(v4), v6, true},
		{"PPPoE reconnected on new device", reconnect(dump), reconnect(rules), reconnect(v4), reconnect(v6), false},
		{"PPPoE without IPv6 default", reconnect(dump), reconnect(rules), reconnect(v4), v6Empty, false},
		{"PPPoE default withdrawn with DHCP still up", dump, rules, `[` + dhcp + `,{"dst":"default","dev":"wan"}]`, v6Empty, true},
		{"DHCP default withdrawn with PPPoE still up", dump, rules, `[` + pppoe + `]`, v6, true},
		{"DHCP default link down with PPPoE still up", dump, rules, strings.Replace(v4, `"table":"3"`, `"table":"3","flags":["linkdown"]`, 1), v6, true},
		{"PPP session lost with stale netifd up state", dump, rules, strings.Replace(v4, `"table":1`, `"table":1,"flags":["dead"]`, 1), v6, true},
		{"PPPoE returns with the same device name", dump, rules, v4, v6, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			preview, err := initialTopology([]byte(tc.dump))
			if err != nil {
				t.Fatal(err)
			}
			if preview.WAN != "wan" || preview.WAN2 != "wanb" {
				t.Fatalf("logical WAN slots changed: %q, %q", preview.WAN, preview.WAN2)
			}
			got, err := mwanTables(preview.devices, tc.rules, []byte(tc.v4), []byte(tc.v6))
			if tc.conflict {
				if err != errSetupConflict || got != [2]int{} {
					t.Fatalf("want setup conflict without partial binding, got tables %v, err %v", got, err)
				}
				return
			}
			if err != nil || got != [2]int{3, 1} {
				t.Fatalf("want DHCP table 3 and PPPoE table 1, got %v, err %v", got, err)
			}
		})
	}
}

func TestManualNetworkBeforeStop(t *testing.T) {
	const dump = `{"interface":[{"interface":"lan","up":true,"l3_device":"br-lan"},{"interface":"wan","up":true,"l3_device":"br-wan"},{"interface":"wanb","up":true,"l3_device":"pppoe-wanb"}]}`
	base, err := initialTopology([]byte(dump))
	if err != nil {
		t.Fatal(err)
	}
	base.mwan = true
	base.tables = [2]int{3, 1}
	for _, mode := range []string{"ok", "no_mwan", "changed_table", "reconnect", "disappeared", "ifindex", "gateway"} {
		t.Run(mode, func(t *testing.T) {
			current := base
			calls := 0
			n := manualNetwork{inspect: func(context.Context) (setupPreview, error) {
				calls++
				if mode == "no_mwan" {
					current.mwan = false
				}
				if calls == 2 && mode == "changed_table" {
					current.tables[1] = 7
				}
				if calls == 3 && mode == "ifindex" {
					current.links[2]++
				}
				if calls == 3 && mode == "gateway" {
					current.defaults[0].Gateway = "192.0.2.1"
				}
				if calls == 3 && mode == "reconnect" {
					current.devices[1] = "pppoe-new"
				}
				if calls == 3 && mode == "disappeared" {
					return setupPreview{}, errSetupConflict
				}
				return current, nil
			}}
			ctx := context.Background()
			if n.verify(ctx) == nil {
				t.Fatal("verified before compile")
			}
			stage := t.TempDir()
			p := model.Profile{ID: "initial", SchemaVersion: model.ProfileSchema, Revision: 1, DefaultAction: model.RouteAction{Kind: "DIRECT"}}
			err := n.compile(stage, "", p)
			if mode == "no_mwan" || mode == "changed_table" {
				if !errors.Is(err, errManualNetwork) || n.verified != nil {
					t.Fatal("accepted network", err)
				}
				return
			}
			if err != nil || calls != 2 {
				t.Fatal(err, calls)
			}
			var got model.Profile
			var plan network
			var site struct {
				WAN1, WAN2 struct {
					Network string
					Table   int
				}
			}
			for file, obj := range map[string]any{"baseline.json": &got, "network.json": &plan, "network-site.json": &site} {
				path := filepath.Join(stage, file)
				st, e := os.Stat(path)
				if e != nil || st.Mode().Perm() != 0600 || json.Unmarshal(read(t, path), obj) != nil {
					t.Fatal(file)
				}
			}
			if len(got.WanBindings) != 2 || got.WanBindings[0].Interface != "br-wan" || got.WanBindings[1].Interface != "pppoe-wanb" || !plan.Standalone || strings.Join(plan.WAN, ",") != "wan,wanb" || site.WAN1.Table != 3 || site.WAN2.Table != 1 || site.WAN1.Network != "wan" || site.WAN2.Network != "wanb" {
				t.Fatal("wrong projection")
			}
			if err = n.verify(ctx); (err == nil) != (mode == "ok") {
				t.Fatal("wrong stop decision", err)
			}
		})
	}
}

func TestManualMainDefault(t *testing.T) {
	const row = "wan 00000000 010200C0 0003 0 0 10 00000000 0 0 0\n"
	if got, err := manualMainDefault([]byte(row), "wan"); err != nil || got.Gateway != "010200C0" || got.Metric != 10 {
		t.Fatal(got, err)
	}
	for _, bad := range []string{"", row + row, strings.Replace(row, "wan", "tun", 1), strings.Replace(row, "0003", "0203", 1), strings.Replace(row, "0003", "0000", 1), strings.Replace(row, "00000000", "01000000", 1)} {
		if _, err := manualMainDefault([]byte(bad), "wan"); err == nil {
			t.Fatal("accepted missing or conflicting route")
		}
	}
}
