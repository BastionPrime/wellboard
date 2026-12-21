package migration

import (
	"strings"

	"github.com/wellboard/wellboard/internal/model"
)

// v1.0.4 emits a separate rule per condition and addition, all with the
// same destination. A single AND would narrow the old policy.
func conditions104(route model.Route, additions map[string][]string, providers map[string]string) (*model.Condition, error) {
	if len(route.Providers)+len(route.Conditions) == 0 {
		return nil, ErrSnapshot
	}
	var terms []model.Condition
	for _, c := range route.Conditions {
		op, value, key, extra := "", c.Value, "", ""
		if value == "" || strings.ContainsAny(value, ",:\r\n") {
			return nil, ErrSnapshot
		}
		switch c.Type {
		case model.CondDomain:
			op = "domain"
		case model.CondDomainSuffix:
			op = "suffix"
		case model.CondDomainKeyword:
			op = "keyword"
		case model.CondSrcDevice:
			op = "source_cidr"
		case model.CondDstPort:
			op = "port"
		case model.CondIPCIDR:
			op = "cidr"
		case model.CondGeosite:
			op, value = "geosite", strings.ToLower(value)
			key, extra = "geosite:"+value, "suffix"
		case model.CondGeoIP:
			key, extra = "geoip:"+value, "cidr"
			op, value = "geoip", strings.ToUpper(value)
		default:
			return nil, ErrSnapshot
		}
		terms = append(terms, model.Condition{Op: op, Value: value})
		if key != "" {
			for _, v := range additions[key] {
				if len(terms) >= 127 || v == "" || strings.ContainsAny(v, ",:\r\n") {
					return nil, ErrSnapshot
				}
				terms = append(terms, model.Condition{Op: extra, Value: v})
			}
		}
		if len(terms) > 127 {
			return nil, ErrSnapshot
		}
	}
	for _, name := range route.Providers {
		id := providers[name]
		if id == "" || len(terms) >= 127 {
			return nil, ErrSnapshot
		}
		terms = append(terms, model.Condition{Op: "list", Value: id})
	}
	if len(terms) == 1 {
		return &terms[0], nil
	}
	return &model.Condition{Op: "OR", Children: terms}, nil
}
