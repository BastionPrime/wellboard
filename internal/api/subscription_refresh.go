package api

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
	"github.com/wellboard/wellboard/internal/subscription"
)

const refreshMethod = "subscriptions.refresh"

type subscriptionRefresh struct {
	vault   store.Vault
	updater *subscription.Updater
	pending map[string]bool
}

func (m *Manager) EnableSubscriptions(v store.Vault, u *subscription.Updater) {
	m.enableURLs(v)
	m.refresh = &subscriptionRefresh{vault: v, updater: u, pending: map[string]bool{}}
}

// Only uncommitted references allocated by this manager can be removed.
func (m *Manager) pruneProxyDraft(keep model.Profile) {
	if m.refresh == nil || len(m.refresh.pending) == 0 {
		return
	}
	live := map[string]bool{}
	for _, s := range keep.Servers {
		live[s.SecretRef] = true
	}
	for ref := range m.refresh.pending {
		if !live[ref] && m.refresh.vault.DropProxySource(ref) == nil {
			delete(m.refresh.pending, ref)
		}
	}
}

func (m *Manager) refreshSubscription(ctx context.Context, sid, id string) c.Reply {
	r := m.refresh
	if r == nil || r.updater == nil || m.store == nil {
		return fault("unavailable")
	}
	allowed := func() bool {
		return m.access.Allowed(ctx, sid, refreshMethod) && m.access.Allowed(ctx, sid, "config.save")
	}
	if !allowed() {
		return fault("forbidden")
	}
	if !m.edit.TryLock() {
		return fault("busy")
	}
	active, err := m.store.Active(ctx)
	if err != nil || active.Validate() != nil {
		m.edit.Unlock()
		return fault("unavailable")
	}
	if m.base != active.Revision {
		m.adoptActive(active)
	}
	draft, sequence := m.draft, m.sequence
	editable := func() bool {
		gate, ok := m.store.(interface{ DraftEditable() bool })
		return !ok || gate.DraftEditable()
	}
	if !editable() {
		m.edit.Unlock()
		return fault("busy")
	}
	source := slices.IndexFunc(active.Subscriptions, func(s model.Subscription) bool { return s.ID == id && s.Enabled })
	if source < 0 {
		m.edit.Unlock()
		return fault("invalid")
	}
	if draft != nil && (draft.ID != active.ID || !slices.Contains(draft.Subscriptions, active.Subscriptions[source])) {
		m.edit.Unlock()
		return fault("conflict")
	}
	m.edit.Unlock()

	// Provider I/O must not hold the shared edit lock or delay rollback.
	candidate, err := r.updater.PrepareSource(ctx, r.vault, active, id)
	if ctx.Err() != nil {
		return fault("timeout")
	}
	withdrawal := withdrawalReason(err)
	if err != nil && withdrawal == "" {
		switch {
		case errors.Is(err, subscription.ErrHWIDLimit):
			return c.Reply{Error: &c.Fault{Code: "unavailable", Message: "subscription:device_limit"}}
		case errors.Is(err, subscription.ErrHWIDNotSupported):
			return c.Reply{Error: &c.Fault{Code: "unavailable", Message: "subscription:hwid_rejected"}}
		default:
			return fault("unavailable")
		}
	}
	if !allowed() {
		return fault("forbidden")
	}
	if !m.edit.TryLock() {
		return fault("busy")
	}
	defer m.edit.Unlock()
	latest, err := m.store.Active(ctx)
	if err != nil || !editable() {
		return fault("busy")
	}
	if latest.ID != active.ID || latest.Revision != active.Revision || m.draft != draft || m.sequence != sequence || m.base != active.Revision {
		return fault("conflict")
	}
	current := active
	if draft != nil {
		current = *draft
	}
	if m.sequence >= (1<<53)-1 {
		return fault("unavailable")
	}
	if withdrawal != "" {
		return m.stageSourceUpdate(ctx, current, id, nil, withdrawal, subscription.Usage{}, allowed)
	}
	reply := m.stageSourceUpdate(ctx, current, id, candidate.State.Servers, "", candidate.Usage[id], allowed)
	if reply.Error == nil {
		m.checks.recordUsage(active, id, candidate)
	}
	return reply
}

func (m *Manager) adoptActive(p model.Profile) {
	m.checks.retainUsage(p)
	m.cancelURLs()
	m.draft = nil
	m.base = p.Revision
	m.sequence = max(m.sequence, m.base)
	if m.refresh != nil {
		for _, s := range p.Servers {
			delete(m.refresh.pending, s.SecretRef)
		}
		m.pruneProxyDraft(p)
	}
}

func (m *Manager) stageSubscription(ctx context.Context, p model.Profile, source string, servers []model.Server, allowed func() bool) c.Reply {
	return m.stageSourceUpdate(ctx, p, source, servers, "", subscription.Usage{}, allowed)
}

func withdrawalReason(err error) string {
	switch {
	case errors.Is(err, subscription.ErrRevoked), errors.Is(err, subscription.ErrRemoved):
		return "revoked"
	case errors.Is(err, subscription.ErrExpired):
		return "expired"
	}
	return ""
}

func (m *Manager) stageSourceUpdate(ctx context.Context, p model.Profile, source string, servers []model.Server, withdrawal string, usage subscription.Usage, allowed func() bool) c.Reply {
	if (len(servers) == 0) != (withdrawal != "") {
		return fault("invalid")
	}
	idx := slices.IndexFunc(p.Subscriptions, func(s model.Subscription) bool { return s.ID == source && s.Enabled })
	if idx < 0 {
		return fault("invalid")
	}
	updated := p.Subscriptions[idx]
	if usage.HasExpiry {
		updated.ExpiresAt = usage.Expire
	}
	if withdrawal == "" && updated.ExpiresAt > 0 && updated.ExpiresAt <= time.Now().Unix() {
		withdrawal = "expired"
		servers = nil
	}
	updated.Unavailable = withdrawal
	stateChanged := updated != p.Subscriptions[idx]
	if stateChanged {
		p.Subscriptions = slices.Clone(p.Subscriptions)
		p.Subscriptions[idx] = updated
	}
	previous := p.Servers
	p.Servers = slices.Clone(previous)
	byID := map[string]int{}
	for i, s := range p.Servers {
		byID[s.ID] = i
	}
	fresh := map[string]bool{}
	allocated := []string{}
	published := false
	defer func() {
		if !published {
			for _, ref := range allocated {
				_ = m.refresh.vault.DropProxySource(ref)
			}
		}
	}()
	for _, server := range servers {
		if ctx.Err() != nil {
			return fault("timeout")
		}
		if server.SourceID != source || fresh[server.ID] || !model.ValidID(server.ID) || !model.ManagedProtocol(server.Type) {
			return fault("invalid")
		}
		fresh[server.ID] = true
		out := model.ProfileServer{ID: server.ID, Name: server.Name, Type: server.Type, SubscriptionID: source}
		i, existing := byID[server.ID]
		if existing {
			prior := p.Servers[i]
			if prior.SubscriptionID != source {
				return fault("conflict")
			}
			out.Disabled = prior.Disabled
			out.WanBindingID = prior.WanBindingID
			out.Name = prior.Name
			out.Tags = slices.Clone(prior.Tags)
		}
		data, e := subscription.ProxySource(server)
		if e != nil {
			return fault("invalid")
		}
		if existing {
			prior := previous[i]
			same, err := m.refresh.vault.SameProxySource(prior.SecretRef, data)
			if err != nil {
				return fault("unavailable")
			}
			if same {
				out.SecretRef = prior.SecretRef
				p.Servers[i] = out
				continue
			}
		}
		ref, e := m.refresh.vault.PutProxySource(data)
		if e != nil {
			return fault("unavailable")
		}
		allocated = append(allocated, ref)
		out.SecretRef = ref
		if existing {
			p.Servers[i] = out
		} else {
			p.Servers = append(p.Servers, out)
		}
	}
	if !extendSubscriptionGroups(&p, source, p.Servers[len(previous):]) {
		return fault("too_large")
	}
	// Keep references valid but never route to a removed provider endpoint.
	for i, s := range p.Servers {
		if s.SubscriptionID == source && !fresh[s.ID] {
			p.Servers[i].Missing = true
			p.Servers[i].SecretRef = ""
		}
	}
	if !stateChanged && sameProfileServers(previous, p.Servers) {
		if ctx.Err() != nil {
			return fault("timeout")
		}
		if !allowed() {
			return fault("forbidden")
		}
		return answer(c.Revision{Revision: p.Revision}, nil)
	}
	p.Revision = m.sequence + 1
	if p.Validate() != nil {
		return fault("invalid")
	}
	if data, e := json.Marshal(p); e != nil || len(data) > 524288 {
		return fault("too_large")
	}
	if ctx.Err() != nil {
		return fault("timeout")
	}
	if !allowed() {
		return fault("forbidden")
	}
	for _, ref := range allocated {
		m.refresh.pending[ref] = true
	}
	m.sequence = p.Revision
	m.draft = &p
	published = true
	m.pruneProxyDraft(p)
	return answer(c.Revision{Revision: p.Revision}, nil)
}

// Public JSON is not authority to claim an arbitrary local private file.
func (m *Manager) acceptProxyRefs(active, current, proposed model.Profile, importing bool) bool {
	type binding struct{ server, source, ref string }
	needed := map[binding]bool{}
	for _, server := range proposed.Servers {
		if server.SecretRef != "" {
			needed[binding{server.ID, server.SubscriptionID, server.SecretRef}] = true
		}
	}
	allow := func(p model.Profile) {
		if p.ID != proposed.ID {
			return
		}
		for _, server := range p.Servers {
			delete(needed, binding{server.ID, server.SubscriptionID, server.SecretRef})
		}
	}
	allow(active)
	allow(current)
	if len(needed) == 0 || !importing {
		return len(needed) == 0
	}
	v := m.refresh.vault
	j, err := v.Read()
	if err != nil || j.Pending || j.History[0].Revision != active.Revision {
		return false
	}
	for _, snap := range j.History[1:] {
		if snap.ID != proposed.ID {
			continue
		}
		raw, err := v.Profile(snap)
		var p model.Profile
		if err != nil || !model.StrictJSON(raw, &p) || p.ID != snap.ID || p.Revision != snap.Revision || p.Validate() != nil {
			return false
		}
		allow(p)
	}
	return len(needed) == 0
}

func extendSubscriptionGroups(p *model.Profile, source string, added []model.ProfileServer) bool {
	if len(added) == 0 {
		return true
	}
	count := 0
	for _, g := range p.ServerGroups {
		if g.SubscriptionID == source {
			count++
		}
	}
	if count == 0 {
		return true
	}
	// Each appended ID needs two quotes and a comma in every bound group.
	remaining := 524288 / count
	for _, server := range added {
		remaining -= len(server.ID) + 3
		if remaining < 0 {
			return false
		}
	}
	p.ServerGroups = slices.Clone(p.ServerGroups)
	for i, g := range p.ServerGroups {
		if g.SubscriptionID != source {
			continue
		}
		members := make(model.List[string], len(g.ServerIDs), len(g.ServerIDs)+len(added))
		copy(members, g.ServerIDs)
		for _, server := range added {
			members = append(members, server.ID)
		}
		p.ServerGroups[i].ServerIDs = members
	}
	return true
}

func subscriptionInventoryChanged(before, after []model.ProfileServer) bool {
	type identity struct {
		source, protocol, ref string
		missing               bool
	}
	known := map[string]identity{}
	for _, s := range before {
		if s.SubscriptionID != "" {
			known[s.ID] = identity{s.SubscriptionID, s.Type, s.SecretRef, s.Missing}
		}
	}
	for _, s := range after {
		if s.SubscriptionID == "" {
			continue
		}
		if prior, ok := known[s.ID]; !ok || prior != (identity{s.SubscriptionID, s.Type, s.SecretRef, s.Missing}) {
			return true
		}
		delete(known, s.ID)
	}
	return len(known) != 0
}
