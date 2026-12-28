package migration

import (
	"slices"

	"github.com/wellboard/wellboard/internal/model"
)

// A manual selector is not a failover chain. In particular, DIRECT in an
// inactive branch must never become the pool's failure policy.
type ManualProjection struct {
	SelectedBranches int    `json:"selected_branches"`
	InactiveChoices  int    `json:"inactive_choices"`
	PreservedChoices int    `json:"preserved_choices,omitempty"`
	FirstMatch       string `json:"first_match,omitempty"`
}

func (p *nikkiPolicy104) selectedPool(name, choice string, choices map[string]string) bool {
	group := p.groups[name]
	pool := p.groups[choice]
	if p.selection == nil || group.strategy != "select" || pool.strategy != "fallback" ||
		pool.healthCheck != model.HealthCheckHTTPS204 || choices[choice] == "" ||
		!slices.Contains(group.members, "DIRECT") || len(group.members) > 64 {
		return false
	}
	confirmed := false
	for _, entry := range p.selection.selectors {
		if entry.name == name && entry.now == choice && entry.explicit == choice {
			confirmed = true
		}
	}
	if !confirmed {
		return false
	}
	for _, other := range p.groups {
		if slices.Contains(other.members, name) {
			return false
		}
	}
	seen := map[string]bool{name: true}
	for _, member := range group.members {
		if seen[member] || member == "" {
			return false
		}
		seen[member] = true
		switch {
		case member == "DIRECT", member == "REJECT", member == choice, p.servers[member] != nil:
		case p.groups[member].strategy == "select" && choices[member] != "":
		case p.skipped[member] == "group_url_test" || p.skipped[member] == "group_dynamic":
		default:
			return false
		}
	}
	return true
}
