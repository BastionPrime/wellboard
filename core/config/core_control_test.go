package config_test

import (
	"crypto/sha256"
	"fmt"
	"github.com/metacubex/mihomo/config"
	_ "github.com/metacubex/mihomo/hub/executor"
	"strings"
	"testing"
)

func TestManifest(t *testing.T) {
	data := []byte(`{"rules":["MATCH,fi"],"wellboard-routes":[{"rule_id":"default"}],"bindings":{"fi":{"wan":"wan1","interface":"eth1"},"de":{"wan":"wan2","interface":"eth2"}},"proxies":[{"name":"fi","type":"vless","network":"xhttp","server":"192.0.2.1","port":443,"uuid":"00000000-0000-4000-8000-000000000001"},{"name":"de","type":"hysteria2","server":"192.0.2.2","port":443,"password":"test"}]}`)
	s := fmt.Sprintf(`{"profile_id":"p","revision":1,"config_ref":"x","socket_ref":"core","rule_ids":["default"],"sha256":"%x"}`, sha256.Sum256(data))
	m, e := config.DecodeManifest([]byte(s))
	if e != nil {
		t.Fatal(e)
	}
	c, e := m.Compile(data)
	if e != nil {
		t.Fatal(e)
	}
	t.Run("AutoLeavesMwanAndMeshBitsFree", func(t *testing.T) {
		const mwanMask, meshMask = 0x3f00, 0xff
		auto := []byte(strings.NewReplacer(`"wan1"`, `"AUTO"`, `"wan2"`, `"AUTO"`, `"eth1"`, `""`, `"eth2"`, `""`).Replace(string(data)))
		manifest := m
		manifest.SHA256 = fmt.Sprintf("%x", sha256.Sum256(auto))
		compiled, err := manifest.Compile(auto)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"fi", "de"} {
			if mark := compiled.Proxies[name].ProxyInfo().RoutingMark; mark != 0x20000 || mark&(mwanMask|meshMask) != 0 {
				t.Errorf("%s: unexpected AUTO mark %#x", name, mark)
			}
		}
	})
	if c.Proxies["fi"].ProxyInfo().RoutingMark != 0x60000 || c.Proxies["de"].ProxyInfo().RoutingMark != 0xa0000 {
		t.Fatal("wrong marks")
	}
	for _, bad := range []string{`"revision":0`, `"revision":1,"revision":1`, `"revision":1,"extra":0`, `"revision":9007199254740992`} {
		if _, e := config.DecodeManifest([]byte(strings.Replace(s, `"revision":1`, bad, 1))); e == nil {
			t.Fatal(bad)
		}
	}
	for _, bad := range []string{"wan3", "AUTO"} {
		b := []byte(strings.Replace(string(data), "wan1", bad, 1))
		m.SHA256 = fmt.Sprintf("%x", sha256.Sum256(b))
		if _, e := m.Compile(b); e == nil {
			t.Fatal(bad)
		}
	}
}
