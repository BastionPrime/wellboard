package migration

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/nikki"
	"github.com/wellboard/wellboard/internal/subscription"
)

var ErrNikkiSources104 = errors.New("Nikki subscription inventory unavailable or incompatible")

// Keep URLs only in memory until the target vault is written. The original
// archive must remain byte-identical to the legacy state used by rollback.
type NikkiSources104 struct {
	config      uciState104
	urls        []string
	names       map[string]string
	preferences map[string]string
	sections    map[string][]string
	loaded      map[string]loadedFeed104
	policy      *nikkiPolicy104
}

func ReadNikkiSources104() (NikkiSources104, error) {
	return readNikkiSources104("/etc/config/nikki", nikki.UCISubscriptionEntries)
}

func readNikkiSources104(path string, read func(context.Context) ([]nikki.SubscriptionEntry, error)) (NikkiSources104, error) {
	var empty NikkiSources104
	before, err := configState104(path)
	if err != nil || before.Digest == "" {
		return empty, ErrNikkiSources104
	}
	values, err := read(context.Background())
	after, checkErr := configState104(path)
	if err != nil || checkErr != nil || before != after {
		return empty, ErrNikkiSources104
	}
	result := NikkiSources104{config: before, names: make(map[string]string), preferences: make(map[string]string), sections: make(map[string][]string)}
	for _, entry := range values {
		u := entry.URL
		if !model.ValidSubscriptionURL(u) {
			return empty, ErrNikkiSources104
		}
		if len(entry.Sections) > 0 && entry.Prefer == "" {
			entry.Prefer = "remote"
		}
		if entry.Prefer != "" && entry.Prefer != "remote" && entry.Prefer != "local" {
			return empty, ErrNikkiSources104
		}
		result.sections[u] = append(result.sections[u], entry.Sections...)
		if _, seen := result.names[u]; seen {
			if result.preferences[u] != entry.Prefer {
				return empty, ErrNikkiSources104
			}
			continue
		}
		result.preferences[u] = entry.Prefer
		result.names[u] = entry.Name
		result.urls = append(result.urls, u)
	}
	return result, nil
}

func (n NikkiSources104) checkParked(etc string) error {
	u, err := uciPaths104(etc)
	if err != nil || n.config.Digest == "" {
		return ErrNikkiSources104
	}
	sums, err := u.manifest()
	if err != nil || sums["nikki"] != n.config {
		return ErrNikkiSources104
	}
	held, err := configState104(filepath.Join(u.slot, "nikki"))
	if err != nil || held != n.config {
		return ErrNikkiSources104
	}
	return nil
}

func (n NikkiSources104) merge(old *Staged) error {
	return n.mergeWithIDs(old, model.NewID)
}

func (n NikkiSources104) mergeWithIDs(old *Staged, next func() string) error {
	if old == nil || next == nil {
		return ErrNikkiSources104
	}
	seen := make(map[string]bool)
	used := make(map[string]bool)
	urls := slices.Clone(n.urls)
	for _, src := range old.State.Sources {
		used[src.ID] = true
		if src.Kind == string(model.SourceSubscription) {
			urls = append(urls, src.URL)
			if !model.ValidSubscriptionURL(src.URL) || seen[src.URL] {
				return ErrNikkiSources104
			}
			seen[src.URL] = true
		}
	}
	safe, err := nikki.PublicRuleFilter(urls)
	if err != nil {
		return ErrNikkiSources104
	}
	var added []model.Source
	var servers []model.Server
	for i, u := range n.urls {
		if seen[u] {
			continue
		}
		name := n.names[u]
		if name == "" || !old.publicSourceLabel(name) {
			name = "Nikki " + strconv.Itoa(i+1)
		}
		var src model.Source
		if n.loaded != nil {
			got, ok := n.loaded[u]
			if !ok || len(got.servers) == 0 || got.source.URL != u || !model.ValidID(got.source.ID) || used[got.source.ID] || !safe(got.source.ID) || !old.publicSourceLabel(got.source.ID) {
				return ErrNikkiSources104
			}
			src = got.source
			servers = append(servers, got.servers...)
		} else {
			// A random hex ID can contain a private URL component such as "feed".
			for attempt := 0; attempt < 16; attempt++ {
				id := next()
				if model.ValidID(id) && !used[id] && safe(id) && old.publicSourceLabel(id) {
					src = model.Source{ID: id, Kind: string(model.SourceSubscription), Name: name, URL: u, Enabled: true}
					break
				}
			}
			if src.ID == "" {
				return ErrNikkiSources104
			}
		}
		used[src.ID] = true
		added = append(added, src)
		seen[u] = true
	}
	old.State.Sources = append(old.State.Sources, added...)
	old.State.Servers = append(old.State.Servers, servers...)
	return nil
}

var ErrNikkiFetch104 = errors.New("Nikki subscription download failed before migration")

type loadedFeed104 struct {
	source  model.Source
	servers []model.Server
}

func (n *NikkiSources104) LoadNew104(ctx context.Context) error {
	old, err := collect104("/etc/wellboard")
	if err != nil || !candidateBound104() {
		return ErrSnapshot
	}
	version, _, _ := strings.Cut(candidatePackages104[0].version, "-r")
	return n.loadNew(ctx, old, subscription.NewClient(version))
}

func (n *NikkiSources104) loadNew(ctx context.Context, old Staged, fetcher subscription.Fetcher) error {
	if n.loaded != nil || fetcher == nil || old.Identity.HWID == "" {
		return ErrNikkiFetch104
	}
	first := len(old.State.Sources)
	old.State.Sources = slices.Clone(old.State.Sources)
	if err := n.merge(&old); err != nil {
		return err
	}
	loaded := make(map[string]loadedFeed104)
	updater := subscription.Updater{HWID: old.Identity.HWID, Fetcher: fetcher}
	used := make(map[string]bool)
	for _, s := range old.State.Servers {
		used[s.ID] = true
	}
	for _, src := range old.State.Sources[first:] {
		if !model.ValidSubscriptionURL(src.URL) {
			return ErrNikkiSources104
		}
		candidate, err := updater.Prepare(ctx, &model.State{Sources: []model.Source{src}}, src.ID, true)
		if err != nil || ctx.Err() != nil || candidate == nil || len(candidate.Result.Errors) != 0 || candidate.Result.Servers[src.ID] == 0 || len(candidate.State.Sources) != 1 || candidate.Result.Servers[src.ID] != len(candidate.State.Servers) {
			return ErrNikkiFetch104
		}
		updated := candidate.State.Sources[0]
		if updated.ID != src.ID || updated.URL != src.URL || updated.UpdateIntervalSec < 60 || updated.UpdateIntervalSec > 7*24*3600 || updated.UpdateIntervalSec%60 != 0 {
			return ErrNikkiFetch104
		}
		for _, s := range candidate.State.Servers {
			if s.SourceID != src.ID || used[s.ID] || !old.public104(s.Name) || s.Stale || s.Disabled || len(s.Name) > 128 || strings.TrimSpace(s.Name) == "" {
				return ErrNikkiFetch104
			}
			if _, err := subscription.ProxySource(s); err != nil {
				return ErrNikkiFetch104
			}
			used[s.ID] = true
		}
		loaded[src.URL] = loadedFeed104{source: updated, servers: candidate.State.Servers}
	}
	if ctx.Err() != nil {
		return ErrNikkiFetch104
	}
	n.loaded = loaded
	return nil
}
