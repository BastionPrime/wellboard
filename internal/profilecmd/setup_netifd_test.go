package profilecmd

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIdleDockerBridge(t *testing.T) {
	for _, tc := range []struct {
		name, field, value string
	}{
		{"idle", "", ""},
		{"link up", "operstate", "up"},
		{"carrier present", "carrier", "1"},
		{"unknown carrier", "carrier", ""},
		{"missing index", "ifindex", ""},
		{"loopback index", "ifindex", "1"},
		{"enslaved", "master", "br-lan"},
		{"port present", "brif/veth0", "1"},
		{"not a bridge", "brif", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if tc.field != "brif" {
				if err := os.Mkdir(filepath.Join(root, "brif"), 0755); err != nil {
					t.Fatal(err)
				}
			}
			values := map[string]string{"ifindex": "19", "operstate": "down", "carrier": "0"}
			if tc.field != "" {
				values[tc.field] = tc.value
			}
			for k, v := range values {
				if v != "" {
					if err := os.WriteFile(filepath.Join(root, k), []byte(v+"\n"), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			id, err := idleDockerBridge(root)
			if tc.name == "idle" {
				if err != nil || id != 19 {
					t.Fatal(id, err)
				}
			} else if err != errSetupConflict || id != 0 {
				t.Fatal("accepted unsafe bridge", id, err)
			}
		})
	}
}

func TestManualNetifdChange(t *testing.T) {
	before := setupPreview{idleDocker: true, dockerIndex: 19, pendingWAN6: true}
	current := before
	n := manualNetwork{verified: &before, inspect: func(context.Context) (setupPreview, error) {
		return current, nil
	}}
	ctx := context.Background()
	if err := n.verify(ctx); err != nil {
		t.Fatal(err)
	}
	current.dockerIndex++
	if n.verify(ctx) != errManualNetwork {
		t.Fatal("accepted replacement bridge")
	}
	current = before
	current.pendingWAN6 = false
	if n.verify(ctx) != errManualNetwork {
		t.Fatal("accepted changed DHCPv6 state")
	}
}

func TestSetupNetifdInactive(t *testing.T) {
	const docker = `{"interface":"docker","up":false,"pending":false,"available":false,"autostart":false,"dynamic":false,"proto":"none","device":"docker0","data":{}}`
	const wan6 = `{"interface":"wan6","up":false,"pending":true,"available":true,"autostart":true,"dynamic":false,"proto":"dhcpv6","device":"br-wan","data":{}}`
	const base = `{"interface":"lan","up":true,"device":"br-lan","l3_device":"br-lan"},{"interface":"loopback","up":true,"l3_device":"lo"},{"interface":"wan","up":true,"device":"br-wan","l3_device":"br-wan","proto":"dhcp"},{"interface":"wanb","up":true,"device":"br-wanb","l3_device":"pppoe-wanb","proto":"pppoe"}`
	dump := func(links ...string) []byte {
		return []byte(`{"interface":[` + strings.Join(links, ",") + `]}`)
	}
	baseline, err := initialTopology(dump(base))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		raw  []byte
	}{
		{"idle docker", dump(docker, base)},
		{"waiting for DHCPv6", dump(base, wan6)},
		{"both before WAN", dump(docker, wan6, base)},
		{"both after WAN", dump(base, wan6, docker)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := initialTopology(tc.raw)
			if err != nil {
				t.Fatal(err)
			}
			if p.LAN != "br-lan" || p.WAN != "wan" || p.WAN2 != "wanb" || p.devices != [2]string{"br-wan", "pppoe-wanb"} || !p.IPv6 || p.mwan {
				t.Fatalf("wrong roles: %+v", p)
			}
			want := baseline
			want.idleDocker = strings.Contains(string(tc.raw), `"interface":"docker"`)
			want.pendingWAN6 = strings.Contains(string(tc.raw), `"interface":"wan6"`)
			if p != want {
				t.Fatalf("unexpected topology: got %+v, want %+v", p, want)
			}
		})
	}
	for _, tc := range []struct {
		name string
		raw  []byte
	}{
		{"duplicate docker", dump(docker, base, docker)},
		{"duplicate wan6", dump(wan6, base, wan6)},
		{"unsupported guest", dump(base, strings.Replace(docker, `"docker"`, `"guest"`, 1))},
		{"docker active", dump(base, strings.Replace(docker, `"up":false`, `"up":true`, 1))},
		{"docker pending", dump(base, strings.Replace(docker, `"pending":false`, `"pending":true`, 1))},
		{"docker available", dump(base, strings.Replace(docker, `"available":false`, `"available":true`, 1))},
		{"docker with autostart", dump(base, strings.Replace(docker, `"autostart":false`, `"autostart":true`, 1))},
		{"docker dynamic", dump(base, strings.Replace(docker, `"dynamic":false`, `"dynamic":true`, 1))},
		{"docker wrong proto", dump(base, strings.Replace(docker, `"none"`, `"static"`, 1))},
		{"docker missing up", dump(base, strings.Replace(docker, `"up":false,`, ``, 1))},
		{"docker duplicate field", dump(base, strings.Replace(docker, `"up":false`, `"up":true,"up":false`, 1))},
		{"docker L3", dump(base, strings.Replace(docker, `"data":{}`, `"data":{},"l3_device":"docker0"`, 1))},
		{"docker address", dump(base, strings.Replace(docker, `"data":{}`, `"data":{},"ipv4-address":[{}]`, 1))},
		{"docker overlaps LAN", dump(base, strings.Replace(docker, `"docker0"`, `"br-lan"`, 1))},
		{"docker used as LAN", dump(strings.ReplaceAll(base, "br-lan", "docker0"), docker)},
		{"docker used as PPP carrier", dump(strings.Replace(base, `"br-wanb"`, `"docker0"`, 1), docker)},
		{"docker nonempty data", dump(base, strings.Replace(docker, `"data":{}`, `"data":{"active":true}`, 1))},
		{"docker null data", dump(base, strings.Replace(docker, `"data":{}`, `"data":null`, 1))},
		{"wan6 active without L3", dump(base, strings.Replace(wan6, `"up":false`, `"up":true`, 1))},
		{"wan6 wrong WAN base", dump(strings.Replace(base, `"device":"br-wan"`, `"device":"other"`, 1), wan6)},
		{"wan6 no WAN base", dump(strings.Replace(base, `"device":"br-wan",`, ``, 1), wan6)},
		{"wan6 unexpected field", dump(base, strings.Replace(wan6, `"data":{}`, `"data":{},"extra":false`, 1))},
		{"wan6 no pending state", dump(base, strings.Replace(wan6, `"pending":true,`, ``, 1))},
		{"wan6 on LAN", dump(base, strings.Replace(wan6, `"br-wan"`, `"br-lan"`, 1))},
		{"wan6 on other WAN", dump(base, strings.Replace(wan6, `"br-wan"`, `"pppoe-wanb"`, 1))},
		{"wan6 not DHCPv6", dump(base, strings.Replace(wan6, `"dhcpv6"`, `"static"`, 1))},
		{"wan6 route", dump(base, strings.Replace(wan6, `"data":{}`, `"data":{},"route":[{}]`, 1))},
		{"wan6 prefix", dump(base, strings.Replace(wan6, `"data":{}`, `"data":{},"ipv6-prefix":[{}]`, 1))},
		{"wan6 unrelated L3", dump(base, strings.Replace(wan6, `"data":{}`, `"data":{},"l3_device":"br-lan"`, 1))},
		{"WAN down", dump(strings.Replace(base, `"wan","up":true`, `"wan","up":false`, 1), docker, wan6)},
		{"WAN lacks L3", dump(strings.Replace(base, `"l3_device":"br-wan",`, ``, 1), docker, wan6)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if p, err := initialTopology(tc.raw); err == nil || p != (setupPreview{}) {
				t.Fatal("ambiguous topology accepted")
			}
		})
	}
}
