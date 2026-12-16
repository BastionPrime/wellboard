package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestManagedDNSIsolation(t *testing.T) {
	for _, tc := range []struct {
		plan          string
		enabled, ipv6 bool
	}{
		{`{"port":7893}`, false, false},
		{`{"port":7893,"dns":1053}`, true, false},
		{`{"port":7893,"dns":1053,"ipv6":true}`, true, true},
	} {
		var out bytes.Buffer
		if err := transport(strings.NewReader(tc.plan), &out, "", "warning", "192.168.1.1"); err != nil {
			t.Fatal(err)
		}
		var cfg struct {
			DNS map[string]any `json:"dns"`
		}
		if err := json.Unmarshal(out.Bytes(), &cfg); err != nil {
			t.Fatal(err)
		}
		if (cfg.DNS != nil) != tc.enabled {
			t.Fatal(tc.plan)
		}
		if !tc.enabled {
			continue
		}
		if cfg.DNS["enhanced-mode"] != "fake-ip" || cfg.DNS["fake-ip-range"] != "198.18.0.1/16" || (cfg.DNS["fake-ip-range6"] != nil) != tc.ipv6 {
			t.Fatal(cfg.DNS)
		}
	}
}
