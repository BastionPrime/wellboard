package api

import (
	"context"
	"os"
	"time"

	"github.com/wellboard/wellboard/internal/scheduler"
	"github.com/wellboard/wellboard/internal/sources"
	"github.com/wellboard/wellboard/internal/store"
)

type ruleScheduleKey struct {
	profile, source, kind, origin string
	interval                      int
}

type ruleScheduleBinding struct {
	ref, digest string
}

type ruleScheduleEntry struct {
	next    time.Time
	binding ruleScheduleBinding
	version sources.RuleSetVersion
}

type ruleQueue map[ruleScheduleKey]ruleScheduleEntry

func (q ruleQueue) clear(loader sources.Loader) {
	for key, entry := range q {
		_ = loader.RetireRuleSetCache(entry.version)
		delete(q, key)
	}
}

func (m *Manager) runDueRuleSet(ctx context.Context, loader sources.Loader, q ruleQueue, now time.Time) string {
	st, ok := m.store.(ruleSetStore)
	if !ok || m.urls == nil || ctx.Err() != nil || !m.edit.TryLock() {
		return "deferred"
	}
	if m.draft != nil || m.urls.pending != nil || !st.DraftEditable() {
		m.edit.Unlock()
		return "deferred"
	}
	active, err := m.store.Active(ctx)
	v := m.urls.vault
	m.edit.Unlock()
	if err != nil || active.Validate() != nil {
		return "deferred"
	}
	journal, err := v.Read()
	if err != nil || journal.Pending || journal.History[0].ID != active.ID || journal.History[0].Revision != active.Revision {
		return "deferred"
	}
	confirmed := journal.History[0]
	live := map[ruleScheduleKey]bool{}
	var selected ruleScheduleKey
	var binding store.RuleOrigin
	for _, src := range active.RuleSources {
		origin, err := v.RuleOrigin(active.ID, src)
		if err != nil || origin.Interval == 0 || confirmed.Sources[src.ID] == "" {
			continue
		}
		key := ruleScheduleKey{active.ID, src.ID, src.Kind, store.Digest([]byte(origin.URL)), origin.Interval}
		live[key] = true
		entry, exists := q[key]
		if !exists {
			entry.next = now.Add(time.Duration(origin.Interval) * time.Second)
		}
		current := ruleScheduleBinding{src.URLRef, confirmed.Sources[src.ID]}
		if entry.binding != current {
			_ = loader.RetireRuleSetCache(entry.version)
			entry.version = sources.RuleSetVersion{}
			entry.binding = current
		}
		q[key] = entry
		if !entry.next.After(now) && (selected.source == "" || entry.next.Before(q[selected].next)) {
			selected = key
			binding = origin
		}
	}
	for key, entry := range q {
		if !live[key] {
			_ = loader.RetireRuleSetCache(entry.version)
			delete(q, key)
		}
	}
	if selected.source == "" {
		return "idle"
	}
	entry := q[selected]
	plan := scheduler.Schedule{Enabled: true, Automatic: true, Interval: time.Duration(binding.Interval) * time.Second}
	due, err := plan.Next(now)
	if err != nil {
		return "invalid"
	}
	source := sources.Source{ID: binding.Source, Kind: binding.Kind, Format: "yaml", URL: binding.URL, MaxDownload: 1 << 20, MaxExpanded: 1 << 20}
	version, result := m.refreshRuleSet(ctx, loader, source, binding.Profile, binding.Ref, entry.version)
	if result == "deferred" {
		due = now.Add(scheduler.MinInterval)
	}
	entry.next, entry.version = due, version
	if result == "updated" {
		if current, ok := m.ruleScheduleSuccessor(ctx, st, v, binding, active.Revision+1); ok {
			entry.binding = current
		} else {
			_ = loader.RetireRuleSetCache(version)
			entry.version = sources.RuleSetVersion{}
		}
	}
	q[selected] = entry
	return result
}

// Only carry the cache forward to the exact successor of the observed revision.
func (m *Manager) ruleScheduleSuccessor(ctx context.Context, st ruleSetStore, v store.Vault, previous store.RuleOrigin, revision uint64) (ruleScheduleBinding, bool) {
	if !m.edit.TryLock() {
		return ruleScheduleBinding{}, false
	}
	defer m.edit.Unlock()
	p, err := m.store.Active(ctx)
	if err != nil || p.ID != previous.Profile || p.Revision != revision || !st.DraftEditable() {
		return ruleScheduleBinding{}, false
	}
	j, err := v.Read()
	if err != nil || j.Pending {
		return ruleScheduleBinding{}, false
	}
	snap := j.History[0]
	digest := snap.Sources[previous.Source]
	if snap.ID != p.ID || snap.Revision != revision || snap.Reason != "ruleset_refresh" || snap.Initiator != "scheduler" || digest == "" {
		return ruleScheduleBinding{}, false
	}
	for _, src := range p.RuleSources {
		if src.ID == previous.Source && src.Kind == previous.Kind && src.URLRef != previous.Ref {
			want := previous
			want.Ref = src.URLRef
			origin, err := v.RuleOrigin(p.ID, src)
			if err == nil && origin == want {
				return ruleScheduleBinding{src.URLRef, digest}, true
			}
		}
	}
	return ruleScheduleBinding{}, false
}

func privateRuleCache() (sources.Loader, func()) {
	dir, err := os.MkdirTemp("/tmp", "wellboard-lists-")
	if err != nil {
		return sources.Loader{}, func() {}
	}
	return sources.Loader{Dir: dir}, func() { _ = os.Remove(dir) }
}
