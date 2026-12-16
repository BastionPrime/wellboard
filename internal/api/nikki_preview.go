package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/nikki"
	"github.com/wellboard/wellboard/internal/store"
)

const previewMethod = "subscriptions.preview_nikki"
const importMethod = "subscriptions.import_nikki"

type nikkiImport struct {
	paths   func() []string
	key     string
	vault   store.Vault
	pending *store.URLDraft // guarded by Manager.edit
}

func (m *Manager) EnableNikki(v store.Vault) {
	m.nikki = &nikkiImport{paths: nikki.DefaultPathList, key: model.NewID(), vault: v}
}

func (p *nikkiImport) scan(ctx context.Context) ([]string, int, error) {
	seen := make(map[string]struct{})
	skips := 0
	for _, path := range p.paths() {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		real, e := filepath.EvalSymlinks(path)
		if err != nil || e != nil || real != path || !info.Mode().IsRegular() || info.Size() > 4<<20 {
			skips++
			continue
		}
		urls, skipped := nikki.DiscoverSubscriptionURLs([]string{path})
		skips += skipped
		for _, u := range urls {
			seen[u] = struct{}{}
		}
	}

	urls := make([]string, 0, len(seen))
	for u := range seen {
		urls = append(urls, u)
	}
	slices.Sort(urls)
	return urls, skips, ctx.Err()
}

func (p *nikkiImport) id(sid string, urls []string, skips int) string {
	mac := hmac.New(sha256.New, []byte(p.key))
	json.NewEncoder(mac).Encode([]any{sid, urls, skips})
	return hex.EncodeToString(mac.Sum(nil))
}
func (p *nikkiImport) preview(ctx context.Context, sid string) c.Reply {
	urls, skips, err := p.scan(ctx)
	if err != nil {
		return answer(nil, err)
	}
	out := c.NikkiPreview{ID: p.id(sid, urls, skips), Unique: len(urls), Skipped: skips, Names: []string{}}
	for i := range urls {
		out.Names = append(out.Names, "Nikki "+strconv.Itoa(i+1))
	}
	return answer(out, nil)
}

func (m *Manager) cancelURLs() {
	if m.nikki != nil && m.nikki.pending != nil {
		m.nikki.pending.Cancel()
		m.nikki.pending = nil
	}
}

func (m *Manager) importNikki(ctx context.Context, sid string, r c.Request, p model.Profile, activeID string) c.Reply {
	n := m.nikki
	if p.ID != activeID {
		return fault("conflict")
	}
	urls, skips, err := n.scan(ctx)
	if err != nil {
		return answer(nil, err)
	}
	if !hmac.Equal([]byte(r.ID), []byte(n.id(sid, urls, skips))) {
		return fault("conflict")
	}
	var batch *store.URLDraft
	if n.pending != nil {
		batch, err = n.pending.Fork()
	} else {
		batch, err = n.vault.BeginURLs(p.ID)
	}
	if err != nil {
		return fault("unavailable")
	}
	refs := map[string]bool{}
	for _, sub := range p.Subscriptions {
		if !batch.Has(p.ID, sub.URLRef) {
			return fault("unavailable")
		}
		refs[sub.URLRef] = true
	}
	p.Subscriptions = slices.Clone(p.Subscriptions)
	result := c.NikkiImport{Revision: p.Revision}
	for i, u := range urls {
		ref, err := batch.Put(u)
		if err != nil {
			return fault("invalid")
		}
		if refs[ref] {
			continue
		}
		p.Subscriptions = append(p.Subscriptions, model.Subscription{ID: model.NewID(), Name: "Nikki " + strconv.Itoa(i+1), URLRef: ref, Enabled: true})
		result.Added++
	}
	if result.Added == 0 {
		return answer(result, nil)
	}
	p.Revision = m.sequence + 1
	if p.Validate() != nil || ctx.Err() != nil {
		return fault("unavailable")
	}
	m.cancelURLs()
	n.pending = batch
	m.sequence = p.Revision
	m.draft = &p
	result.Revision = p.Revision
	return answer(result, nil)
}

// Persist before handing any references to the publication path. Never remove
// committed URLs on a failed apply: a prior snapshot may still depend on them.
func (m *Manager) persistURLs(p model.Profile) error {
	if len(p.Subscriptions) == 0 {
		return nil
	}
	n := m.nikki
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
