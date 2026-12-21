package config_test

import (
	"crypto/sha256"
	"fmt"
	"testing"

	"github.com/metacubex/mihomo/config"
)

func TestManagedProtocols(t *testing.T) {
	for _, tc := range []struct {
		kind, fields string
		ok           bool
	}{
		{"trojan", `"password":"fixture"`, true},
		{"ss", `"password":"fixture","cipher":"aes-128-gcm"`, true},
		{"vmess", `"uuid":"10000000-0000-4000-8000-000000000046","cipher":"auto","alterid":0`, true},
		{"tuic", `"uuid":"10000000-0000-4000-8000-000000000046","password":"fixture"`, true},
		{"tuic", `"token":"fixture"`, true},
		{"tuic", `"token":"fixture","ip":"192.0.2.9"`, false},
		{"ss", `"password":"fixture"`, false},
		{"trojan", `"password":"fixture","routing-mark":1`, false},
		{"tuic", `"password":"fixture"`, false},
		{"unknown", `"password":"fixture"`, false},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			body := []byte(`{"rules":["MATCH,edge"],"wellboard-routes":[{"rule_id":"default","primary_server":"edge"}],"bindings":{"edge":{"wan":"wan2","interface":"eth2"}},"proxies":[{"name":"edge","server":"192.0.2.1","port":443,"type":"` + tc.kind + `",` + tc.fields + `}]}`)
			m := config.CoreConfig{ProfileID: "test", Revision: 1, RuleIDs: []string{"default"}, SHA256: fmt.Sprintf("%x", sha256.Sum256(body))}
			cfg, e := m.Compile(body)
			if (e == nil) != tc.ok {
				t.Fatal("unexpected result", e)
			}
			if tc.ok && (cfg.Proxies["edge"].ProxyInfo().RoutingMark != 0xa0000 || cfg.Proxies["edge"].ProxyInfo().Interface != "eth2") {
				t.Fatal("WAN binding lost")
			}
		})
	}
}
