package migration

import (
	"fmt"
	"net/netip"
	"strings"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/nikki"
)

type NikkiRuleError struct {
	Index  int
	Reason string
}

func (e *NikkiRuleError) Error() string { return fmt.Sprintf("Nikki rule %d: %s", e.Index, e.Reason) }

// StageNikkiRules builds a separate candidate, never merges into existing policy.
// A missing terminal rule or an ambiguous conversion invalidates the entire set.
func StageNikkiRules(base model.Profile, rows []nikki.ExternalRule, targets map[string]model.RouteAction) (model.Profile, error) {
	return stageNikkiRules104(base, rows, targets, nil)
}

func stageNikkiRules104(base model.Profile, rows []nikki.ExternalRule, targets map[string]model.RouteAction, lists map[listUse104]string) (model.Profile, error) {
	return stageNikkiPolicy104(base, rows, targets, lists, nil)
}

func stageNikkiPolicy104(base model.Profile, rows []nikki.ExternalRule, targets map[string]model.RouteAction, lists map[listUse104]string, firstMatch *model.Condition) (model.Profile, error) {
	if base.Validate() != nil || len(base.Rules) != 0 || base.DefaultFailover != nil || len(rows) == 0 {
		return model.Profile{}, fmt.Errorf("need a valid empty routing policy and source rules")
	}
	p := base
	p.Rules = make(model.List[model.Rule], 0, len(rows)-1)
	ops := map[string]string{"DOMAIN": "domain", "DOMAIN-SUFFIX": "suffix", "DOMAIN-KEYWORD": "keyword", "DST-PORT": "port", "SRC-PORT": "source_port", "NETWORK": "protocol", "SRC-IP-CIDR": "source_cidr", "IP-CIDR": "cidr", "IP-CIDR6": "cidr", "GEOIP": "geoip", "GEOSITE": "geosite", "PROCESS-NAME": "process_name"}
	for i, r := range rows {
		pos := i + 1
		fail := func(reason string) (model.Profile, error) {
			return model.Profile{}, &NikkiRuleError{Index: pos, Reason: reason}
		}
		listID := lists[listUse104{r.Value, r.NoResolve}]
		if r.Index != pos || (r.NoResolve && r.Type != "GEOIP" && r.Type != "IP-CIDR" && r.Type != "IP-CIDR6" && !(r.Type == "RULE-SET" && listID != "")) || r.Target == "" || strings.Contains(r.Target, ",") {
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
				return fail("target")
			}
		}
		if r.Type == "MATCH" {
			if firstMatch != nil && pos == len(rows)-1 && action.Kind == "GROUP" && r.Value == "" && strings.Count(r.Raw, ",") == 1 {
				p.Rules = append(p.Rules, nikkiRule104(pos, firstMatch, action))
				continue
			}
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
		if r.Type == "PROCESS-NAME" && !model.ValidID(r.Value) {
			return fail("process")
		}
		op := ops[r.Type]
		if r.Type == "RULE-SET" && listID != "" {
			op = "list"
		}
		expected := 2
		if r.NoResolve {
			expected++
		}
		if op == "" || r.Value == "" || strings.Count(r.Raw, ",") != expected {
			return fail("unsupported condition")
		}
		if op == "cidr" || op == "source_cidr" {
			prefix, err := netip.ParsePrefix(r.Value)
			if err != nil || prefix.Addr().Is4In6() || (r.Type == "IP-CIDR6" && !prefix.Addr().Is6()) {
				return fail("invalid address family or prefix")
			}
		}
		if op == "cidr" && r.NoResolve {
			op = "cidr_no_resolve"
		}
		value := r.Value
		if op == "list" {
			value = listID
		}
		if op == "geoip" || op == "geosite" {
			if !model.ValidID(value) {
				return fail("unsupported category selector")
			}
			if op == "geoip" {
				value = strings.ToUpper(value)
				if r.NoResolve {
					op = "geoip_no_resolve"
				}
			} else {
				value = strings.ToLower(value)
			}
		}
		if op == "protocol" {
			value = strings.ToLower(value)
		}
		p.Rules = append(p.Rules, nikkiRule104(pos, &model.Condition{Op: op, Value: value}, action))
	}
	if err := p.Validate(); err != nil {
		return model.Profile{}, err
	}
	return p, nil
}

func nikkiRule104(pos int, condition *model.Condition, action model.RouteAction) model.Rule {
	return model.Rule{ID: fmt.Sprintf("nikki_%d", pos), Name: fmt.Sprintf("Nikki %d", pos), Priority: pos, Enabled: true, Condition: condition, DeviceIDs: model.List[string]{}, DeviceGroupIDs: model.List[string]{}, ServiceIDs: model.List[string]{}, Action: action, Failure: model.FailurePolicy{Kind: "BLOCK"}}
}
