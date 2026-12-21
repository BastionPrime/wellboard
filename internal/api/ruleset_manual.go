package api

import (
	"context"
	"slices"

	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/sources"
)

const ruleRefreshMethod = "rulesets.refresh"

func (m *Manager) manualRuleSet(ctx context.Context, sid string, r c.Request) c.Reply {
	loader, cleanup := privateRuleCache()
	defer cleanup()
	if loader.Dir == "" {
		return fault("unavailable")
	}
	return m.manualRuleSetWith(ctx, sid, r, loader)
}

func (m *Manager) manualRuleSetWith(ctx context.Context, sid string, r c.Request, loader sources.Loader) c.Reply {
	allowed := func() bool {
		for _, method := range []string{ruleRefreshMethod, "config.get", "config.save", "config.apply", "tasks.get"} {
			if !m.access.Allowed(ctx, sid, method) {
				return false
			}
		}
		return true
	}
	if !allowed() {
		return fault("forbidden")
	}
	if m.urls == nil || m.store == nil {
		return fault("unavailable")
	}
	p, err := m.store.Active(ctx)
	if err != nil || p.Validate() != nil {
		return fault("unavailable")
	}
	if p.Revision != r.Revision {
		return fault("conflict")
	}
	idx := slices.IndexFunc(p.RuleSources, func(s model.RuleSource) bool { return s.ID == r.ID })
	if idx < 0 {
		return fault("invalid")
	}
	binding, err := m.urls.vault.RuleOrigin(p.ID, p.RuleSources[idx])
	if err != nil {
		return fault("invalid")
	}
	source := sources.Source{ID: binding.Source, Kind: binding.Kind, Format: "yaml", URL: binding.URL, MaxDownload: 1 << 20, MaxExpanded: 1 << 20}
	version, result := m.refreshBoundRuleSet(ctx, loader, source, p.ID, binding.Ref, sources.RuleSetVersion{}, p.Revision, allowed)
	if version.Path != "" {
		_ = loader.RetireRuleSetCache(version)
	}
	if ctx.Err() != nil {
		return fault("timeout")
	}
	switch result {
	case "updated":
		return answer(c.Revision{Revision: p.Revision + 1}, nil)
	case "unchanged":
		return answer(c.Revision{Revision: p.Revision}, nil)
	case "deferred":
		return fault("conflict")
	case "invalid", "forbidden":
		return fault(result)
	default:
		return fault("unavailable")
	}
}
