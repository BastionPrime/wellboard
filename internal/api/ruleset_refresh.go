package api

import (
	"context"
	"slices"
	"time"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/sources"
	"github.com/wellboard/wellboard/internal/store"
)

type ruleSetStore interface {
	DraftEditable() bool
	CommitRuleSet(context.Context, uint64, model.Profile, string, string, bool, func() bool) (model.ApplyTransaction, error)
}

// Only a trusted source configuration may supply the URL and the cache path.
func (m *Manager) refreshRuleSet(ctx context.Context, loader sources.Loader, src sources.Source, profileID, ref string, old sources.RuleSetVersion) (sources.RuleSetVersion, string) {
	return m.refreshBoundRuleSet(ctx, loader, src, profileID, ref, old, 0, nil)
}

func (m *Manager) refreshBoundRuleSet(ctx context.Context, loader sources.Loader, src sources.Source, profileID, ref string, old sources.RuleSetVersion, revision uint64, authorize func() bool) (sources.RuleSetVersion, string) {
	manual := authorize != nil
	allowed := func() bool { return ctx.Err() == nil && (!manual || authorize()) }
	if !allowed() {
		return old, "forbidden"
	}
	st, ok := m.store.(ruleSetStore)
	if !ok || m.urls == nil || ctx.Err() != nil || !m.edit.TryLock() {
		return old, "deferred"
	}
	ready := func() bool { return ctx.Err() == nil && st.DraftEditable() && m.draft == nil && m.urls.pending == nil }
	active, err := m.store.Active(ctx)
	if err != nil || !ready() || active.Validate() != nil || active.ID != profileID || manual && active.Revision != revision {
		m.edit.Unlock()
		return old, "deferred"
	}
	idx := slices.IndexFunc(active.RuleSources, func(s model.RuleSource) bool { return s.ID == src.ID && s.Kind == src.Kind && s.URLRef == ref })
	if idx < 0 {
		m.edit.Unlock()
		return old, "invalid"
	}
	if m.base != active.Revision {
		m.adoptActive(active)
	}
	seq := m.sequence
	v := m.urls.vault
	origin, bindingErr := v.RuleOrigin(profileID, active.RuleSources[idx])
	if bindingErr != nil || origin.URL != src.URL {
		m.edit.Unlock()
		return old, "invalid"
	}
	m.edit.Unlock()
	fetch, stop := context.WithTimeout(ctx, 75*time.Second)
	candidate, data, err := loader.StageRuleSet(fetch, src, old)
	stop()
	if err != nil {
		return old, "fetch_failed"
	}
	keep := false
	defer func() {
		if candidate.Path == old.Path {
			return
		}
		discard := candidate
		if keep {
			discard = old
		}
		_ = loader.RetireRuleSetCache(discard)
	}()
	if !m.edit.TryLock() {
		return old, "deferred"
	}
	defer m.edit.Unlock()
	latest, err := m.store.Active(ctx)
	if err != nil || !ready() || m.sequence != seq || m.base != active.Revision || latest.Revision != active.Revision || latest.ID != active.ID || !slices.Equal(latest.RuleSources, active.RuleSources) {
		return old, "deferred"
	}
	j, err := v.Read()
	if err != nil || j.Pending || j.History[0].ID != active.ID || j.History[0].Revision != active.Revision || j.History[0].Sources[src.ID] == "" {
		return old, "recovery"
	}
	again, bindingErr := v.RuleOrigin(profileID, latest.RuleSources[idx])
	if bindingErr != nil || again != origin {
		return old, "deferred"
	}
	if !allowed() {
		return old, "forbidden"
	}
	digest := store.Digest(data)
	if j.History[0].Sources[src.ID] == digest {
		if v.Check(j.History[:1]) != nil {
			return old, "recovery"
		}
		keep = true
		return candidate, "unchanged"
	}
	next := active
	next.RuleSources = slices.Clone(active.RuleSources)
	next.Revision++
	newRef, err := v.PutRuleSet(data)
	if err != nil {
		return old, "stage_failed"
	}
	origin.Ref = newRef
	if err := v.SaveRuleOrigin(origin); err != nil {
		_ = v.DropRuleSet(newRef, digest)
		return old, "stage_failed"
	}
	next.RuleSources[idx].URLRef = newRef
	commit, cancel := context.WithTimeout(ctx, 10*time.Second)
	_, commitErr := st.CommitRuleSet(commit, active.Revision, next, src.ID, digest, manual, allowed)
	cancel()
	read, finish := context.WithTimeout(context.Background(), 3*time.Second)
	defer finish()
	current, err := m.store.Active(read)
	if err != nil || current.Validate() != nil || current.ID != active.ID || !st.DraftEditable() {
		return old, "recovery"
	}
	j, err = v.Read()
	if err != nil || j.Pending || j.History[0].Revision != current.Revision || j.History[0].ID != current.ID {
		return old, "recovery"
	}
	m.adoptActive(current)
	if commitErr != nil || current.Revision != next.Revision || !slices.Equal(current.RuleSources, next.RuleSources) || j.History[0].Sources[src.ID] != digest {
		if !slices.ContainsFunc(current.RuleSources, func(s model.RuleSource) bool { return s.URLRef == newRef }) && v.DropRuleSet(newRef, digest) != nil {
			return old, "recovery"
		}
		if !allowed() {
			return old, "forbidden"
		}
		return old, "apply_failed"
	}
	keep = true
	return candidate, "updated"
}
