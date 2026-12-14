package statistic_test

import (
	"github.com/metacubex/mihomo/config"
	C "github.com/metacubex/mihomo/constant"
	_ "github.com/metacubex/mihomo/hub/executor"
	"github.com/metacubex/mihomo/tunnel/statistic"
	"testing"
)

func TestCompiledRoute(t *testing.T) {
	const rules = "rules: ['DOMAIN,example.org,DIRECT','MATCH,REJECT']\nwellboard-routes: "
	if _, err := config.Parse([]byte(rules + "[]")); err == nil {
		t.Fatal("принята неполная таблица")
	}
	cfg, err := config.Parse([]byte(rules + "[{rule_id: r1}, {rule_id: default}]"))
	if err != nil {
		t.Fatal(err)
	}
	r := cfg.Rules[0].(*C.CompiledRule)
	r.Primary = "main"
	for _, tc := range []struct{ node, actual, action string }{{"main", "main", ""}, {"second", "second", "FALLBACK"}, {"DIRECT", "", "DIRECT"}, {"REJECT", "", "BLOCK"}} {
		info := statistic.TrackerInfo{Chain: C.Chain{tc.node, "group"}}
		info.RecordRoute(r)
		if info.ID != "r1" || info.ActualServer != tc.actual || info.Failover != tc.action {
			t.Fatal(tc)
		}
	}
}
