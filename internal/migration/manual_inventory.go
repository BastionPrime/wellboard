package migration

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/wellboard/wellboard/internal/backup"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/nikki"
	"github.com/wellboard/wellboard/internal/store"
	"github.com/wellboard/wellboard/internal/subscription"
	"golang.org/x/sys/unix"
)

func StageManualInventory(scratch string) (Inventory104, error) {
	var fs unix.Statfs_t
	if !privateDir(scratch) || filepath.Dir(scratch) != "/tmp" || !strings.HasPrefix(filepath.Base(scratch), "wb-restore-") || unix.Statfs(scratch, &fs) != nil || fs.Type != unix.TMPFS_MAGIC {
		return Inventory104{}, ErrSnapshot
	}
	root := filepath.Join(scratch, "restored")
	feeds, err := readManualSources(context.Background(), root)
	if err != nil {
		return Inventory104{}, err
	}
	return stageManualInventory(root, filepath.Join(scratch, "candidate-sources"), filepath.Join(scratch, "candidate-inventory"), feeds)
}

func manualNamesSafe(profile model.Profile, servers map[string][]model.Server) bool {
	safe := manualPrivateFilter(servers)
	return manualLabelsSafe(profile, servers, safe)
}

func manualPrivateFilter(servers map[string][]model.Server) func(string) bool {
	private := make(map[string]bool)
	lengths := make(map[int]struct{})
	for _, list := range servers {
		for _, server := range list {
			for _, field := range []string{"password", "token", "uuid", "obfs-password", "auth", "auth-str", "private-key"} {
				value, _ := server.Raw[field].(string)
				value = strings.ToLower(strings.TrimSpace(value))
				if value == "" || len(value) > 253 {
					continue
				}
				private[value] = true
				if len(value) >= 4 {
					lengths[len(value)] = struct{}{}
				}
			}
		}
	}
	safe := func(label string) bool {
		if len(label) > 253 {
			return false
		}
		lower := strings.ToLower(strings.TrimSpace(label))
		if private[lower] {
			return false
		}
		for size := range lengths {
			for start := 0; start+size <= len(lower); start++ {
				if private[lower[start:start+size]] {
					return false
				}
			}
		}
		return true
	}
	return safe
}

func manualLabelsSafe(profile model.Profile, servers map[string][]model.Server, safe func(string) bool) bool {
	for _, sub := range profile.Subscriptions {
		if !safe(sub.Name) || !safe(sub.ID) {
			return false
		}
	}
	for _, list := range servers {
		for _, server := range list {
			if !safe(server.Name) {
				return false
			}
		}
	}
	return true
}

func stageManualInventory(root, sourceDir, dest string, feeds NikkiSources104) (Inventory104, error) {
	return stageManualCandidate(root, sourceDir, dest, feeds, nil, nil)
}

func stageManualCandidate(root, sourceDir, dest string, feeds NikkiSources104, policy *nikkiPolicy104, selection *manualSelection) (Inventory104, error) {
	var empty Inventory104
	if !privateDir(root) || root == "/etc" || filepath.Dir(root) != filepath.Dir(sourceDir) || filepath.Dir(root) != filepath.Dir(dest) || root == sourceDir || !privateDir(filepath.Join(root, "config")) {
		return empty, ErrSnapshot
	}
	unchanged := func() bool {
		st, err := configState104(filepath.Join(root, "config", "nikki"))
		return err == nil && st.Digest != "" && st == feeds.config
	}
	if !unchanged() {
		return empty, ErrManualTreeChanged
	}
	profile, ids, err := manualCandidateSources(sourceDir)
	if err != nil {
		return empty, err
	}
	servers, err := readManualCache(root, feeds, ids)
	if err != nil {
		return empty, err
	}
	if !manualNamesSafe(profile, servers) {
		return empty, ErrSnapshot
	}
	if policy != nil {
		if err := policy.bindRouteMenu(feeds, ids, servers); err != nil {
			return empty, err
		}
		if err := selection.bind(root, policy); err != nil {
			return empty, err
		}
	}
	urls := make(map[string]string, len(ids))
	for url, id := range ids {
		urls[id] = url
	}
	return stageFiles104(dest, nil, backup.Bundle{}, func(stage string, _ map[string][]byte, _ backup.Bundle) (Inventory104, error) {
		candidate := profile
		vault := store.Vault{Root: filepath.Join(stage, "profiles")}
		sourceVault := store.Vault{Root: filepath.Join(sourceDir, "profiles")}
		if sourceVault.CopySubscriptionURLsTo(vault, profile.ID, profile.Subscriptions) != nil {
			return empty, ErrSnapshot
		}
		var labels []nikki.SubscriptionEntry
		for _, sub := range profile.Subscriptions {
			url := urls[sub.ID]
			if len(servers[sub.ID]) == 0 || sub.Unavailable != "" {
				return empty, ErrSnapshot
			}
			labels = append(labels, nikki.SubscriptionEntry{URL: url, Name: sub.Name}, nikki.SubscriptionEntry{URL: url, Name: sub.ID})
			for _, server := range servers[sub.ID] {
				if server.SourceID != sub.ID || server.Stale || server.Pinned {
					return empty, ErrSnapshot
				}
				labels = append(labels, nikki.SubscriptionEntry{URL: url, Name: server.Name})
				data, err := subscription.ProxySource(server)
				if err != nil {
					return empty, ErrSnapshot
				}
				proxyRef, err := vault.PutProxySource(data)
				clear(data)
				if err != nil {
					return empty, ErrSnapshot
				}
				candidate.Servers = append(candidate.Servers, model.ProfileServer{ID: server.ID, Name: server.Name, Type: server.Type, Disabled: server.Disabled || !sub.Enabled, SubscriptionID: sub.ID, SecretRef: proxyRef})
			}
		}
		if !nikki.SafeSubscriptionLabels(labels) || sync104(filepath.Join(stage, "sources")) != nil {
			return empty, ErrSnapshot
		}
		filename := "inventory.json"
		if policy != nil {
			var err error
			candidate, err = manualRouteProfile(stage, policy, candidate, servers, urls)
			if err != nil {
				return empty, err
			}
			filename = "routes.json"
		}
		raw, err := json.Marshal(candidate)
		if err != nil || len(raw) > 524288 {
			return empty, ErrSnapshot
		}
		path := filepath.Join(stage, filename)
		if write104(path, raw) != nil {
			return empty, ErrSnapshot
		}
		saved, err := readLegacy(path, 524288, true)
		var checked model.Profile
		if err != nil || !bytes.Equal(saved, raw) || !model.StrictJSON(saved, &checked) || checked.Validate() != nil || !reflect.DeepEqual(profile.Subscriptions, checked.Subscriptions) {
			return empty, ErrSnapshot
		}
		for _, sub := range checked.Subscriptions {
			if vault.WithURL(checked.ID, sub.URLRef, func(value string) error {
				if value != urls[sub.ID] {
					return ErrSnapshot
				}
				return nil
			}) != nil {
				return empty, ErrSnapshot
			}
		}
		current, err := readManualCache(root, feeds, ids)
		if err != nil || !reflect.DeepEqual(current, servers) {
			return empty, ErrManualTreeChanged
		}
		index := 0
		for _, sub := range checked.Subscriptions {
			for _, server := range current[sub.ID] {
				if index >= len(checked.Servers) {
					return empty, ErrSnapshot
				}
				entry := checked.Servers[index]
				index++
				if entry.ID != server.ID || entry.SubscriptionID != sub.ID {
					return empty, ErrSnapshot
				}
				data, err := subscription.ProxySource(server)
				if err != nil {
					return empty, ErrSnapshot
				}
				same, err := vault.SameProxySource(entry.SecretRef, data)
				clear(data)
				if err != nil || !same {
					return empty, ErrSnapshot
				}
			}
		}
		after, afterIDs, err := manualCandidateSources(sourceDir)
		if err != nil || index != len(checked.Servers) || !reflect.DeepEqual(profile, after) || !maps.Equal(ids, afterIDs) || !unchanged() {
			return empty, ErrManualTreeChanged
		}
		if policy != nil && !manualPolicyUnchanged(root, policy) {
			return empty, ErrManualTreeChanged
		}
		return Inventory104{Subscriptions: len(checked.Subscriptions), Servers: index, Groups: len(checked.ServerGroups), Routes: len(checked.Rules)}, nil
	})
}
