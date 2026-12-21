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
	paths func() []string
	uci   func(context.Context) ([]nikki.SubscriptionEntry, error)
	key   string
}

func (m *Manager) EnableNikki(v store.Vault) {
	m.enableURLs(v)
	m.nikki = &nikkiImport{paths: nikki.DefaultPathList, uci: nikki.UCISubscriptionEntries, key: model.NewID()}
}

func (p *nikkiImport) scan(ctx context.Context) ([]nikki.SubscriptionEntry, int, error) {
	var entries []nikki.SubscriptionEntry
	seen := make(map[string]struct{})
	skips := 0
	if p.uci != nil {
		values, err := p.uci(ctx)
		if err != nil {
			skips++
		}
		for _, entry := range values {
			if _, ok := seen[entry.URL]; ok {
				continue
			}
			seen[entry.URL] = struct{}{}
			entries = append(entries, entry)
		}
	}
	var yamlOnly []string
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
			if _, ok := seen[u]; ok {
				continue
			}
			seen[u] = struct{}{}
			yamlOnly = append(yamlOnly, u)
		}
	}

	slices.Sort(yamlOnly)
	for _, u := range yamlOnly {
		entries = append(entries, nikki.SubscriptionEntry{URL: u})
	}
	return entries, skips, ctx.Err()
}

func nikkiEntryName(entry nikki.SubscriptionEntry, index int) string {
	if entry.Name != "" {
		return entry.Name
	}
	return "Nikki " + strconv.Itoa(index+1)
}

func (p *nikkiImport) id(sid string, entries []nikki.SubscriptionEntry, skips int) string {
	mac := hmac.New(sha256.New, []byte(p.key))
	encoder := json.NewEncoder(mac)
	encoder.Encode([]any{sid, skips})
	for _, entry := range entries {
		encoder.Encode([]any{entry.URL, entry.Name})
	}
	return hex.EncodeToString(mac.Sum(nil))
}
func (p *nikkiImport) preview(ctx context.Context, sid string) c.Reply {
	entries, skips, err := p.scan(ctx)
	if err != nil {
		return answer(nil, err)
	}
	out := c.NikkiPreview{ID: p.id(sid, entries, skips), Unique: len(entries), Skipped: skips, Names: []string{}}
	for i, entry := range entries {
		out.Names = append(out.Names, nikkiEntryName(entry, i))
	}
	return answer(out, nil)
}

func (m *Manager) importNikki(ctx context.Context, sid string, r c.Request, p model.Profile, activeID string) c.Reply {
	n := m.nikki
	if p.ID != activeID {
		return fault("conflict")
	}
	entries, skips, err := n.scan(ctx)
	if err != nil {
		return answer(nil, err)
	}
	if !hmac.Equal([]byte(r.ID), []byte(n.id(sid, entries, skips))) {
		return fault("conflict")
	}
	batch, refs, err := m.forkURLs(p)
	if err != nil {
		return fault("unavailable")
	}
	p.Subscriptions = slices.Clone(p.Subscriptions)
	result := c.NikkiImport{Revision: p.Revision}
	for i, entry := range entries {
		ref, err := batch.Put(entry.URL)
		if err != nil {
			return fault("invalid")
		}
		if refs[ref] {
			continue
		}
		sub := model.Subscription{ID: model.NewID(), Name: nikkiEntryName(entry, i), URLRef: ref, Enabled: true}
		p.Subscriptions = append(p.Subscriptions, sub)
		result.Added++
	}
	if result.Added == 0 {
		return answer(result, nil)
	}
	if e := m.stageURLs(ctx, p, batch); e != nil {
		return *e
	}
	result.Revision = m.sequence
	return answer(result, nil)
}
