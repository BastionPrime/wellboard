package templates

import (
	"github.com/wellboard/wellboard/internal/routing"
	"slices"
)

// Preview returns an editable copy; repeated use preserves manual edits.
func Preview(p routing.Profile, service string, priority int, action routing.Action, inv routing.Inventory, s routing.Sources) (routing.Profile, routing.CompileResult) {
	id := "template:" + service
	if !slices.ContainsFunc(p.Rules, func(r routing.Rule) bool { return r.ID == id }) {
		p.Rules = append(slices.Clone(p.Rules), routing.Rule{ID: id, Stage: routing.User, Priority: priority, Position: len(p.Rules), When: routing.Is("service", service), Action: action})
	}
	return p, routing.Compile(p, inv, s)
}
