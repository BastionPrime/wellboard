package migration

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"strings"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/nikki"
	"github.com/wellboard/wellboard/internal/store"
	"golang.org/x/sys/unix"
	"gopkg.in/yaml.v3"
)

func StageManualRoutes(scratch string) (Inventory104, error) {
	var fs unix.Statfs_t
	if !privateDir(scratch) || filepath.Dir(scratch) != "/tmp" || !strings.HasPrefix(filepath.Base(scratch), "wb-restore-") || unix.Statfs(scratch, &fs) != nil || fs.Type != unix.TMPFS_MAGIC {
		return Inventory104{}, ErrSnapshot
	}
	root := filepath.Join(scratch, "restored")
	feeds, err := readManualSources(context.Background(), root)
	if err != nil {
		return Inventory104{}, err
	}
	return stageManualRoutes(root, filepath.Join(scratch, "candidate-sources"), filepath.Join(scratch, "candidate-routes"), feeds)
}

func manualListReader(root string) func(string) ([]byte, error) {
	return func(path string) ([]byte, error) {
		return readNikkiListAt(filepath.Join(root, "nikki/run"), "/etc/nikki/run", path)
	}
}

func stageManualRoutes(root, sourceDir, dest string, feeds NikkiSources104) (Inventory104, error) {
	return stageManualRoutesWithSelection(root, sourceDir, dest, feeds, nil)
}

func manualRoutePolicy(root string) (*nikkiPolicy104, error) {
	if root == "/etc" || !privateDir(root) || !bootDir104(filepath.Join(root, "nikki")) || !bootDir104(filepath.Join(root, "nikki/run")) {
		return nil, ErrSnapshot
	}
	data, err := runtimeRules104(filepath.Join(root, "nikki/run/config.yaml"))
	if err != nil {
		return nil, routeFailure("runtime_file", 0, 0)
	}
	defer clear(data)
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if dec.Decode(&doc) != nil || dec.Decode(new(yaml.Node)) != io.EOF {
		return nil, routeFailure("runtime_yaml", 0, 0)
	}
	return parsePolicyWithLists(data, manualListReader(root), true)
}

func stageManualRoutesWithSelection(root, sourceDir, dest string, feeds NikkiSources104, selection *manualSelection) (Inventory104, error) {
	var empty Inventory104
	policy, err := manualRoutePolicy(root)
	if err != nil {
		return empty, err
	}
	inv, err := stageManualCandidate(root, sourceDir, dest, feeds, policy, selection)
	if err == nil && selection != nil {
		if selection.frozen && selection.projection != policy.projection {
			return empty, routeFailure("selector_projection_changed", 0, len(policy.rows))
		}
		selection.projection = policy.projection
	}
	return inv, err
}

func manualPolicyUnchanged(root string, policy *nikkiPolicy104) bool {
	data, err := runtimeRules104(filepath.Join(root, "nikki/run/config.yaml"))
	defer clear(data)
	if err != nil || store.Digest(data) != policy.digest {
		return false
	}
	read := manualListReader(root)
	for _, list := range policy.lists {
		raw, err := read(list.path)
		ok := err == nil && store.Digest(raw) == list.digest
		clear(raw)
		if !ok {
			return false
		}
	}
	return true
}

func manualRouteProfile(stage string, policy *nikkiPolicy104, profile model.Profile, servers map[string][]model.Server, urls map[string]string) (model.Profile, error) {
	var empty model.Profile
	var old Staged
	for _, sub := range profile.Subscriptions {
		old.State.Servers = append(old.State.Servers, servers[sub.ID]...)
	}
	raw, err := json.Marshal(profile)
	if err != nil || !model.StrictJSON(raw, &profile) || profile.Validate() != nil {
		return empty, routeFailure("input_profile", 0, len(policy.rows))
	}
	if len(profile.Subscriptions) == 0 {
		return empty, routeFailure("missing_sources", 0, len(policy.rows))
	}
	origins := make([]string, 0, len(urls)+len(policy.lists))
	for _, raw := range urls {
		origins = append(origins, raw)
	}
	for _, list := range policy.lists {
		if list.url != "" {
			origins = append(origins, list.url)
		}
	}
	publicRule, err := nikki.PublicRuleFilter(origins)
	if err != nil {
		return empty, routeFailure("rule_origin", 0, len(policy.rows))
	}
	safe := manualPrivateFilter(servers)
	public := func(text string) bool { return safe(text) && publicRule(text) }
	checked, err := policy.applyChecked(old, profile, stage, public)
	if err != nil {
		return empty, err
	}
	if !checked.Standalone() || len(checked.Rules)+1 != len(policy.rows) {
		return empty, routeFailure("policy_incomplete", 0, len(policy.rows))
	}
	return checked, nil
}
