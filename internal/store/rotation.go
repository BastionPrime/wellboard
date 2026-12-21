package store

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/wellboard/wellboard/internal/model"
)

// ErrRuleCleanupDeferred means only ruleset cleanup failed; the verified
// remaining work was retained and all other collection completed.
var ErrRuleCleanupDeferred = errors.New("rule source cleanup deferred")

func (v Vault) rotationProfile(s Snapshot) (model.Profile, error) {
	var p model.Profile
	if len(s.Digest) != 64 || !filepath.IsLocal(s.Digest) || filepath.Base(s.Digest) != s.Digest {
		return p, ErrProxySource
	}
	st, err := os.Lstat(filepath.Join(v.Root, s.Digest))
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != fileMode || st.Size() > 524288 {
		return p, ErrProxySource
	}
	data, err := v.Profile(s)
	if err != nil || !model.StrictJSON(data, &p) || p.ID != s.ID || p.Revision != s.Revision || p.SchemaVersion != s.Schema || p.Validate() != nil {
		return model.Profile{}, ErrProxySource
	}
	return p, nil
}

// Called by the single vault owner after a durable commit, before Collect
// drops the evicted profile. Never infer ownership by scanning file names.
func (v Vault) RetireSources(evicted Snapshot, transaction string) error {
	if transaction == "" || !filepath.IsAbs(v.Root) || filepath.Clean(v.Root) != v.Root {
		return ErrProxySource
	}
	root := filepath.Dir(v.Root)
	if err := privateTree(v.Root, root); err != nil {
		return ErrProxySource
	}
	j, err := v.read(true)
	if err != nil || j.Pending || j.Result != "COMMITTED" || j.Transaction != transaction || len(j.History) != 6 || j.History[0].ID != j.CandidateID {
		return ErrProxySource
	}
	old, err := v.rotationProfile(evicted)
	if err != nil {
		return err
	}
	drop := map[string]bool{}
	for _, s := range old.Servers {
		if s.SubscriptionID != "" && validProxyRef(s.SecretRef) {
			drop[s.SecretRef] = true
		}
	}
	urls := map[string]bool{}
	for _, sub := range old.Subscriptions {
		if validURLRef(sub.URLRef) {
			urls[sub.URLRef] = true
		}
	}
	if len(drop) == 0 && len(urls) == 0 && !slices.ContainsFunc(old.RuleSources, func(src model.RuleSource) bool {
		return ruleRef(src.URLRef) && evicted.Sources[src.ID] != ""
	}) {
		return nil
	}
	live := map[string]bool{}
	rev := old.Revision
	for i := len(j.History) - 1; i >= 0; i-- {
		next, err := v.rotationProfile(j.History[i])
		if err != nil || next.Revision <= rev {
			return ErrProxySource
		}
		rev = next.Revision
		if next.ID == old.ID {
			for _, sub := range next.Subscriptions {
				delete(urls, sub.URLRef)
			}
		}
		for _, src := range next.RuleSources {
			live[src.URLRef] = true
		}
		for _, s := range next.Servers {
			delete(drop, s.SecretRef)
		}
	}
	lists := map[string]string{}
	if err := addRetiredRules(lists, live, evicted, old); err != nil {
		return err
	}
	// A durable queue must be checked as a whole before dropping any rules.
	if len(j.RuleRetirements) == 0 {
		if err := v.dropRetiredRules(lists); err != nil {
			return err
		}
	}
	if len(drop) == 0 {
		return v.retireURLs(old.ID, urls)
	}
	dir := filepath.Join(root, "sources", "proxies")
	if err := privateTree(dir, root); err != nil {
		return ErrProxySource
	}
	for ref := range drop {
		st, err := os.Lstat(filepath.Join(dir, ref))
		if os.IsNotExist(err) {
			delete(drop, ref)
			continue
		}
		if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != fileMode || st.Size() > proxySourceLimit {
			return ErrProxySource
		}
	}
	if err := v.retireURLs(old.ID, urls); err != nil {
		return err
	}
	for ref := range drop {
		if err := os.Remove(filepath.Join(dir, ref)); err != nil {
			return ErrProxySource
		}
	}
	return nil
}

// Legacy snapshots can have source pins without any managed rule lists.
func (v Vault) needsRuleRetirement(s Snapshot) bool {
	if len(s.Sources) == 0 {
		return false
	}
	raw, err := v.Profile(s)
	var profile struct {
		RuleSources []model.RuleSource `json:"rule_sources"`
	}
	if err != nil || json.Unmarshal(raw, &profile) != nil {
		return true
	}
	return slices.ContainsFunc(profile.RuleSources, func(src model.RuleSource) bool {
		return ruleRef(src.URLRef) && s.Sources[src.ID] != ""
	})
}

func sameRotationSnapshot(a, b Snapshot) bool {
	return a.ID == b.ID && a.Revision == b.Revision && a.Schema == b.Schema && a.Digest == b.Digest && maps.Equal(a.Sources, b.Sources)
}

func (v Vault) collectRuleRetirements(history []Snapshot) (remaining []Snapshot, deferred, fatal error) {
	j, err := v.Read()
	if errors.Is(err, os.ErrNotExist) {
		if _, statErr := os.Lstat(filepath.Join(v.Root, "journal.json")); errors.Is(statErr, os.ErrNotExist) {
			return nil, nil, nil
		}
	}
	if err != nil || len(j.RuleRetirements) == 0 {
		return nil, nil, err
	}
	j, err = v.read(true)
	if err != nil {
		return nil, nil, err
	}
	if j.Pending || !slices.EqualFunc(j.History, history, sameRotationSnapshot) ||
		!filepath.IsAbs(v.Root) || filepath.Clean(v.Root) != v.Root || privateTree(v.Root, filepath.Dir(v.Root)) != nil {
		return nil, nil, ErrProxySource
	}
	live := map[string]bool{}
	rev := j.History[0].Revision
	for i, s := range j.History {
		p, err := v.rotationProfile(s)
		if err != nil || i > 0 && p.Revision >= rev {
			return nil, nil, ErrProxySource
		}
		rev = p.Revision
		for _, src := range p.RuleSources {
			live[src.URLRef] = true
		}
	}
	drop := map[string]string{}
	profiles := make([]model.Profile, 0, len(j.RuleRetirements))
	for _, s := range j.RuleRetirements {
		p, err := v.rotationProfile(s)
		if err != nil || p.Revision >= rev {
			return nil, nil, ErrProxySource
		}
		if err := addRetiredRules(drop, live, s, p); err != nil {
			return nil, nil, err
		}
		profiles = append(profiles, p)
	}
	failed := map[string]bool{}
	for ref, digest := range drop {
		if err := v.DropRuleSet(ref, digest); err != nil {
			failed[ref] = true
			var syncErr *ruleDirSyncError
			if errors.As(err, &syncErr) {
				fatal = errors.Join(fatal, err)
			} else {
				deferred = errors.Join(deferred, err)
			}
		}
	}
	changed := false
	for i, s := range j.RuleRetirements {
		pins := map[string]string{}
		for _, src := range profiles[i].RuleSources {
			if digest := s.Sources[src.ID]; digest != "" && failed[src.URLRef] {
				pins[src.ID] = digest
			}
		}
		if len(pins) == 0 {
			changed = true
			continue
		}
		changed = changed || !maps.Equal(pins, s.Sources)
		s.Sources = pins
		remaining = append(remaining, s)
	}
	if changed {
		j.RuleRetirements = remaining
		fatal = errors.Join(fatal, v.writeJournal(j))
	}
	return remaining, deferred, fatal
}

func addRetiredRules(drop map[string]string, live map[string]bool, s Snapshot, p model.Profile) error {
	for _, src := range p.RuleSources {
		if !ruleRef(src.URLRef) || live[src.URLRef] {
			continue
		}
		digest := s.Sources[src.ID]
		if digest == "" {
			continue
		}
		if prior, ok := drop[src.URLRef]; ok && prior != digest || !validRuleDigest(digest) {
			return ErrProxySource
		}
		drop[src.URLRef] = digest
	}
	return nil
}

func (v Vault) dropRetiredRules(drop map[string]string) error {
	var cleanup error
	for ref, digest := range drop {
		cleanup = errors.Join(cleanup, v.DropRuleSet(ref, digest))
	}
	return cleanup
}
