package migration

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"strings"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
	"github.com/wellboard/wellboard/internal/subscription"
	"golang.org/x/sys/unix"
	"gopkg.in/yaml.v3"
)

func readManualCache(root string, feeds NikkiSources104, ids map[string]string) (map[string][]model.Server, error) {
	dir := filepath.Join(root, "nikki", "subscriptions")
	if !privateDir(root) || root == "/etc" || !manualUCIDir(filepath.Dir(dir)) || !manualUCIDir(dir) || len(feeds.urls) == 0 || len(feeds.urls) > 512 || len(ids) != len(feeds.urls) || len(feeds.sections) != len(feeds.urls) {
		return nil, ErrSnapshot
	}
	seen := make(map[string]bool)
	used := make(map[string]bool)
	result := make(map[string][]model.Server)
	remaining := int64(8 << 20)
	slots := 4096
	for _, url := range feeds.urls {
		id := ids[url]
		sections := feeds.sections[url]
		if !model.ValidSubscriptionURL(url) || !model.ValidID(id) || used[id] || len(sections) == 0 {
			return nil, ErrSnapshot
		}
		used[id] = true
		var digest string
		for _, section := range sections {
			if len(section) == 0 || len(section) > 128 || strings.Trim(section, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_") != "" || seen[section] || len(seen) >= 1024 {
				return nil, ErrSnapshot
			}
			seen[section] = true
			data, err := readLegacy(filepath.Join(dir, section+".yaml"), min(remaining, 1<<20), false)
			if err != nil || len(data) == 0 {
				return nil, ErrSnapshot
			}
			remaining -= int64(len(data))
			sum := store.Digest(data)
			if digest != "" {
				clear(data)
				if digest != sum {
					return nil, ErrSnapshot
				}
				continue
			}
			digest = sum
			servers, err := manualCacheServers(data, id, slots)
			clear(data)
			if err != nil {
				return nil, err
			}
			for _, server := range servers {
				if used[server.ID] {
					return nil, ErrSnapshot
				}
				used[server.ID] = true
			}
			slots -= len(servers)
			result[id] = servers
		}
	}
	return result, nil
}

func manualCacheServers(data []byte, id string, slots int) ([]model.Server, error) {
	var doc struct {
		Proxies   []map[string]any `yaml:"proxies"`
		Providers map[string]any   `yaml:"proxy-providers"`
	}
	d := yaml.NewDecoder(bytes.NewReader(data))
	if d.Decode(&doc) != nil || d.Decode(new(yaml.Node)) != io.EOF || len(doc.Providers) != 0 || len(doc.Proxies) == 0 || len(doc.Proxies) > slots {
		return nil, ErrSnapshot
	}
	for _, proxy := range doc.Proxies {
		name, ok := proxy["name"].(string)
		host, hostOK := proxy["server"].(string)
		if !ok || !hostOK || strings.TrimSpace(name) == "" || len(name) > 128 || strings.TrimSpace(host) == "" {
			return nil, ErrSnapshot
		}
	}
	var state model.State
	merged := subscription.Merge(&state, id, doc.Proxies)
	if merged.Conflict || merged.Added == 0 {
		return nil, ErrSnapshot
	}
	for _, server := range state.Servers {
		raw, err := subscription.ProxySource(server)
		clear(raw)
		if err != nil || server.SourceID != id {
			return nil, ErrSnapshot
		}
	}
	return state.Servers, nil
}

type ManualCacheReport struct {
	Subscriptions     int  `json:"subscriptions"`
	Servers           int  `json:"servers"`
	InventoryOnly     bool `json:"inventory_only"`
	FreshnessVerified bool `json:"freshness_verified"`
	InstallAuthorized bool `json:"install_authorized"`
}

func InspectManualCache(scratch string) (ManualCacheReport, error) {
	var empty ManualCacheReport
	var fs unix.Statfs_t
	if !privateDir(scratch) || filepath.Dir(scratch) != "/tmp" || !strings.HasPrefix(filepath.Base(scratch), "wb-restore-") || unix.Statfs(scratch, &fs) != nil || fs.Type != unix.TMPFS_MAGIC {
		return empty, ErrSnapshot
	}
	root := filepath.Join(scratch, "restored")
	stage := filepath.Join(scratch, "candidate-sources")
	feeds, err := readManualSources(context.Background(), root)
	if err != nil {
		return empty, err
	}
	_, ids, err := manualCandidateSources(stage)
	if err != nil {
		return empty, err
	}
	servers, err := readManualCache(root, feeds, ids)
	if err != nil {
		return empty, err
	}
	report := ManualCacheReport{Subscriptions: len(servers), InventoryOnly: true}
	for _, list := range servers {
		report.Servers += len(list)
	}
	return report, nil
}

func manualCandidateSources(stage string) (model.Profile, map[string]string, error) {
	var empty model.Profile
	if !privateDir(stage) || !privateDir(filepath.Join(stage, "profiles")) {
		return empty, nil, ErrSnapshot
	}
	raw, err := readLegacy(filepath.Join(stage, "sources.json"), 524288, true)
	if err != nil {
		return empty, nil, ErrSnapshot
	}
	defer clear(raw)
	var profile model.Profile
	if !model.StrictJSON(raw, &profile) || profile.Validate() != nil || profile.ID != "initial" || len(profile.Subscriptions) > 512 {
		return empty, nil, ErrSnapshot
	}
	vault := store.Vault{Root: filepath.Join(stage, "profiles")}
	ids := make(map[string]string)
	for _, sub := range profile.Subscriptions {
		if vault.WithURL(profile.ID, sub.URLRef, func(url string) error {
			if ids[url] != "" {
				return ErrSnapshot
			}
			ids[url] = sub.ID
			return nil
		}) != nil {
			return empty, nil, ErrSnapshot
		}
	}
	expected := model.Profile{ID: "initial", SchemaVersion: model.ProfileSchema, Revision: 1, DefaultAction: model.RouteAction{Kind: "BLOCK"}, Subscriptions: profile.Subscriptions}
	canonical, err := json.Marshal(expected)
	if err != nil || !bytes.Equal(raw, canonical) {
		return empty, nil, ErrSnapshot
	}
	return profile, ids, nil
}
