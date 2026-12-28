package config_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/metacubex/mihomo/config"
	C "github.com/metacubex/mihomo/constant"
)

func TestManagedHealthManifest(t *testing.T) {
	const mode = `,"health_check":"https_204_60s"`
	proxies := make([]map[string]any, 65)
	bindings := make(map[string]any)
	names := make([]string, len(proxies))
	for i := range proxies {
		names[i] = fmt.Sprintf("p%d", i)
		proxies[i] = map[string]any{"name": names[i], "type": "vless", "server": "192.0.2.1", "port": 443, "uuid": "00000000-0000-4000-8000-000000000001"}
		bindings[names[i]] = map[string]any{"wan": "AUTO"}
	}
	proxyJSON, err := json.Marshal(proxies)
	if err != nil {
		t.Fatal(err)
	}
	bindingJSON, err := json.Marshal(bindings)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, target, primary, field string
		fallback                     []string
		valid, measured              bool
	}{
		{"legacy", "p0", "p0", "", []string{"p1", "DIRECT"}, true, false},
		{"two", "p0", "p0", mode, []string{"p1"}, true, true},
		{"64", "p0", "p0", mode, names[1:64], true, true},
		{"65", "p0", "p0", mode, names[1:], false, false},
		{"one", "p0", "p0", mode, []string{}, false, false},
		{"duplicate primary", "p0", "p0", mode, []string{"p0"}, false, false},
		{"duplicate backup", "p0", "p0", mode, []string{"p1", "p1"}, false, false},
		{"direct backup", "p0", "p0", mode, []string{"p1", "DIRECT"}, false, false},
		{"reject backup", "p0", "p0", mode, []string{"REJECT"}, false, false},
		{"direct target", "DIRECT", "p0", mode, []string{"p1"}, false, false},
		{"reject target", "REJECT", "p0", mode, []string{"p1"}, false, false},
		{"mismatched primary", "p0", "p1", mode, []string{"p2"}, false, false},
		{"unmanaged backup", "p0", "p0", mode, []string{"GLOBAL"}, false, false},
		{"null", "p0", "p0", `,"health_check":null`, []string{"p1"}, false, false},
		{"empty", "p0", "p0", `,"health_check":""`, []string{"p1"}, false, false},
		{"object", "p0", "p0", `,"health_check":{"url":"https://example.invalid"}`, []string{"p1"}, false, false},
		{"unknown mode", "p0", "p0", `,"health_check":"https://example.invalid"`, []string{"p1"}, false, false},
		{"extra options", "p0", "p0", mode + `,"timeout":1`, []string{"p1"}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backupJSON, err := json.Marshal(tc.fallback)
			if err != nil {
				t.Fatal(err)
			}
			data := fmt.Appendf(nil, `{"rules":["MATCH,%s"],"wellboard-routes":[{"rule_id":"default","primary_server":%q,"fallback":%s%s}],"bindings":%s,"proxies":%s}`, tc.target, tc.primary, backupJSON, tc.field, bindingJSON, proxyJSON)
			m := config.CoreConfig{ProfileID: "test", Revision: 1, RuleIDs: []string{"default"}, SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
			cfg, err := m.Compile(data)
			if (err == nil) != tc.valid {
				t.Fatalf("compile error = %v, valid = %v", err, tc.valid)
			}
			if tc.valid {
				r := cfg.Rules[0].(*C.CompiledRule)
				if r.HealthCheck204 != tc.measured || len(r.Fallback) != len(tc.fallback) {
					t.Fatalf("measured = %v, fallback count = %d", r.HealthCheck204, len(r.Fallback))
				}
				for i, p := range r.Fallback {
					if p.Name() != tc.fallback[i] {
						t.Fatalf("fallback %d = %s", i, p.Name())
					}
				}
			}
		})
	}
}
