package api

import (
	"context"
	"errors"
	"fmt"

	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/migration"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/nikki"
)

const rulesImportMethod = "rules.import_nikki"

// nikkiReason maps a StageNikkiRules failure reason onto the reason set the
// UI parses (web/src/stores/manager.ts:169, nikki:<index>:<reason>).
// An empty result keeps the generic invalid fault without a message.
func nikkiReason(reason string) string {
	switch reason {
	case "process":
		return "process"
	case "target", "unsupported policy":
		return "target"
	case "expected final MATCH", "missing final MATCH":
		return "match"
	case "invalid position or unsupported modifier":
		return "modifier"
	case "unsupported condition", "invalid address family or prefix", "unsupported category selector":
		return "condition"
	}
	return ""
}

// Called under m.edit; only the candidate policy is replaced, never the active one.
func (m *Manager) stageNikkiRules(ctx context.Context, base model.Profile) c.Reply {
	rows, _, err := nikki.LoadExternalRules()
	if err != nil {
		return fault("unavailable")
	}
	if len(rows) == 0 {
		return fault("invalid")
	}
	targets := map[string]model.RouteAction{}
	add := func(name, kind, id string) {
		if _, ok := targets[name]; ok {
			targets[name] = model.RouteAction{}
			return
		}
		targets[name] = model.RouteAction{Kind: kind, TargetID: id}
	}
	for _, g := range base.ServerGroups {
		add(g.Name, "GROUP", g.ID)
	}
	for _, v := range base.Servers {
		add(v.Name, "SERVER", v.ID)
	}
	base.Rules = model.List[model.Rule]{}
	base.DefaultFailover = nil
	base.DefaultAction = model.RouteAction{Kind: "DIRECT"}
	candidate, err := migration.StageNikkiRules(base, rows, targets)
	if err != nil {
		var ruleErr *migration.NikkiRuleError
		if errors.As(err, &ruleErr) && ruleErr.Index >= 1 && ruleErr.Index <= 999999999 {
			if reason := nikkiReason(ruleErr.Reason); reason != "" {
				return c.Reply{Error: &c.Fault{Code: "invalid", Message: fmt.Sprintf("nikki:%d:%s", ruleErr.Index, reason)}}
			}
		}
		return fault("invalid")
	}
	if ctx.Err() != nil || m.sequence >= (1<<53)-1 {
		return fault("unavailable")
	}
	m.sequence++
	candidate.Revision = m.sequence
	m.draft = &candidate
	return answer(c.NikkiRules{Revision: candidate.Revision, Rules: len(candidate.Rules)}, nil)
}
