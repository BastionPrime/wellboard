package migration

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
	"github.com/wellboard/wellboard/internal/subscription"
)

type manualFileSelector struct {
	section, prefix string
}

type manualRouteMenu struct {
	parent, pool, manual, file string
	sourceID, digest           string
	ids, definitions           []string
}

func manualSection(section string) bool {
	return len(section) > 0 && len(section) <= 128 && strings.Trim(section, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_") == ""
}

func parseManualFileSelector(value any, extra map[string]any) (manualFileSelector, bool) {
	for key := range extra {
		if key != "hidden" && key != "icon" {
			return manualFileSelector{}, false
		}
	}
	provider, _ := value.(map[string]any)
	path, _ := provider["path"].(string)
	override, _ := provider["override"].(map[string]any)
	prefix, _ := override["additional-prefix"].(string)
	if len(provider) != 3 || provider["type"] != "file" || len(override) != 1 ||
		strings.TrimSpace(prefix) == "" || len(prefix) > 256 || !utf8.ValidString(prefix) ||
		strings.IndexFunc(prefix, unicode.IsControl) >= 0 || strings.ContainsAny(prefix, ",/\\") {
		return manualFileSelector{}, false
	}
	for _, dir := range []string{"/etc/nikki/subscriptions/", "../subscriptions/"} {
		name, ok := strings.CutPrefix(path, dir)
		section, yaml := strings.CutSuffix(name, ".yaml")
		if ok && yaml && manualSection(section) {
			return manualFileSelector{section: section, prefix: prefix}, true
		}
	}
	return manualFileSelector{}, false
}

// IDs are allocated afresh when the stopped configuration is staged again.
// Compare the ordered proxy definitions independently of those local IDs.
func menuDefinition(s model.Server) string {
	s.ID = "member"
	raw, err := subscription.ProxySource(s)
	if err != nil {
		return ""
	}
	defer clear(raw)
	return store.Digest(raw)
}

func (p *nikkiPolicy104) bindRouteMenu(feeds NikkiSources104, ids map[string]string, servers map[string][]model.Server) error {
	n := len(p.rows)
	if n < 2 || p.rows[n-2].Type != "MATCH" || p.rows[n-1].Type != "MATCH" {
		return nil
	}
	fail := func(reason string) error { return routeFailure(reason, n-1, n) }
	parent := p.rows[n-2].Target
	g := p.groups[parent]
	if p.menu != nil || g.strategy != "select" || len(g.members) != 4 {
		return fail("selector_menu_shape")
	}
	m := &manualRouteMenu{parent: parent}
	for _, name := range g.members {
		child := p.groups[name]
		switch {
		case name == "DIRECT":
		case child.healthCheck == model.HealthCheckHTTPS204:
			m.pool = name
		case child.strategy == "select" && name != parent:
			m.manual = name
		case p.skipped[name] == "group_dynamic" && p.fileSelectors[name].section != "":
			m.file = name
		default:
			return fail("selector_menu_variant")
		}
	}
	if m.pool == "" || m.manual == "" || m.file == "" || !slices.Contains(g.members, "DIRECT") {
		return fail("selector_menu_shape")
	}
	for i, row := range p.rows {
		if i != n-2 && row.Target == parent {
			return fail("selector_menu_reused")
		}
	}
	for _, member := range p.groups[m.manual].members {
		udp, known := terminalUDP(p.servers[member])
		if !known || !udp || !slices.Contains(p.groups[m.pool].members, member) {
			return fail("selector_manual_member")
		}
	}
	// The path is only a key into the already verified offline inventory.
	file := p.fileSelectors[m.file]
	var source string
	for _, url := range feeds.urls {
		for _, section := range feeds.sections[url] {
			if section != file.section {
				continue
			}
			if source != "" || !model.ValidSubscriptionURL(url) || !model.ValidID(ids[url]) {
				return fail("selector_menu_source")
			}
			source, m.sourceID = url, ids[url]
		}
	}
	list := servers[m.sourceID]
	if source == "" || len(list) == 0 || len(list) > 4096 {
		return fail("selector_menu_source")
	}
	seen := map[string]bool{"DIRECT": true, "REJECT": true, "REJECT-DROP": true, "PASS": true, "COMPATIBLE": true, "GLOBAL": true}
	for _, set := range servers {
		for _, server := range set {
			seen[server.Name] = true
		}
	}
	members := make([]string, 0, len(list))
	for _, s := range list {
		alias := file.prefix + s.Name
		_, group := p.groups[alias]
		if seen[alias] || group || p.servers[alias] != nil || p.skipped[alias] != "" || strings.IndexFunc(alias, unicode.IsControl) >= 0 {
			return fail("selector_menu_alias")
		}
		seen[alias] = true
		udp, known := terminalUDP(s.Raw)
		if s.SourceID != m.sourceID || !model.ValidID(s.ID) || s.Name == "" || s.Raw["name"] != s.Name || s.Stale || s.Pinned || s.Disabled || !known || !udp {
			return fail("selector_menu_member")
		}
		definition := menuDefinition(s)
		if definition == "" {
			return fail("selector_menu_member")
		}
		members = append(members, alias)
		m.ids = append(m.ids, s.ID)
		m.definitions = append(m.definitions, definition)
	}
	m.digest = store.Digest([]byte(store.Digest([]byte(source)) + strings.Join(m.definitions, "")))
	p.groups[m.file] = nikkiGroup104{strategy: "select", members: members}
	delete(p.skipped, m.file)
	p.menu = m
	return nil
}

func (p *nikkiPolicy104) menuEvidence(snapshot *nikkiSelectionSnapshot104) bool {
	m := p.menu
	if m == nil {
		return snapshot.menuDigest == ""
	}
	if snapshot.menuDigest != m.digest || m.digest == "" {
		return false
	}
	confirmed := 0
	for _, e := range snapshot.selectors {
		switch e.name {
		case m.parent, m.manual, m.file:
			if e.explicit != e.now || !e.udpKnown || !e.udp || e.name == m.parent && e.now != m.pool {
				return false
			}
			confirmed++
		}
	}
	return confirmed == 3
}

func (p *nikkiPolicy104) fileGroup(old Staged, base model.Profile, choice string) (model.ServerGroup, bool) {
	m := p.menu
	members := p.groups[m.file].members
	index := slices.Index(members, choice)
	if index < 0 || len(members) != len(m.ids) || len(m.ids) != len(m.definitions) {
		return model.ServerGroup{}, false
	}
	j := 0
	for i, s := range base.Servers {
		if s.SubscriptionID != m.sourceID {
			continue
		}
		if j >= len(m.ids) || i >= len(old.State.Servers) || s.ID != m.ids[j] || s.Disabled || s.Missing ||
			p.fileSelectors[m.file].prefix+s.Name != members[j] {
			return model.ServerGroup{}, false
		}
		server := old.State.Servers[i]
		if server.ID != s.ID || server.Name != s.Name || server.Type != s.Type || server.SourceID != m.sourceID ||
			menuDefinition(server) != m.definitions[j] {
			return model.ServerGroup{}, false
		}
		j++
	}
	if j != len(m.ids) {
		return model.ServerGroup{}, false
	}
	return model.ServerGroup{ID: "nikki_group_" + store.Digest([]byte(m.file))[:24], Name: m.file, Strategy: "select",
		SubscriptionID: m.sourceID, ServerIDs: slices.Clone(m.ids), SelectedID: m.ids[index]}, true
}

func (p *nikkiPolicy104) attachRouteMenu(candidate *model.Profile, targets map[string]model.RouteAction) error {
	m := p.menu
	if m == nil {
		return nil
	}
	n := len(p.rows)
	fail := func() error { return routeFailure("selector_menu_binding", n-1, n) }
	if len(candidate.Rules) != n-1 || p.projection.FirstMatch != "tcp_udp" || p.projection.SelectedBranches != 1 || p.projection.InactiveChoices != 3 {
		return fail()
	}
	rule := &candidate.Rules[n-2]
	if rule.Priority != n-1 || rule.Action != targets[m.pool] || rule.Failure.Kind != "BLOCK" {
		return fail()
	}
	for _, name := range p.groups[m.parent].members {
		action := targets[name]
		if name == "DIRECT" {
			action = model.RouteAction{Kind: "DIRECT"}
		} else if action.Kind != "GROUP" {
			return fail()
		}
		rule.ActionChoices = append(rule.ActionChoices, action)
	}
	if candidate.Validate() != nil {
		return fail()
	}
	p.projection.PreservedChoices = len(rule.ActionChoices)
	return nil
}
