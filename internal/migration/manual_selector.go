package migration

import (
	"context"
	"slices"
	"time"
)

// One install invocation owns this state. Only the authenticated selection is
// retained across the stop, never controller credentials or a plaintext profile.
type manualSelection struct {
	pid          int
	captured     *nikkiSelectionSnapshot104
	read         func() ([]nikkiSelector104, string)
	first, total int
	frozen       bool
	projection   ManualProjection
}

func (policy *nikkiPolicy104) requiredSelectors() ([]string, map[string]int) {
	positions := map[string]int{}
	var names []string
	seen := map[string]bool{}
	var visit func(string, int, int)
	visit = func(name string, pos, depth int) {
		g, ok := policy.groups[name]
		if !ok || seen[name] || depth > 16 {
			return
		}
		seen[name] = true
		if g.strategy == "select" || g.healthCheck != "" {
			names = append(names, name)
			positions[name] = pos
		}
		for _, member := range g.members {
			visit(member, pos, depth+1)
		}
	}
	for _, row := range policy.rows {
		visit(row.Target, row.Index, 1)
	}
	return names, positions
}

func (s *manualSelection) bind(root string, policy *nikkiPolicy104) error {
	if s == nil {
		return nil
	}
	names, positions := policy.requiredSelectors()
	if len(names) == 0 && s.captured == nil {
		return nil
	}
	if s.frozen {
		if s.captured == nil || s.captured.configDigest != policy.digest || len(s.captured.selectors) != len(names) {
			return routeFailure("selector_profile_changed", s.first, s.total)
		}
		for i, name := range names {
			if name != s.captured.selectors[i].name {
				return routeFailure("selector_group_changed", positions[name], len(policy.rows))
			}
		}
		if _, err := policy.selections(s.captured); err != nil {
			return routeFailure("selector_replay", s.first, s.total)
		}
		policy.selection = s.captured
		return nil
	}
	if len(names) == 0 || len(names) > 512 || s.captured != nil || s.read != nil {
		return ErrNikkiRules104
	}
	s.first, s.total = positions[names[0]], len(policy.rows)
	fail := func(c string) error { return routeFailure(c, s.first, s.total) }
	proc, err := pinSelectorProcess(s.pid)
	if err != nil {
		return fail("selector_process")
	}
	digest := policy.digest
	cfg, err := selectorSettings(digest)
	if err != nil {
		return fail("selector_config")
	}
	var explicit map[string]string
	if cfg.Profile.Store == nil || *cfg.Profile.Store {
		if !proc.ownsCache() {
			return fail("selector_cache_owner")
		}
		var selectors []string
		for _, name := range names {
			if policy.groups[name].strategy == "select" {
				selectors = append(selectors, name)
			}
		}
		if len(selectors) != 0 {
			explicit, err = readManualSelectorCache(root, selectors)
			if err != nil {
				return fail("selector_cache")
			}
		}
	}
	rejected := policy.rejectedFallbacks
	s.read = func() ([]nikkiSelector104, string) {
		if !proc.valid() {
			return nil, "selector_process_changed"
		}
		settings, err := selectorSettings(digest)
		if err != nil {
			return nil, "selector_config_changed"
		}
		if (settings.Profile.Store == nil || *settings.Profile.Store) && !proc.ownsCache() {
			return nil, "selector_cache_owner"
		}
		endpoint, ok := selectorEndpoint(settings.Endpoint)
		if !ok {
			return nil, "selector_endpoint"
		}
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		body, reason := readSelectorGroups(ctx, endpoint, settings.Secret, proc.confirmPeer)
		if reason != "" {
			return nil, reason
		}
		defer clear(body)
		current, err := decodeSelectorGroups(body, names)
		if err != nil {
			return nil, "selector_response_shape"
		}
		if _, err := selectorSettings(digest); err != nil || !proc.valid() || ctx.Err() != nil {
			return nil, "selector_source_changed"
		}
		if rejected != nil {
			observeFallbacks(body, rejected)
			rejected = nil
		}
		return current, ""
	}
	entries, reason := s.read()
	if reason != "" {
		return fail(reason)
	}
	return s.record(policy, entries, explicit)
}

func (s *manualSelection) record(policy *nikkiPolicy104, entries []nikkiSelector104, explicit map[string]string) error {
	names, positions := policy.requiredSelectors()
	if len(names) == 0 || len(entries) != len(names) || s.frozen || s.captured != nil {
		return ErrNikkiRules104
	}
	snap := &nikkiSelectionSnapshot104{configDigest: policy.digest}
	if policy.menu != nil {
		snap.menuDigest = policy.menu.digest
	}
	for i, entry := range entries {
		name := names[i]
		fail := func(c string) error { return routeFailure(c, positions[name], len(policy.rows)) }
		g := policy.groups[name]
		if entry.name != name || len(entry.all) == 0 || !slices.Equal(g.members, entry.all) {
			return fail("selector_members")
		}
		if entry.now == "" || !slices.Contains(entry.all, entry.now) {
			return fail("selector_choice")
		}
		if g.healthCheck != "" {
			if entry.kind != "Fallback" || !entry.automatic || entry.explicit != "" {
				return fail("fallback_unverified")
			}
		} else {
			if entry.kind != "Selector" || entry.automatic {
				return fail("selector_kind")
			}
			entry.explicit = explicit[name]
			if entry.explicit != "" && entry.explicit != entry.now {
				return fail("selector_cache_mismatch")
			}
			if entry.now == entry.all[0] && entry.explicit == "" {
				return fail("selector_first_unconfirmed")
			}
		}
		entry.all = slices.Clone(entry.all)
		snap.selectors = append(snap.selectors, entry)
	}
	if _, err := policy.selections(snap); err != nil {
		return ErrNikkiRules104
	}
	s.captured = snap
	policy.selection = snap
	return nil
}

func (s *manualSelection) verify() error {
	if s == nil || s.captured == nil {
		return nil
	}
	if s.frozen || s.read == nil {
		return ErrNikkiRules104
	}
	current, reason := s.read()
	if reason != "" {
		return routeFailure(reason, s.first, s.total)
	}
	if len(current) != len(s.captured.selectors) {
		return routeFailure("selector_count_changed", s.first, s.total)
	}
	for i, entry := range current {
		want := s.captured.selectors[i]
		if entry.name != want.name || entry.kind != want.kind || entry.automatic != want.automatic || entry.udpKnown != want.udpKnown || entry.udp != want.udp || !slices.Equal(entry.all, want.all) || entry.now != want.now {
			return routeFailure("selector_changed", s.first, s.total)
		}
	}
	return nil
}
