package config_test

import (
	"crypto/sha256"
	"fmt"
	"testing"

	"github.com/metacubex/mihomo/config"
)

func TestManagedXHTTPNumbers(t *testing.T) {
	for _, tc := range []struct {
		name, options string
		valid         bool
	}{
		{"string", `"sc-max-each-post-bytes":"1000000","sc-min-posts-interval-ms":"30"`, true},
		{"range", `"sc-max-each-post-bytes":"9000-10000","sc-min-posts-interval-ms":"20-30"`, true},
		{"post_bytes", `"sc-max-each-post-bytes":1000000`, true},
		{"post_ms", `"sc-min-posts-interval-ms":30`, true},
		{"session", `"session-table":"base36","session-length":20`, true},
		{"reuse", `"reuse-settings":{"max-concurrency":4,"max-connections":0,"h-max-reusable-secs":80,"h-max-request-times":12,"c-max-reuse-times":7}`, true},
		{"download", `"mode":"packet-up","reuse-settings":{"max-concurrency":"1-2"},"download-settings":{"reuse-settings":{"max-connections":3}}`, true},
		{"fraction", `"sc-max-each-post-bytes":4.5`, false},
		{"negative", `"sc-min-posts-interval-ms":-1`, false},
		{"zero", `"sc-max-each-post-bytes":0`, false},
		{"exponent_string", `"sc-max-each-post-bytes":"1E+06"`, false},
		{"out_of_range", `"reuse-settings":{"max-concurrency":9007199254740993}`, false},
		{"reversed", `"reuse-settings":{"max-connections":"12-2"}`, false},
		{"bad_type", `"session-length":true`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := fmt.Appendf(nil, `{"rules":["MATCH,edge"],"wellboard-routes":[{"rule_id":"default","primary_server":"edge"}],"bindings":{"edge":{"wan":"AUTO"}},"proxies":[{"name":"edge","type":"vless","network":"xhttp","server":"192.0.2.1","port":443,"uuid":"00000000-0000-4000-8000-000000000001","xhttp-opts":{%s}}]}`, tc.options)
			m := config.CoreConfig{ProfileID: "test", Revision: 1, RuleIDs: []string{"default"}, SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
			cfg, err := m.Compile(data)
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%t error=%v", tc.valid, err)
			}
			if tc.valid {
				if len(cfg.Rules) != 1 || cfg.Rules[0].Adapter() != "edge" || cfg.Proxies["edge"].ProxyInfo().RoutingMark != 0x20000 {
					t.Fatal("wrong routing")
				}
				if fmt.Sprintf("%x", sha256.Sum256(data)) != m.SHA256 {
					t.Fatal("input mutated")
				}
			}
		})
	}
}
