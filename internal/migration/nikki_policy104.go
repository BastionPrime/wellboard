package migration

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/nikki"
	"github.com/wellboard/wellboard/internal/store"
	"github.com/wellboard/wellboard/internal/subscription"
	"gopkg.in/yaml.v3"
)

var ErrNikkiRules104 = errors.New("active Nikki routing policy cannot be preserved")

type nikkiPolicy104 struct {
	digest            string
	rows              []nikki.ExternalRule
	servers           map[string]map[string]any
	groups            map[string]nikkiGroup104
	skipped           map[string]string
	lists             []nikkiList104
	selection         *nikkiSelectionSnapshot104
	rejectedFallbacks map[string]*fallbackEvidence
	projection        ManualProjection
	fileSelectors     map[string]manualFileSelector
	menu              *manualRouteMenu
}

type nikkiGroup104 struct {
	strategy    string
	members     []string
	healthCheck string
}

// Only a reader tied to the active Nikki process can supply this snapshot.
// A config digest binds membership, not provenance or freshness. In particular,
// Selector.Now() returns the first member for unset/stale choices, so a first
// member needs independent proof of an explicit effective selection.
type nikkiSelectionSnapshot104 struct {
	configDigest string
	menuDigest   string
	selectors    []nikkiSelector104
}

type nikkiSelector104 struct {
	name, kind, now, explicit string
	all                       []string
	automatic                 bool
	udpKnown, udp             bool
}

func (policy *nikkiPolicy104) selections(snapshot *nikkiSelectionSnapshot104) (map[string]string, error) {
	choices := map[string]string{}
	if snapshot == nil {
		return choices, nil
	}
	if snapshot.configDigest != policy.digest || len(snapshot.selectors) > len(policy.groups) || !policy.menuEvidence(snapshot) {
		return nil, ErrNikkiRules104
	}
	for _, entry := range snapshot.selectors {
		g := policy.groups[entry.name]
		if len(g.members) == 0 || !slices.Equal(entry.all, g.members) || entry.now == "" || !slices.Contains(g.members, entry.now) || choices[entry.name] != "" {
			return nil, ErrNikkiRules104
		}
		switch g.strategy {
		case "select":
			if entry.kind != "Selector" || entry.automatic || (entry.explicit != "" && entry.explicit != entry.now) || (entry.now == g.members[0] && entry.explicit == "") {
				return nil, ErrNikkiRules104
			}
		case "fallback":
			if g.healthCheck != model.HealthCheckHTTPS204 || entry.kind != "Fallback" || !entry.automatic || entry.explicit != "" {
				return nil, ErrNikkiRules104
			}
		default:
			return nil, ErrNikkiRules104
		}
		choices[entry.name] = entry.now
	}
	return choices, nil
}

func runtimeRules104(path string) ([]byte, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path || !filepath.IsAbs(path) {
		return nil, ErrNikkiRules104
	}
	data, err := readLegacy(path, 8<<20, false)
	if err != nil || len(data) == 0 {
		return nil, ErrNikkiRules104
	}
	return data, nil
}

func parsePolicy104(data []byte) (*nikkiPolicy104, error) {
	return parsePolicyWithLists(data, readNikkiList104, false)
}

func parsePolicyWithLists(data []byte, read func(string) ([]byte, error), offline bool) (*nikkiPolicy104, error) {
	var doc struct {
		Mode           string                      `yaml:"mode"`
		Providers      map[string]nikkiProvider104 `yaml:"rule-providers"`
		ProxyProviders map[string]any              `yaml:"proxy-providers"`
		Servers        []map[string]any            `yaml:"proxies"`
		Groups         []struct {
			Name             string
			Type             string
			Proxies          []string
			Use              []string
			Filter           string
			IncludeAll       bool           `yaml:"include-all"`
			IncludeProxies   bool           `yaml:"include-all-proxies"`
			IncludeProviders bool           `yaml:"include-all-providers"`
			ExcludeFilter    string         `yaml:"exclude-filter"`
			ExcludeType      string         `yaml:"exclude-type"`
			EmptyFallback    string         `yaml:"empty-fallback"`
			DisableUDP       bool           `yaml:"disable-udp"`
			Extra            map[string]any `yaml:",inline"`
		} `yaml:"proxy-groups"`
	}
	if yaml.Unmarshal(data, &doc) != nil {
		return nil, routeFailure("runtime_schema", 0, 0)
	}
	if !strings.EqualFold(doc.Mode, "rule") {
		return nil, routeFailure("runtime_mode", 0, 0)
	}
	rows, _, err := nikki.ParseExternalRules(data)
	if err != nil || len(rows) == 0 || len(rows) > 4096 {
		return nil, routeFailure("runtime_rules", 0, len(rows))
	}
	policy := &nikkiPolicy104{digest: store.Digest(data), rows: rows, servers: map[string]map[string]any{}, groups: map[string]nikkiGroup104{}, skipped: map[string]string{}}
	seen := map[string]bool{"": true, "DIRECT": true, "REJECT": true, "PASS": true, "REJECT-DROP": true}
	for _, server := range doc.Servers {
		name, _ := server["name"].(string)
		if seen[name] {
			return nil, routeFailure("duplicate_server", 0, len(rows))
		}
		seen[name] = true
		policy.servers[name] = server
	}
	for _, group := range doc.Groups {
		if seen[group.Name] {
			return nil, routeFailure("duplicate_group", 0, len(rows))
		}
		seen[group.Name] = true
		if len(group.Proxies) == 0 || len(group.Use) != 0 || group.IncludeAll || group.IncludeProxies ||
			group.IncludeProviders || group.DisableUDP || group.Filter != "" || group.ExcludeFilter != "" ||
			group.ExcludeType != "" || group.EmptyFallback != "" {
			policy.skipped[group.Name] = "group_dynamic"
			if offline && group.Type == "select" && len(group.Proxies) == 0 && len(group.Use) == 1 && group.Use[0] != "" &&
				!group.IncludeAll && !group.IncludeProxies && !group.IncludeProviders && !group.DisableUDP &&
				group.Filter == "" && group.ExcludeFilter == "" && group.ExcludeType == "" && group.EmptyFallback == "REJECT" {
				if file, ok := parseManualFileSelector(doc.ProxyProviders[group.Use[0]], group.Extra); ok {
					if policy.fileSelectors == nil {
						policy.fileSelectors = make(map[string]manualFileSelector)
					}
					policy.fileSelectors[group.Name] = file
				}
			}
			continue
		}
		var health string
		switch group.Type {
		case "fallback":
			if offline && standardFallback(group.Proxies, group.Extra, policy.servers) {
				health = model.HealthCheckHTTPS204
			} else if offline {
				supported := true
				for key := range group.Extra {
					if key != "hidden" && key != "icon" {
						supported = false
						break
					}
				}
				if !supported {
					policy.skipped[group.Name] = "fallback_options"
					if policy.rejectedFallbacks == nil {
						policy.rejectedFallbacks = make(map[string]*fallbackEvidence)
					}
					policy.rejectedFallbacks[group.Name] = describeFallback(group.Name, group.Proxies, group.Extra)
					continue
				}
			}
		case "select":
			static := true
			for key := range group.Extra {
				switch key {
				case "hidden", "icon", "default-selected": // Not evidence of the active choice.
				default:
					static = false
				}
			}
			if !static {
				policy.skipped[group.Name] = "selector_options"
				continue
			}
		case "url-test":
			policy.skipped[group.Name] = "group_url_test"
			continue
		default:
			policy.skipped[group.Name] = "group_strategy"
			continue
		}
		policy.groups[group.Name] = nikkiGroup104{strategy: group.Type, members: group.Proxies, healthCheck: health}
	}
	if err := policy.captureLists(doc.Providers, read); err != nil {
		return nil, err
	}
	return policy, nil
}

func (n *NikkiSources104) CaptureRules104() (model.Profile, error) {
	data, err := runtimeRules104(nikki.RunConfigPath)
	if err != nil {
		return model.Profile{}, err
	}
	policy, err := parsePolicy104(data)
	if err != nil {
		return model.Profile{}, err
	}
	old, err := collect104("/etc/wellboard")
	if err != nil {
		return model.Profile{}, err
	}
	n.policy = policy
	// Preview with the same vault writer and validators as the final exchange, before stopping Nikki.
	dir, err := os.MkdirTemp("/tmp", ".wb-policy104-")
	if err != nil {
		return model.Profile{}, ErrNikkiRules104
	}
	defer os.RemoveAll(dir)
	files := map[string][]byte{"state.json": old.Original.Secrets["state.json"], "hwid": old.Original.Secrets["identity"]}
	if _, err = writeProfile104(dir, files, withRoutes104, nil, n); err != nil {
		return model.Profile{}, ErrNikkiRules104
	}
	raw, err := readLegacy(filepath.Join(dir, "routes.json"), 524288, true)
	var checked model.Profile
	if err != nil || !model.StrictJSON(raw, &checked) || !checked.Standalone() {
		return model.Profile{}, ErrNikkiRules104
	}
	return checked, nil
}

func (n NikkiSources104) CheckRules104() error {
	if n.policy == nil {
		return nil
	}
	data, err := runtimeRules104(nikki.RunConfigPath)
	if err != nil || store.Digest(data) != n.policy.digest {
		return ErrNikkiRules104
	}
	for _, list := range n.policy.lists {
		raw, err := readNikkiList104(list.path)
		if err != nil || store.Digest(raw) != list.digest {
			return ErrNikkiRules104
		}
	}
	return nil
}

// Offline callers without a process-bound snapshot cannot resolve selectors.
func (policy *nikkiPolicy104) resolveTargets(old Staged, base model.Profile, snapshot *nikkiSelectionSnapshot104) (model.Profile, map[string]model.RouteAction, error) {
	return policy.resolveChecked(old, base, snapshot, old.public104)
}

func (policy *nikkiPolicy104) resolveChecked(old Staged, base model.Profile, snapshot *nikkiSelectionSnapshot104, public func(string) bool) (model.Profile, map[string]model.RouteAction, error) {
	policy.projection = ManualProjection{}
	choices, err := policy.selections(snapshot)
	if err != nil {
		return model.Profile{}, nil, err
	}
	base.ServerGroups = slices.Clone(base.ServerGroups)
	targets := map[string]model.RouteAction{}
	available := map[string]bool{}
	for _, sub := range base.Subscriptions {
		available[sub.ID] = sub.Enabled && sub.Unavailable == ""
	}
	count := map[string]int{}
	for _, s := range base.Servers {
		count[s.Name]++
	}
	for _, g := range base.ServerGroups {
		count[g.Name]++
	}
	existing := make(map[string]int, len(base.ServerGroups))
	for i, g := range base.ServerGroups {
		existing[g.Name] = i
	}
	matched := make(map[string]bool)
	ambiguous := make(map[string]bool)
	for i, s := range base.Servers {
		raw, ok := policy.servers[s.Name]
		if _, group := existing[s.Name]; !ok || group {
			continue
		}
		if i >= len(old.State.Servers) || old.State.Servers[i].ID != s.ID {
			return model.Profile{}, nil, ErrNikkiRules104
		}
		expected, err := subscription.ProxySource(old.State.Servers[i])
		if err != nil {
			continue
		}
		actual, err := subscription.ProxySource(model.Server{ID: s.ID, Name: s.Name, Type: s.Type, Raw: raw})
		if err != nil || !bytes.Equal(actual, expected) {
			continue
		}
		// An unavailable exact copy still makes the source ambiguous.
		if matched[s.Name] {
			ambiguous[s.Name] = true
			delete(targets, s.Name)
			continue
		}
		matched[s.Name] = true
		if !s.Disabled && !s.Missing && (s.SubscriptionID == "" || available[s.SubscriptionID]) {
			targets[s.Name] = model.RouteAction{Kind: "SERVER", TargetID: s.ID}
		}
	}
	visiting := map[string]bool{}
	var resolve func(string, int, int) error
	resolve = func(name string, depth, pos int) error {
		if _, ok := targets[name]; ok {
			return nil
		}
		fail := func(reason string) error { return routeFailure(reason, pos, len(policy.rows)) }
		group, ok := policy.groups[name]
		choice := choices[name]
		if !ok {
			switch {
			case policy.skipped[name] == "fallback_options":
				return policy.fallbackFailure(name, pos)
			case policy.skipped[name] != "":
				return fail(policy.skipped[name])
			case ambiguous[name]:
				return fail("server_ambiguous")
			case matched[name]:
				return fail("server_disabled")
			case policy.servers[name] != nil && count[name] > 0:
				return fail("server_mismatch")
			case policy.servers[name] != nil:
				return fail("server_outside_feeds")
			default:
				return fail("target_unknown")
			}
		}
		switch {
		case visiting[name]:
			return fail("group_cycle")
		case depth > 16:
			return fail("group_depth")
		case !public(name):
			return fail("private_group")
		case group.strategy == "select" && choice == "":
			return fail("selector_unverified")
		case group.healthCheck != "" && choice == "":
			return fail("fallback_unverified")
		}
		index, known := existing[name]
		var g model.ServerGroup
		if known {
			g = base.ServerGroups[index]
			if count[name] != 1 || g.Strategy != group.strategy || g.HealthCheck != group.healthCheck || len(g.ServerIDs) != len(group.members) {
				return fail("group_binding")
			}
		} else if count[name] != 0 {
			return fail("group_collision")
		}
		visiting[name] = true
		defer delete(visiting, name)
		if menu := policy.menu; menu != nil && name == menu.file {
			if known || !available[menu.sourceID] {
				return fail("selector_menu_source")
			}
			bound, ok := policy.fileGroup(old, base, choice)
			if !ok {
				return fail("selector_menu_binding")
			}
			base.ServerGroups = append(base.ServerGroups, bound)
			targets[name] = model.RouteAction{Kind: "GROUP", TargetID: bound.ID}
			return nil
		}
		if !known && depth == 1 && snapshot == policy.selection && policy.selectedPool(name, choice, choices) {
			variants := []string{choice}
			if menu := policy.menu; menu != nil {
				if name != menu.parent || choice != menu.pool || pos != len(policy.rows)-1 {
					return fail("selector_menu_binding")
				}
				variants = append(variants, menu.manual, menu.file)
			} else if n := len(policy.rows); n >= 2 && policy.rows[n-2].Type == "MATCH" {
				return fail("selector_menu_missing")
			}
			for _, variant := range variants {
				if err := resolve(variant, depth+1, pos); err != nil {
					return err
				}
				if targets[variant].Kind != "GROUP" {
					return fail("selector_pool_binding")
				}
			}
			targets[name] = targets[choice]
			policy.projection.SelectedBranches++
			policy.projection.InactiveChoices += len(group.members) - 1
			return nil
		}
		ids := make([]string, 0, len(group.members))
		selectedID := ""
		for i, member := range group.members {
			if member == "DIRECT" || member == "REJECT" {
				return policy.builtinFailure(name, choice, pos, depth)
			}
			if err := resolve(member, depth+1, pos); err != nil {
				return err
			}
			id := targets[member].TargetID
			if known && g.ServerIDs[i] != id {
				return fail("group_members")
			}
			if group.healthCheck != "" && targets[member].Kind != "SERVER" {
				return fail("fallback_member")
			}
			ids = append(ids, id)
			if group.strategy == "select" && member == choice {
				selectedID = id
			}
		}
		if known {
			if g.SelectedID != "" && g.SelectedID != selectedID {
				return fail("group_selection")
			}
			base.ServerGroups[index].SelectedID = selectedID
		} else {
			g = model.ServerGroup{ID: "nikki_group_" + store.Digest([]byte(name))[:24], Name: name, Strategy: group.strategy, ServerIDs: ids, SelectedID: selectedID, HealthCheck: group.healthCheck}
			base.ServerGroups = append(base.ServerGroups, g)
		}
		targets[name] = model.RouteAction{Kind: "GROUP", TargetID: g.ID}
		return nil
	}
	for _, row := range policy.rows {
		if !public(row.Value) {
			return model.Profile{}, nil, routeFailure("private_operand", row.Index, len(policy.rows))
		}
		if row.Target != "DIRECT" && row.Target != "REJECT" {
			if err := resolve(row.Target, 1, row.Index); err != nil {
				return model.Profile{}, nil, err
			}
		}
	}
	if base.Validate() != nil {
		return model.Profile{}, nil, routeFailure("group_validation", 0, len(policy.rows))
	}
	return base, targets, nil
}

func (policy *nikkiPolicy104) apply(old Staged, base model.Profile, stage string) (model.Profile, error) {
	return policy.applyChecked(old, base, stage, old.public104)
}

func (policy *nikkiPolicy104) applyChecked(old Staged, base model.Profile, stage string, public func(string) bool) (model.Profile, error) {
	base, targets, err := policy.resolveChecked(old, base, policy.selection, public)
	if err != nil {
		return model.Profile{}, err
	}
	ids, err := policy.stageLists(stage, &base)
	if err != nil {
		return model.Profile{}, routeFailure("list_staging", 0, len(policy.rows))
	}
	firstMatch, err := policy.terminalPair(targets)
	if err != nil {
		return model.Profile{}, err
	}
	candidate, err := stageNikkiPolicy104(base, policy.rows, targets, ids, firstMatch)
	if err != nil {
		return model.Profile{}, routeConversionError(err, len(policy.rows))
	}
	if err := policy.attachRouteMenu(&candidate, targets); err != nil {
		return model.Profile{}, err
	}
	return candidate, nil
}
