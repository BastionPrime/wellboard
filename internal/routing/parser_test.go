//go:build coreparser

package routing_test

import (
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/rules"
	"github.com/metacubex/mihomo/rules/common"
	"github.com/wellboard/wellboard/internal/routing"
	"net/netip"
	"testing"
)

func TestCoreParser(t *testing.T) {
	p, i, s := scenario()
	c := valid(t, p, i, s)
	var parsed []C.Rule
	for _, raw := range c.CoreConfig.Rules {
		tp, body, target, params := common.ParseRulePayload(raw, true)
		rule, err := rules.ParseRule(tp, body, target, params, nil)
		if err != nil {
			t.Fatal(raw, err)
		}
		parsed = append(parsed, rule)
	}
	for host, want := range map[string]string{"www.youtube.com": "fi", "x.googlevideo.com": "de", "netflix.com": "nl", "other.com": "DIRECT", "": "REJECT"} {
		m := &C.Metadata{SrcIP: netip.MustParseAddr("192.168.1.1"), Host: host, NetWork: C.TCP}
		got := ""
		for _, r := range parsed {
			if ok, target := r.Match(m, C.RuleMatchHelper{}); ok {
				got = target
				break
			}
		}
		if got != want {
			t.Fatal(host, got, want, c.Simulate(routing.Flow{Device: "pc1", Domain: host}))
		}
	}
}
