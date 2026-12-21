package api

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"unicode"

	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
)

const addMethod = "subscriptions.add"
const replaceMethod = "subscriptions.replace"

type subscriptionURLs struct {
	vault   store.Vault
	pending *store.URLDraft
}

func (m *Manager) enableURLs(v store.Vault) {
	if m.urls == nil {
		m.urls = &subscriptionURLs{vault: v}
	}
}

func (m *Manager) forkURLs(p model.Profile) (*store.URLDraft, map[string]bool, error) {
	if m.urls == nil {
		return nil, nil, store.ErrSubscriptionURL
	}
	var batch *store.URLDraft
	var err error
	if m.urls.pending != nil {
		batch, err = m.urls.pending.Fork()
	} else {
		batch, err = m.urls.vault.BeginURLs(p.ID)
	}
	if err != nil {
		return nil, nil, err
	}
	refs := map[string]bool{}
	for _, sub := range p.Subscriptions {
		if !batch.Has(p.ID, sub.URLRef) {
			return nil, nil, store.ErrSubscriptionURL
		}
		refs[sub.URLRef] = true
	}
	return batch, refs, nil
}

func (m *Manager) stageURLs(ctx context.Context, p model.Profile, batch *store.URLDraft) *c.Reply {
	fail := func(code string) *c.Reply { e := fault(code); return &e }
	if m.sequence >= (1<<53)-1 {
		return fail("unavailable")
	}
	p.Revision = m.sequence + 1
	if p.Validate() != nil {
		return fail("invalid")
	}
	if data, err := json.Marshal(p); err != nil || len(data) > 524288 {
		return fail("too_large")
	}
	if ctx.Err() != nil {
		return fail("timeout")
	}
	m.cancelURLs()
	m.urls.pending = batch
	m.sequence = p.Revision
	m.draft = &p
	return nil
}

func (m *Manager) stageSubscriptionURL(ctx context.Context, r c.Request, p model.Profile) c.Reply {
	name := strings.TrimSpace(r.Name)
	if r.Enabled == nil || name == "" || len(name) > 128 || strings.Contains(name, "://") || strings.IndexFunc(r.Name, unicode.IsControl) >= 0 {
		return fault("invalid")
	}
	if !model.ValidSubscriptionURL(r.URL) {
		return fault("invalid")
	}
	index := -1
	if r.ID != "" {
		index = slices.IndexFunc(p.Subscriptions, func(s model.Subscription) bool { return s.ID == r.ID })
		if index < 0 {
			return fault("conflict")
		}
	}
	batch, refs, err := m.forkURLs(p)
	if err != nil {
		return fault("unavailable")
	}
	ref, err := batch.Put(r.URL)
	if err != nil {
		return fault("invalid")
	}
	if refs[ref] && (index < 0 || p.Subscriptions[index].URLRef != ref) {
		return c.Reply{Error: &c.Fault{Code: "conflict", Message: "subscription:duplicate"}}
	}
	sub := model.Subscription{ID: r.ID, Name: name, URLRef: ref, Enabled: *r.Enabled}
	p.Subscriptions = slices.Clone(p.Subscriptions)
	if index < 0 {
		sub.ID = model.NewID()
		p.Subscriptions = append(p.Subscriptions, sub)
	} else {
		sub.AutoMinutes = p.Subscriptions[index].AutoMinutes
		sub.Unavailable = p.Subscriptions[index].Unavailable
		sub.ExpiresAt = p.Subscriptions[index].ExpiresAt
		p.Subscriptions[index] = sub
		batch.Retain(p.Subscriptions)
	}
	if e := m.stageURLs(ctx, p, batch); e != nil {
		return *e
	}
	return answer(c.Revision{Revision: m.sequence}, nil)
}

func (m *Manager) cancelURLs() {
	if m.urls != nil && m.urls.pending != nil {
		m.urls.pending.Cancel()
		m.urls.pending = nil
	}
}

// Persist before handing any references to the publication path. Never remove
// committed URLs on a failed apply: a prior snapshot may still depend on them.
func (m *Manager) persistURLs(p model.Profile) error {
	if len(p.Subscriptions) == 0 {
		return nil
	}
	n := m.urls
	if n == nil {
		return store.ErrSubscriptionURL
	}
	batch := n.pending
	if batch == nil {
		var err error
		batch, err = n.vault.BeginURLs(p.ID)
		if err != nil {
			return err
		}
	}
	for _, sub := range p.Subscriptions {
		if !batch.Has(p.ID, sub.URLRef) {
			return store.ErrSubscriptionURL
		}
	}
	if err := batch.Commit(); err != nil {
		if err == store.ErrURLConflict {
			return c.ErrConflict
		}
		return err
	}
	n.pending = nil
	return nil
}
