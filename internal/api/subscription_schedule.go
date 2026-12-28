package api

import (
	"context"
	"slices"
	"time"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/scheduler"
	"github.com/wellboard/wellboard/internal/subscription"
)

type scheduledStore interface {
	DraftEditable() bool
	CommitScheduled(context.Context, uint64, model.Profile) (model.ApplyTransaction, error)
}

type scheduleKey struct {
	profile, id, ref string
	minutes          uint16
}

type subscriptionQueue map[scheduleKey]time.Time

func (m *Manager) RunSubscriptionSchedule(ctx context.Context) {
	if m.refresh == nil || m.refresh.updater == nil {
		return
	}
	if _, ok := m.store.(scheduledStore); !ok {
		return
	}
	go m.watchExpiry(ctx)
	next := subscriptionQueue{}
	lists := ruleQueue{}
	loader, cleanup := privateRuleCache()
	defer func() {
		lists.clear(loader)
		cleanup()
	}()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	listFirst := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			if loader.Dir == "" {
				loader, cleanup = privateRuleCache()
			}
			now := time.Now()
			if listFirst && loader.Dir != "" {
				if m.runDueRuleSet(ctx, loader, lists, now) == "idle" {
					m.runDueSubscription(ctx, next, now)
				}
			} else if m.runDueSubscription(ctx, next, now) == "idle" && loader.Dir != "" {
				m.runDueRuleSet(ctx, loader, lists, now)
			}
			listFirst = !listFirst
			timer.Reset(10 * time.Second)
		}
	}
}

// A single worker owns next. Stagger due sources; never wait for the provider
// with the interactive edit lock held.
func (m *Manager) runDueSubscription(ctx context.Context, next subscriptionQueue, now time.Time) (result string) {
	st, ok := m.store.(scheduledStore)
	if !ok || ctx.Err() != nil || !m.edit.TryLock() {
		return "deferred"
	}
	active, err := m.store.Active(ctx)
	if err != nil || active.Validate() != nil || !st.DraftEditable() {
		m.edit.Unlock()
		return "deferred"
	}
	if active.Revision != m.base {
		m.adoptActive(active)
	}
	if m.draft != nil || m.urls.pending != nil {
		m.edit.Unlock()
		return "deferred"
	}
	seq := m.sequence
	m.edit.Unlock()
	live := make(map[scheduleKey]bool)
	var chosen scheduleKey
	for _, sub := range active.Subscriptions {
		if !sub.Enabled || sub.AutoMinutes == 0 {
			continue
		}
		key := scheduleKey{active.ID, sub.ID, sub.URLRef, sub.AutoMinutes}
		live[key] = true
		if !next[key].After(now) && (chosen.id == "" || next[key].Before(next[chosen])) {
			chosen = key
		}
	}
	for key := range next {
		if !live[key] {
			delete(next, key)
		}
	}
	m.checks.retain(live)
	if chosen.id == "" {
		return "idle"
	}
	interval := scheduler.Schedule{Enabled: true, Automatic: true, Interval: time.Duration(chosen.minutes) * time.Minute}
	due, err := interval.Next(now)
	if err != nil {
		return "invalid"
	}
	next[chosen] = due
	m.checks.record(chosen, now, due, "running")
	defer func() {
		if result == "deferred" {
			due = now.Add(scheduler.MinInterval)
			next[chosen] = due
		}
		m.checks.record(chosen, now, due, result)
	}()
	fetch, cancel := context.WithTimeout(ctx, 75*time.Second)
	candidate, err := m.refresh.updater.PrepareSource(fetch, m.refresh.vault, active, chosen.id)
	cancel()
	withdrawal := withdrawalReason(err)
	if ctx.Err() != nil || (withdrawal == "" && (err != nil || candidate == nil)) {
		return scheduleError(err)
	}
	if !m.edit.TryLock() {
		return "deferred"
	}
	defer m.edit.Unlock()
	latest, err := m.store.Active(ctx)
	if err != nil || !st.DraftEditable() || m.draft != nil || m.urls.pending != nil || m.sequence != seq || m.base != active.Revision || latest.ID != active.ID || latest.Revision != active.Revision || !slices.Equal(latest.Subscriptions, active.Subscriptions) {
		return "deferred"
	}
	private := &Manager{sequence: active.Revision}
	private.EnableSubscriptions(m.refresh.vault, m.refresh.updater)
	var servers []model.Server
	var usage subscription.Usage
	if withdrawal == "" {
		usage = candidate.Usage[chosen.id]
		if !usage.HasExpiry {
			for _, sub := range active.Subscriptions {
				if sub.ID == chosen.id && sub.ExpiresAt > 0 && sub.ExpiresAt <= now.Unix() {
					withdrawal = "expired"
				}
			}
		}
	}
	if withdrawal == "" {
		servers = candidate.State.Servers
	}
	reply := private.stageSourceUpdate(ctx, active, chosen.id, servers, withdrawal, usage, func() bool { return ctx.Err() == nil })
	if reply.Error != nil {
		return "invalid"
	}
	m.checks.recordUsage(active, chosen.id, candidate)
	if private.draft == nil {
		if withdrawal != "" {
			return withdrawal
		}
		return "unchanged"
	}
	return m.publishScheduled(ctx, st, active, private, withdrawal)
}

func (m *Manager) publishScheduled(ctx context.Context, st scheduledStore, active model.Profile, private *Manager, withdrawal string) string {
	commit, stop := context.WithTimeout(ctx, 10*time.Second)
	_, commitErr := st.CommitScheduled(commit, active.Revision, *private.draft)
	stop()
	// Even a failed return can follow a durable commit. Only free staged files
	// after the journal is readable, settled and the live revision is known.
	read, finish := context.WithTimeout(context.Background(), 3*time.Second)
	defer finish()
	current, err := m.store.Active(read)
	if err != nil || !st.DraftEditable() || current.Validate() != nil || current.ID != active.ID {
		return "recovery"
	}
	private.pruneProxyDraft(current)
	m.adoptActive(current)
	if commitErr != nil || current.Revision != active.Revision+1 || !slices.Equal(current.Subscriptions, private.draft.Subscriptions) || !sameProfileServers(current.Servers, private.draft.Servers) || !sameServerGroups(current.ServerGroups, private.draft.ServerGroups) {
		return "apply_failed"
	}
	if withdrawal != "" {
		return withdrawal
	}
	return "updated"
}

func sameProfileServers(a, b []model.ProfileServer) bool {
	return slices.EqualFunc(a, b, func(x, y model.ProfileServer) bool {
		return x.ID == y.ID && x.Name == y.Name && x.Type == y.Type && x.SubscriptionID == y.SubscriptionID &&
			x.SecretRef == y.SecretRef && x.WanBindingID == y.WanBindingID && x.Disabled == y.Disabled && x.Missing == y.Missing && slices.Equal(x.Tags, y.Tags)
	})
}

func sameServerGroups(a, b []model.ServerGroup) bool {
	return slices.EqualFunc(a, b, func(x, y model.ServerGroup) bool {
		return x.ID == y.ID && x.Name == y.Name && x.Strategy == y.Strategy && x.SubscriptionID == y.SubscriptionID && x.SelectedID == y.SelectedID && x.Tag == y.Tag &&
			x.HealthCheck == y.HealthCheck && slices.Equal(x.ServerIDs, y.ServerIDs)
	})
}
