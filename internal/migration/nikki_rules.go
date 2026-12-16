package migration

import (
	"fmt"
	"strings"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/nikki"
)

// StageNikkiRules builds a separate candidate, never merges into existing policy.
// A missing terminal rule or an ambiguous conversion invalidates the entire set.
func StageNikkiRules(base model.Profile, rows []nikki.ExternalRule, targets map[string]model.RouteAction) (model.Profile, error) {
	if base.Validate() != nil || len(base.Rules) != 0 || base.DefaultFailover != nil || len(rows) == 0 {
		return model.Profile{}, fmt.Errorf("need a valid empty routing policy and source rules")
	}
	p := base
	p.Rules = make(model.List[model.Rule], 0, len(rows)-1)
	ops := map[string]string{"DOMAIN": "domain", "DOMAIN-SUFFIX": "suffix", "DOMAIN-KEYWORD": "keyword", "DST-PORT": "port", "SRC-PORT": "source_port", "NETWORK": "protocol", "SRC-IP-CIDR": "source_cidr", "IP-CIDR": "cidr"}
	for i, r := range rows {
		pos := i + 1
		fail := func(reason string) (model.Profile, error) {
			return model.Profile{}, fmt.Errorf("Nikki rule %d: %s", pos, reason)
		}
		if r.Index != pos || r.NoResolve || r.Target == "" || strings.Contains(r.Target, ",") {
			return fail("invalid position or unsupported modifier")
		}
		var action model.RouteAction
		switch r.Target {
		case "DIRECT":
			action.Kind = "DIRECT"
		case "REJECT":
			action.Kind = "BLOCK"
		case "PASS", "REJECT-DROP":
			return fail("unsupported policy")
		default:
			action = targets[r.Target]
			if action.Kind != "SERVER" && action.Kind != "GROUP" {
				return fail("unmapped target")
			}
		}
		if r.Type == "MATCH" {
			if pos != len(rows) || r.Value != "" || strings.Count(r.Raw, ",") != 1 {
				return fail("expected final MATCH")
			}
			p.DefaultAction = action
			if action.Kind == "SERVER" || action.Kind == "GROUP" {
				p.DefaultFailover = &model.FailurePolicy{Kind: "BLOCK"}
			}
			continue
		}
		if pos == len(rows) {
			return fail("missing final MATCH")
		}
		op := ops[r.Type]
		if op == "" || r.Value == "" || strings.Count(r.Raw, ",") != 2 {
			return fail("unsupported condition")
		}
		value := r.Value
		if op == "protocol" {
			value = strings.ToLower(value)
		}
		p.Rules = append(p.Rules, model.Rule{ID: fmt.Sprintf("nikki_%d", pos), Name: fmt.Sprintf("Nikki %d", pos), Priority: pos, Enabled: true, Condition: &model.Condition{Op: op, Value: value}, DeviceIDs: model.List[string]{}, DeviceGroupIDs: model.List[string]{}, ServiceIDs: model.List[string]{}, Action: action, Failure: model.FailurePolicy{Kind: "BLOCK"}})
	}
	if err := p.Validate(); err != nil {
		return model.Profile{}, err
	}
	return p, nil
}
