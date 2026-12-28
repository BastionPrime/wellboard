package migration

import (
	"errors"
	"slices"
)

type BuiltinGroupInfo struct {
	Strategy      string `json:"strategy"`
	Depth         int    `json:"depth"`
	Members       int    `json:"members"`
	Direct        int    `json:"direct"`
	Reject        int    `json:"reject"`
	Servers       int    `json:"servers"`
	Selectors     int    `json:"selectors"`
	Nested        int    `json:"nested"`
	Measured      int    `json:"measured"`
	Other         int    `json:"other"`
	Active        int    `json:"active"`
	Choice        string `json:"choice"`
	References    int    `json:"references"`
	Last          string `json:"last"`
	SkippedKind   string `json:"skipped_kind,omitempty"`
	LastChoice    string `json:"last_choice,omitempty"`
	LastActive    int    `json:"last_active,omitempty"`
	LastMembers   int    `json:"last_members,omitempty"`
	LastConfirmed bool   `json:"last_confirmed,omitempty"`
}

func NikkiBuiltinDiagnostic(err error) *BuiltinGroupInfo {
	var detail *routeIssue
	if !errors.As(err, &detail) || detail == nil || detail.category != "builtin_group_member" || detail.builtin == nil {
		return nil
	}
	copy := *detail.builtin
	return &copy
}

func (policy *nikkiPolicy104) builtinKind(name string) string {
	switch {
	case name == "DIRECT":
		return "direct"
	case name == "REJECT":
		return "reject"
	case name == "":
		return "unset"
	case policy.servers[name] != nil:
		return "server"
	case policy.groups[name].strategy == "select":
		return "select"
	case policy.groups[name].healthCheck != "":
		return "measured"
	case policy.groups[name].strategy == "fallback":
		return "fallback"
	default:
		return "other"
	}
}

func (policy *nikkiPolicy104) builtinFailure(name, choice string, pos, depth int) error {
	members := policy.groups[name].members
	x := BuiltinGroupInfo{Strategy: policy.builtinKind(name), Depth: depth, Members: len(members), Active: slices.Index(members, choice) + 1, Choice: policy.builtinKind(choice)}
	for _, member := range members {
		switch policy.builtinKind(member) {
		case "direct":
			x.Direct++
		case "reject":
			x.Reject++
		case "server":
			x.Servers++
		case "select":
			x.Selectors++
		case "fallback":
			x.Nested++
		case "measured":
			x.Measured++
		default:
			x.Other++
			switch kind := policy.skipped[member]; kind {
			case "group_dynamic", "group_url_test", "group_strategy", "fallback_options", "selector_options":
				x.SkippedKind = kind
			default:
				x.SkippedKind = "unknown"
			}
		}
	}
	for _, row := range policy.rows {
		if row.Target == name {
			x.References++
		}
	}
	if n := len(policy.rows); n > 0 {
		target := policy.rows[n-1].Target
		x.Last = policy.builtinKind(target)
		if policy.selection != nil {
			for _, entry := range policy.selection.selectors {
				if entry.name == target {
					x.LastChoice = policy.builtinKind(entry.now)
					x.LastActive = slices.Index(entry.all, entry.now) + 1
					x.LastMembers = len(entry.all)
					x.LastConfirmed = entry.explicit != "" && entry.explicit == entry.now
				}
			}
		}
		if target == name {
			x.Last = "same"
		}
	}
	return &routeIssue{category: "builtin_group_member", index: pos, total: len(policy.rows), builtin: &x}
}
