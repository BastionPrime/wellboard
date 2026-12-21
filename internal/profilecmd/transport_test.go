package profilecmd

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

func TestManagedDomainMetadata(t *testing.T) {
	for _, plan := range []string{`{"port":7893}`, `{"port":7893,"dns":1053,"ipv6":true}`} {
		var out bytes.Buffer
		if err := transport(strings.NewReader(plan), &out, "", "warning", "192.168.1.1"); err != nil {
			t.Fatal(err)
		}
		var cfg struct {
			Sniffer struct {
				Enable    bool  `json:"enable"`
				Pure      bool  `json:"parse-pure-ip"`
				Override  *bool `json:"override-destination"`
				Force     *bool `json:"force-dns-mapping"`
				Protocols map[string]struct {
					Ports []string `json:"ports"`
				} `json:"sniff"`
			} `json:"sniffer"`
		}
		if err := json.Unmarshal(out.Bytes(), &cfg); err != nil {
			t.Fatal(err)
		}
		sn := cfg.Sniffer
		if !sn.Enable || !sn.Pure || sn.Override == nil || *sn.Override || sn.Force == nil || *sn.Force || strings.Join(sn.Protocols["HTTP"].Ports, ",") != "80,8000,8080,8888" || strings.Join(sn.Protocols["TLS"].Ports, ",") != "443,8443" {
			t.Fatal("wrong managed domain settings")
		}
	}
}
