package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/wellboard/wellboard/internal/model"
)

func ruleTestMust(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func ruleTestSource(t *testing.T, v Vault, id string) (model.RuleSource, string) {
	t.Helper()
	data := []byte("example.invalid\n")
	ref, err := v.PutRuleSet(data)
	ruleTestMust(t, err)
	ruleTestMust(t, v.SaveRuleOrigin(RuleOrigin{Profile: "p", Source: id, Kind: "domain", Ref: ref, URL: "https://source.invalid/list"}))
	return model.RuleSource{ID: id, Name: id, Kind: "domain", URLRef: ref}, Digest(data)
}

func ruleTestVault(t *testing.T) Vault {
	t.Helper()
	v := newProxyVault(t)
	ruleTestMust(t, os.Mkdir(v.Root, 0700))
	ruleTestMust(t, os.Mkdir(filepath.Join(filepath.Dir(v.Root), "sources"), 0700))
	return v
}

func ruleTestAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected absence of %s: %v", filepath.Base(path), err)
	}
}

func TestDropRuleSetMissingPayloadRetiresOrigin(t *testing.T) {
	for _, missingDir := range []bool{false, true} {
		name := "file"
		if missingDir {
			name = "directory"
		}
		t.Run(name, func(t *testing.T) {
			v := ruleTestVault(t)
			s, digest := ruleTestSource(t, v, "retired")
			dir := filepath.Join(filepath.Dir(v.Root), "sources")
			ruleTestMust(t, os.Remove(filepath.Join(dir, s.URLRef)))
			if missingDir {
				ruleTestMust(t, os.Remove(dir))
			}
			ruleTestMust(t, v.DropRuleSet(s.URLRef, digest))
			ruleTestAbsent(t, filepath.Join(v.originDir(), s.URLRef))
			ruleTestMust(t, v.DropRuleSet(s.URLRef, digest))
		})
	}
}

func TestRuleRetirementSurvivesCommitAndCleanupFailure(t *testing.T) {
	v := ruleTestVault(t)
	old, digest := ruleTestSource(t, v, "retired")
	clean, _ := ruleTestSource(t, v, "clean")
	kept, _ := ruleTestSource(t, v, "historical")
	active, _ := ruleTestSource(t, v, "active")
	unrelated, _ := ruleTestSource(t, v, "unrelated")
	snapshot := func(rev uint64, sources ...model.RuleSource) Snapshot {
		p := model.Profile{ID: "p", SchemaVersion: 1, Revision: rev, DefaultAction: model.RouteAction{Kind: "DIRECT"}, RuleSources: sources}
		b, err := json.Marshal(p)
		ruleTestMust(t, err)
		s := Snapshot{ID: p.ID, Schema: p.SchemaVersion, Revision: rev, Digest: Digest(b), Sources: map[string]string{}}
		for _, src := range sources {
			s.Sources[src.ID] = digest
		}
		ruleTestMust(t, v.Stage(s, b, map[string][]byte{digest: []byte("example.invalid\n")}, nil))
		return s
	}
	evicted := snapshot(1, old, clean, kept, active)
	j := Journal{Transaction: "tx", CandidateID: "p", Result: "APPLYING", Pending: true}
	for rev := uint64(6); rev >= 2; rev-- {
		j.History = append(j.History, snapshot(rev, kept))
	}
	j.History = append(j.History, evicted)
	ruleTestMust(t, v.Write(j))
	j, err := v.Read()
	ruleTestMust(t, err)
	j.History = append([]Snapshot{snapshot(7, active)}, j.History[:5]...)
	j.Pending, j.Result = false, "COMMITTED"
	ruleTestMust(t, v.Write(j))

	// Simulate interrupted cleanup and an origin with unexpected permissions.
	dir := filepath.Join(filepath.Dir(v.Root), "sources")
	ruleTestMust(t, os.Remove(filepath.Join(dir, old.URLRef)))
	ruleTestMust(t, os.Chmod(filepath.Join(v.originDir(), old.URLRef), 0400))
	ruleTestMust(t, v.RetireSources(evicted, j.Transaction))
	garbage := filepath.Join(v.Root, ".stage-unrelated")
	ruleTestMust(t, os.WriteFile(garbage, nil, 0600))
	if err := v.Collect(j.History); !errors.Is(err, ErrRuleCleanupDeferred) || !errors.Is(err, ErrRuleOrigin) {
		t.Fatalf("collection did not report retirement failure: %v", err)
	}
	ruleTestAbsent(t, garbage)
	ruleTestAbsent(t, filepath.Join(dir, clean.URLRef))
	ruleTestAbsent(t, filepath.Join(v.originDir(), clean.URLRef))
	pending, err := v.read(true)
	ruleTestMust(t, err)
	if len(pending.RuleRetirements) != 1 || pending.RuleRetirements[0].Digest != evicted.Digest ||
		len(pending.RuleRetirements[0].Sources) != 1 || pending.RuleRetirements[0].Sources[old.ID] != digest {
		t.Fatal("queue must retain only the failed source pin")
	}
	ruleTestMust(t, v.Check(j.History))
	gcErr := errors.New("object GC failed")
	if err := v.collect(j.History, func(_, _ []Snapshot) error { return gcErr }); !errors.Is(err, gcErr) || !errors.Is(err, ErrRuleOrigin) || errors.Is(err, ErrRuleCleanupDeferred) {
		t.Fatalf("hard GC failure must not be marked deferred: %v", err)
	}
	if err := v.Collect(j.History); !errors.Is(err, ErrRuleCleanupDeferred) || !errors.Is(err, ErrRuleOrigin) {
		t.Fatalf("still-unsafe origin was not deferred on retry: %v", err)
	}
	ruleTestMust(t, os.Chmod(filepath.Join(v.originDir(), old.URLRef), 0600))
	if err := v.Collect(j.History[:1]); !errors.Is(err, ErrProxySource) || errors.Is(err, ErrRuleCleanupDeferred) {
		t.Fatalf("collection accepted incomplete history: %v", err)
	}
	if _, err := os.Stat(filepath.Join(v.Root, evicted.Digest)); err != nil {
		t.Fatalf("lost retirement evidence before retry: %v", err)
	}

	// Recovery has only the vault and the durable journal, not evicted.
	v = Vault{Root: v.Root}
	j, err = v.Read()
	ruleTestMust(t, err)
	ruleTestMust(t, v.Collect(j.History))
	ruleTestAbsent(t, filepath.Join(v.originDir(), old.URLRef))
	ruleTestAbsent(t, filepath.Join(v.Root, evicted.Digest))
	pending, err = v.read(true)
	ruleTestMust(t, err)
	if len(pending.RuleRetirements) != 0 {
		t.Fatal("queue not cleared after successful retry")
	}
	for _, src := range []model.RuleSource{kept, active, unrelated} {
		_, err := os.Stat(filepath.Join(dir, src.URLRef))
		ruleTestMust(t, err)
		_, err = v.RuleOrigin("p", src)
		ruleTestMust(t, err)
	}
	ruleTestMust(t, v.Collect(j.History))
}

func TestDropRuleSetRejectsUnsafeTargets(t *testing.T) {
	t.Run("digest mismatch", func(t *testing.T) {
		v := ruleTestVault(t)
		s, _ := ruleTestSource(t, v, "source")
		if err := v.DropRuleSet(s.URLRef, Digest([]byte("different"))); !errors.Is(err, ErrProxySource) {
			t.Fatalf("expected digest mismatch: %v", err)
		}
		_, err := os.Stat(filepath.Join(filepath.Dir(v.Root), "sources", s.URLRef))
		ruleTestMust(t, err)
		_, err = v.RuleOrigin("p", s)
		ruleTestMust(t, err)
	})
	t.Run("origin symlink", func(t *testing.T) {
		v := ruleTestVault(t)
		s, digest := ruleTestSource(t, v, "source")
		origin := filepath.Join(v.originDir(), s.URLRef)
		target := filepath.Join(t.TempDir(), "outside")
		ruleTestMust(t, os.Rename(origin, target))
		ruleTestMust(t, os.Symlink(target, origin))
		if err := v.DropRuleSet(s.URLRef, digest); !errors.Is(err, ErrRuleOrigin) {
			t.Fatalf("expected unsafe origin error: %v", err)
		}
		if got, err := os.Readlink(origin); err != nil || got != target {
			t.Fatal("the origin link was modified")
		}
		_, err := os.Stat(target)
		ruleTestMust(t, err)
	})
}

func TestRuleRetirementConflictPreventsAnyRemoval(t *testing.T) {
	v := ruleTestVault(t)
	src, digest := ruleTestSource(t, v, "conflict")
	other, _ := ruleTestSource(t, v, "other")
	profiles := func(rev uint64, pin string, sources ...model.RuleSource) Snapshot {
		p := model.Profile{ID: "p", SchemaVersion: 1, Revision: rev, DefaultAction: model.RouteAction{Kind: "DIRECT"}, RuleSources: sources}
		b, err := json.Marshal(p)
		ruleTestMust(t, err)
		ruleTestMust(t, durable(v.Root, Digest(b), b))
		s := Snapshot{ID: "p", Schema: 1, Revision: rev, Digest: Digest(b), Sources: map[string]string{}}
		for _, src := range sources {
			s.Sources[src.ID] = pin
		}
		return s
	}
	oldest := profiles(1, digest, src, other)
	conflict := profiles(2, Digest([]byte("other version")), src)
	j := Journal{Transaction: "tx", CandidateID: "p", Result: "COMMITTED", RuleRetirements: []Snapshot{oldest, conflict}}
	for rev := uint64(8); rev >= 3; rev-- {
		j.History = append(j.History, profiles(rev, ""))
	}
	ruleTestMust(t, v.Write(j))
	ruleTestMust(t, v.RetireSources(oldest, j.Transaction))
	if err := v.Collect(j.History); !errors.Is(err, ErrProxySource) || errors.Is(err, ErrRuleCleanupDeferred) {
		t.Fatalf("expected a hard digest conflict: %v", err)
	}
	for _, s := range []model.RuleSource{src, other} {
		_, err := os.Stat(filepath.Join(filepath.Dir(v.Root), "sources", s.URLRef))
		ruleTestMust(t, err)
		_, err = v.RuleOrigin("p", s)
		ruleTestMust(t, err)
	}
	pending, err := v.read(true)
	ruleTestMust(t, err)
	if len(pending.RuleRetirements) != 2 {
		t.Fatal("queue changed on digest conflict")
	}
}

func TestCollectRuleRetirementJournalErrorIsHard(t *testing.T) {
	v := ruleTestVault(t)
	path := filepath.Join(v.Root, "journal.json")
	garbage := filepath.Join(v.Root, ".stage-unrelated")
	ruleTestMust(t, os.WriteFile(garbage, nil, 0600))
	ruleTestMust(t, os.Symlink(filepath.Join(v.Root, "missing"), path))
	if err := v.Collect(nil); !errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrRuleCleanupDeferred) {
		t.Fatalf("invalid journal path must be a hard error: %v", err)
	}
	ruleTestMust(t, os.Remove(path))
	ruleTestMust(t, os.WriteFile(path, []byte("{}"), 0600))
	if err := v.Collect(nil); err == nil || errors.Is(err, ErrRuleCleanupDeferred) {
		t.Fatalf("invalid journal must be a hard error: %v", err)
	}
	_, err := os.Stat(garbage)
	ruleTestMust(t, err)
}
