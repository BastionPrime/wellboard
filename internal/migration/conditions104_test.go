package migration

import (
	"slices"
	"testing"

	"github.com/wellboard/wellboard/internal/generator"
	"github.com/wellboard/wellboard/internal/model"
	"gopkg.in/yaml.v3"
)

func TestConditions104LegacyRules(t *testing.T) {
	direct := model.Target{Type: model.TargetDirect}
	route := model.Route{ID: "r", Name: "Old", Enabled: true, Target: direct, Conditions: []model.RouteCondition{
		{Type: model.CondDomain, Value: "news.invalid"}, {Type: model.CondDomainSuffix, Value: "example.invalid"},
		{Type: model.CondDomainKeyword, Value: "shop"}, {Type: model.CondGeoIP, Value: "NL"},
		{Type: model.CondGeosite, Value: "example"}, {Type: model.CondIPCIDR, Value: "192.0.2.0/24"},
		{Type: model.CondSrcDevice, Value: "192.168.1.10/32"}, {Type: model.CondDstPort, Value: "8443"},
	}}
	adds := map[string][]string{"geoip:NL": {"203.0.113.0/24"}, "geosite:example": {"extra.invalid"}}
	st := model.State{Version: 3, Settings: model.Settings{DefaultPolicy: direct, GeositeSource: "runetfreedom", GeoipSource: "runetfreedom", GeodataAdditions: adds}, Routes: []model.Route{route}}
	raw, err := generator.Generate(&st)
	if err != nil {
		t.Fatal(err)
	}
	var prev struct {
		Rules []string `yaml:"rules"`
	}
	if err = yaml.Unmarshal(raw, &prev); err != nil {
		t.Fatal(err)
	}
	cond, err := conditions104(route, adds, nil)
	if err != nil || cond.Op != "OR" || len(cond.Children) != 10 {
		t.Fatal("wrong disjunction")
	}
	names := map[string]string{"domain": "DOMAIN", "suffix": "DOMAIN-SUFFIX", "keyword": "DOMAIN-KEYWORD", "geoip": "GEOIP", "geosite": "GEOSITE", "cidr": "IP-CIDR", "source_cidr": "SRC-IP-CIDR", "port": "DST-PORT"}
	var lines []string
	for _, c := range cond.Children {
		lines = append(lines, names[c.Op]+","+c.Value+",rt:r")
	}
	if !slices.Equal(append(lines, "MATCH,rt:default"), prev.Rules) {
		t.Fatal("rules differ from legacy generator")
	}
	route.Conditions = route.Conditions[:1]
	if c, err := conditions104(route, nil, nil); err != nil || c.Op != "domain" {
		t.Fatal("single term")
	}
	route.Providers = []string{"custom"}
	if _, err := conditions104(route, nil, nil); err == nil {
		t.Fatal("lost provider")
	}
}
