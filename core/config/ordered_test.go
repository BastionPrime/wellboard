package config_test

import (
	"crypto/sha256"
	"fmt"
	"github.com/metacubex/mihomo/config"
	C "github.com/metacubex/mihomo/constant"
	"testing"
)

func TestOrderedManifest(t *testing.T) {
	for _, tc := range []struct {
		list string
		ok   bool
	}{
		{`["b","DIRECT"]`, true}, {`["a"]`, false}, {`["b","b"]`, false}, {`["DIRECT","b"]`, false}, {`["REJECT"]`, false}, {`["GLOBAL"]`, false}, {`["missing"]`, false},
	} {
		data := []byte(`{"rules":["MATCH,a"],"wellboard-routes":[{"rule_id":"default","primary_server":"a","fallback":` + tc.list + `}],"bindings":{"a":{"wan":"wan1","interface":"eth1","expires_at":1700000000},"b":{"wan":"wan2","interface":"eth2","expires_at":1800000000}},"proxies":[{"name":"a","type":"vless","server":"192.0.2.1","port":443,"uuid":"00000000-0000-4000-8000-000000000001"},{"name":"b","type":"hysteria2","server":"192.0.2.2","port":443,"password":"test"}]}`)
		m := config.CoreConfig{ProfileID: "test", Revision: 1, RuleIDs: []string{"default"}, SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
		cfg, e := m.Compile(data)
		if (e == nil) != tc.ok {
			t.Fatalf("%s: %v", tc.list, e)
		}
		if tc.ok {
			compiled := cfg.Rules[0].(*C.CompiledRule)
			if compiled.ExpiresAt["a"] != 1700000000 || compiled.ExpiresAt["b"] != 1800000000 || len(compiled.ExpiresAt) != 2 {
				t.Fatal("lost subscription deadlines")
			}
			f := compiled.Fallback
			if len(f) != 2 || f[0].Name() != "b" || f[0].ProxyInfo().RoutingMark != 0xa0000 || f[1].Name() != "DIRECT" || f[1].ProxyInfo().RoutingMark != 0x20000 {
				t.Fatal("wrong backup binding")
			}
		}
	}
}
