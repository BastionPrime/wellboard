package migration

import (
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"testing"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/nikki"
	"github.com/wellboard/wellboard/internal/routing"
)

func TestHomeLikeRules(t *testing.T) {
	old := nikki.RunConfigPath
	nikki.RunConfigPath = filepath.Join(t.TempDir(), "config.yaml")
	t.Cleanup(func() { nikki.RunConfigPath = old })
	body := `rules:
  - PROCESS-NAME,bittorrent,DIRECT
  - DST-PORT,6881-6889,DIRECT
  - GEOIP,private,DIRECT,no-resolve
  - DOMAIN,webchannel-alkalimakersuite-pa.clients6.google.com,proxy-vietnam
  - GEOIP,re-filter,proxy-auto
  - GEOIP,google,proxy-auto
  - GEOIP,telegram,proxy-auto
  - GEOIP,ru-blocked,proxy-auto
  - GEOIP,yandex,DIRECT
  - DOMAIN,mts.ru,DIRECT
  - DOMAIN,bl01.eatmeat.club,proxy-auto
  - DOMAIN,youtube.com,proxy-auto
  - DST-PORT,599,proxy-auto
  - DST-PORT,22,DIRECT
  - SRC-IP-CIDR,192.168.0.227/32,DIRECT
  - SRC-IP-CIDR,160.79.104.10/32,proxy-vietnam
  - MATCH,proxy
`
	if err := os.WriteFile(nikki.RunConfigPath, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	rows, _, err := nikki.LoadExternalRules()
	if err != nil {
		t.Fatal(err)
	}
	p := model.Profile{ID: "lab", SchemaVersion: 1, Revision: 1, DefaultAction: model.RouteAction{Kind: "BLOCK"},
		Servers: []model.ProfileServer{
			{ID: "vn", Name: "VN01", Type: "vless"},
			{ID: "auto1", Name: "AUTO1", Type: "vless"},
		},
		ServerGroups: []model.ServerGroup{
			{ID: "proxy-vietnam", Name: "proxy-vietnam", Strategy: "fallback", ServerIDs: []string{"vn"}},
			{ID: "proxy-auto", Name: "proxy-auto", Strategy: "fallback", ServerIDs: []string{"auto1"}},
		},
		WanBindings:   []model.WanBinding{},
		Devices:       []model.Device{},
		DeviceGroups:  []model.DeviceGroup{},
		Services:      []model.Service{},
		RuleSources:   []model.RuleSource{},
		Rules:         []model.Rule{},
		Subscriptions: []model.Subscription{},
	}
	targets := map[string]model.RouteAction{
		"proxy":         {Kind: "GROUP", TargetID: "proxy-auto"},
		"proxy-vietnam": {Kind: "GROUP", TargetID: "proxy-vietnam"},
		"proxy-auto":    {Kind: "GROUP", TargetID: "proxy-auto"},
	}
	candidate, err := StageNikkiRules(p, rows, targets)
	if err != nil {
		t.Fatalf("stage: %s", err)
	}
	if len(candidate.Rules) == 0 {
		t.Fatal("empty rules")
	}
	raw, err := json.Marshal(candidate)
	if err != nil {
		t.Fatal(err)
	}
	c := routing.CompileV0(raw, nil, routing.Sources{
		Servers: map[string]routing.Endpoint{"vn": {Adapter: "vn", Available: true}, "auto1": {Adapter: "auto1", Available: true}},
		Groups: map[string]routing.Pool{
			"proxy-vietnam": {Ordered: true, Members: []string{"vn"}},
			"proxy-auto":    {Ordered: true, Members: []string{"auto1"}},
		},
		IPCategories: map[string]func(netip.Addr) bool{
			"private":    func(a netip.Addr) bool { return a.IsPrivate() },
			"re-filter":  func(a netip.Addr) bool { return false },
			"google":     func(a netip.Addr) bool { return false },
			"telegram":   func(a netip.Addr) bool { return false },
			"ru-blocked": func(a netip.Addr) bool { return false },
			"yandex":     func(a netip.Addr) bool { return false },
		},
	})
	if len(c.Errors) > 0 {
		t.Fatalf("compile: %v", c.Errors)
	}
	// Check first MATCH-adjacent rules survived in order.
	if candidate.Rules[0].Condition == nil || candidate.Rules[0].Condition.Op != "process_name" {
		t.Fatalf("first rule: %+v", candidate.Rules[0])
	}
	if candidate.Rules[1].Condition == nil || candidate.Rules[1].Condition.Value != "6881-6889" {
		t.Fatalf("port rule: %+v", candidate.Rules[1])
	}
	if candidate.DefaultAction.Kind != "GROUP" || candidate.DefaultAction.TargetID != "proxy-auto" {
		t.Fatalf("default: %+v", candidate.DefaultAction)
	}
}
