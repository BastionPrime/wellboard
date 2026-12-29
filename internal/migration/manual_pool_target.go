package migration

import (
	"encoding/json"
	"maps"
	"path/filepath"
	"slices"
	"unicode/utf8"

	bolt "github.com/metacubex/bbolt"
	"github.com/wellboard/wellboard/internal/generator"
	"github.com/wellboard/wellboard/internal/model"
)

type manualPoolTarget struct {
	policy    *nikkiPolicy104
	group     string
	selectors []string
	saved     map[string]string
}

// A cleared Fallback has an empty value, distinct from an absent key.
func poolChoices(root string) (map[string]string, error) {
	values := make(map[string]string)
	_, err := inspectSelectorCopy(root, nil, func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte("selected"))
		if b == nil {
			return ErrNikkiRules104
		}
		return b.ForEach(func(k, v []byte) error {
			if len(k) == 0 || len(k) > 1024 || v == nil || len(v) > 1024 || !utf8.Valid(k) || !utf8.Valid(v) || len(values) >= 4096 {
				return ErrNikkiRules104
			}
			values[string(k)] = string(v)
			return nil
		})
	})
	if err != nil || len(values) == 0 {
		return nil, ErrNikkiRules104
	}
	return values, nil
}

func preparedPool(root string, feeds NikkiSources104, rule, members int) (*manualPoolTarget, error) {
	sources := filepath.Join(filepath.Dir(root), "candidate-sources")
	if _, err := stageManualSources(root, sources, feeds); err != nil {
		return nil, err
	}
	profile, ids, err := manualCandidateSources(sources)
	if err != nil {
		return nil, err
	}
	servers, err := readManualCache(root, feeds, ids)
	if err != nil || !manualNamesSafe(profile, servers) {
		return nil, ErrSnapshot
	}
	p, err := manualRoutePolicy(root)
	if err != nil || p.bindRouteMenu(feeds, ids, servers) != nil || p.menu == nil || p.menu.digest == "" || len(p.rows) < 2 {
		return nil, ErrNikkiRules104
	}
	menu := p.menu
	row := p.rows[len(p.rows)-2]
	pool := p.groups[menu.pool]
	if row.Index != rule || row.Type != "MATCH" || row.Target != menu.parent || pool.strategy != "fallback" ||
		pool.healthCheck != model.HealthCheckHTTPS204 || len(pool.members) != members || members < 2 || members > 64 {
		return nil, ErrNikkiRules104
	}
	for _, name := range pool.members {
		if udp, known := terminalUDP(p.servers[name]); !known || !udp {
			return nil, ErrNikkiRules104
		}
	}
	saved, err := poolChoices(root)
	if err != nil || saved[menu.parent] != menu.pool {
		return nil, ErrNikkiRules104
	}
	if fixed, ok := saved[menu.pool]; !ok || !validPoolSelectionName(menu.pool) || fixed != "" && (!validPoolMember(fixed) || !slices.Contains(pool.members, fixed)) {
		return nil, ErrNikkiRules104
	}
	t := &manualPoolTarget{policy: p, group: menu.pool, saved: saved}
	names, _ := p.requiredSelectors()
	for _, name := range names {
		if name != menu.pool {
			g := p.groups[name]
			if g.strategy != "select" || saved[name] == "" || !slices.Contains(g.members, saved[name]) {
				return nil, ErrNikkiRules104
			}
			t.selectors = append(t.selectors, name)
		}
	}
	if len(t.selectors)+1 != len(names) || len(names) > 512 || !slices.Contains(t.selectors, menu.parent) || !slices.Contains(t.selectors, menu.manual) || !slices.Contains(t.selectors, menu.file) {
		return nil, ErrNikkiRules104
	}
	return t, nil
}

type poolReading struct {
	now       string
	automatic bool
}

func (t *manualPoolTarget) match(raw []byte, live map[string]string) (poolReading, error) {
	var empty poolReading
	fixed, exists := live[t.group]
	if !exists || fixed != "" && fixed != t.saved[t.group] {
		return empty, ErrManualCacheChanged
	}
	want := maps.Clone(t.saved)
	want[t.group] = fixed
	if !maps.Equal(live, want) {
		return empty, ErrManualCacheChanged
	}
	choices, err := decodeSelectorGroups(raw, t.selectors)
	if err != nil || len(choices) != len(t.selectors) {
		return empty, ErrNikkiRules104
	}
	for _, e := range choices {
		if e.kind != "Selector" || !e.udpKnown || !e.udp || e.now != want[e.name] || !slices.Equal(e.all, t.policy.groups[e.name].members) {
			return empty, ErrNikkiRules104
		}
	}
	outer, ok := selectorFields(raw)
	var rows []json.RawMessage
	if !ok || json.Unmarshal(outer["proxies"], &rows) != nil {
		return empty, ErrNikkiRules104
	}
	var found poolReading
	for _, row := range rows {
		fields, valid := selectorFields(row)
		var name string
		if !valid || json.Unmarshal(fields["name"], &name) != nil {
			return empty, ErrNikkiRules104
		}
		if name != t.group {
			continue
		}
		var mode *string
		var kind, now, url, expected string
		var all []string
		var udp bool
		if found.now != "" || json.Unmarshal(fields["type"], &kind) != nil || kind != "Fallback" ||
			json.Unmarshal(fields["fixed"], &mode) != nil || mode == nil || *mode != fixed ||
			json.Unmarshal(fields["all"], &all) != nil || !slices.Equal(all, t.policy.groups[t.group].members) ||
			json.Unmarshal(fields["now"], &now) != nil || !slices.Contains(all, now) || fixed != "" && fixed != now ||
			json.Unmarshal(fields["testUrl"], &url) != nil || url != generator.HealthCheckURL ||
			json.Unmarshal(fields["expectedStatus"], &expected) != nil || expected != "*" ||
			json.Unmarshal(fields["udp"], &udp) != nil || !udp {
			return empty, ErrNikkiRules104
		}
		found = poolReading{now: now, automatic: fixed == ""}
	}
	if found.now == "" {
		return empty, ErrNikkiRules104
	}
	return found, nil
}
