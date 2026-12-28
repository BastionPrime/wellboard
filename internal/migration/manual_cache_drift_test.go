package migration

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"testing"
)

func TestManualCacheDrift(t *testing.T) {
	const cache = "nikki/run/cache.db"
	before := manualTree{cache: {Mode: 0600, Size: 4, Digest: "before"}, "nikki/run/config.yaml": {Mode: 0600, Size: 7, Digest: "original"}}
	for _, tc := range []struct {
		name   string
		modify func(manualTree)
		want   bool
	}{
		{"same", func(m manualTree) { m[cache] = before[cache] }, false},
		{"content", func(manualTree) {}, true},
		{"growth", func(m manualTree) { m[cache] = manualTreeEntry{Mode: 0600, Size: 8, Digest: "grown"} }, true},
		{"removed", func(m manualTree) { delete(m, cache) }, false},
		{"missing_config", func(m manualTree) { delete(m, "nikki/run/config.yaml") }, false},
		{"other", func(m manualTree) {
			m["nikki/run/config.yaml"] = manualTreeEntry{Mode: 0600, Size: 7, Digest: "changed"}
		}, false},
		{"renamed", func(m manualTree) {
			delete(m, "nikki/run/config.yaml")
			m["nikki/new"] = before["nikki/run/config.yaml"]
		}, false},
		{"added", func(m manualTree) { m["wellboard/extra"] = manualTreeEntry{} }, false},
		{"permissions", func(m manualTree) { m[cache] = manualTreeEntry{Mode: 0644, Size: 4, Digest: "after"} }, false},
		{"directory", func(m manualTree) { m[cache] = manualTreeEntry{Mode: os.ModeDir | 0700} }, false},
		{"empty", func(m manualTree) { m[cache] = manualTreeEntry{Mode: 0600, Digest: "empty"} }, false},
		{"oversized", func(m manualTree) {
			m[cache] = manualTreeEntry{Mode: 0600, Size: manualSelectorCacheMax + 1, Digest: "huge"}
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			after := maps.Clone(before)
			after[cache] = manualTreeEntry{Mode: 0600, Size: 4, Digest: "after"}
			tc.modify(after)
			a, b := maps.Clone(before), maps.Clone(after)
			if manualCacheOnly(before, after) != tc.want || manualCacheOnly(after, before) != tc.want || !maps.Equal(a, before) || !maps.Equal(b, after) {
				t.Fatal("incorrect or destructive cache classification")
			}
		})
	}
}

func TestManualCacheDriftPair(t *testing.T) {
	etc, _ := manualTreeFixture(t)
	cache := filepath.Join(etc, "nikki/run/cache.db")
	manualUCIMust(t, os.WriteFile(cache, []byte("old"), 0600))
	archive, key := t.TempDir(), t.TempDir()
	for _, dir := range []string{archive, key} {
		manualUCIMust(t, os.Chmod(dir, 0700))
	}
	if _, err := runManualUCI(etc, archive, key, true); err != nil {
		t.Fatal(err)
	}
	if report, err := runManualPair(etc, archive, key, true); err != nil || !report.RestoreVerified || report.InstallAuthorized {
		t.Fatal("fixture backup failed", err)
	}
	check := func(want error, cacheOnly bool) {
		t.Helper()
		report, err := runManualPair(etc, archive, key, false)
		if !errors.Is(err, want) || errors.Is(err, ErrManualCacheChanged) != cacheOnly || report != (ManualPairReport{}) {
			t.Fatal("incorrect drift classification or unsafe acceptance", err)
		}
	}
	manualUCIMust(t, os.WriteFile(cache, []byte("new"), 0600))
	check(ErrManualTreeChanged, true)
	manualUCIMust(t, os.WriteFile(filepath.Join(etc, "wellboard/state.json"), []byte("{}"), 0600))
	check(ErrManualTreeChanged, false)
	manualUCIMust(t, os.WriteFile(filepath.Join(etc, "config/nikki"), []byte("# changed\n"), 0600))
	check(ErrManualUCIChanged, false)
}
