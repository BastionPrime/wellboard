package api

import (
	"context"
	"slices"
	"time"

	"github.com/wellboard/wellboard/internal/model"
)

// Expiry must not queue behind a slow provider or require an HTTP refresh.
func (m *Manager) watchExpiry(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.ExpireSubscriptions(ctx, time.Now())
		}
	}
}

func expireProfile(p model.Profile, now time.Time) (model.Profile, bool) {
	expired := map[string]bool{}
	for i, sub := range p.Subscriptions {
		if sub.ExpiresAt <= 0 || sub.ExpiresAt > now.Unix() || sub.Unavailable != "" {
			continue
		}
		if len(expired) == 0 {
			p.Subscriptions = slices.Clone(p.Subscriptions)
		}
		p.Subscriptions[i].Unavailable = "expired"
		expired[sub.ID] = true
	}
	if len(expired) == 0 {
		return p, false
	}
	p.Servers = slices.Clone(p.Servers)
	for i, server := range p.Servers {
		if expired[server.SubscriptionID] {
			p.Servers[i].Missing = true
			p.Servers[i].SecretRef = ""
		}
	}
	return p, true
}

func (m *Manager) ExpireSubscriptions(ctx context.Context, now time.Time) string {
	st, ok := m.store.(scheduledStore)
	if !ok || m.refresh == nil || ctx.Err() != nil || !m.edit.TryLock() {
		return "deferred"
	}
	defer m.edit.Unlock()
	if !st.DraftEditable() {
		return "deferred"
	}
	active, err := m.store.Active(ctx)
	if err != nil || active.Validate() != nil {
		return "deferred"
	}
	if active.Revision != m.base {
		m.adoptActive(active)
	}
	if m.draft != nil || m.urls.pending != nil {
		return "deferred"
	}
	candidate, changed := expireProfile(active, now)
	if !changed {
		return "idle"
	}
	candidate.Revision = active.Revision + 1
	if candidate.Validate() != nil {
		return "invalid"
	}
	private := &Manager{draft: &candidate}
	return m.publishScheduled(ctx, st, active, private, "expired")
}
