package migration

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wellboard/wellboard/internal/nikki"
)

func TestReadManualSources(t *testing.T) {
	st, err := os.Stat("/usr/bin/ucode")
	if os.IsNotExist(err) {
		t.Skip("requires OpenWrt ucode and its UCI module")
	}
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0111 == 0 {
		t.Fatal("ucode is present but not executable")
	}
	const first = "https://feeds.example.invalid/feed-one"
	const second = "https://feeds.example.invalid/feed-two"
	const valid = `config subscription 'first'
	option name 'Primary 180'
	option url '` + first + `'
config subscription 'second'
	option name 'Secondary 180'
	option prefer 'local'
	option url '` + second + `'
config subscription 'duplicate'
	option name 'Duplicate 180'
	option url '` + first + `'
`
	for _, tc := range []struct {
		name, config string
		ok           bool
	}{
		{"ordered and deduplicated", valid, true},
		{"invalid preference", valid + "config subscription 'bad'\n option url 'https://three.invalid/x'\n option prefer 'unknown'\n", false},
		{"conflicting preference", valid + "config subscription 'bad'\n option url '" + first + "'\n option prefer 'local'\n", false},
		{"HTTP subscription", valid + "config subscription 'http'\n\toption url 'http://feeds.example.invalid/fixture'\n", false},
		{"malformed URL", valid + "config subscription 'invalid'\n\toption url 'not a URL'\n", false},
		{"missing URL", valid + "config subscription 'missing'\n\toption name 'Missing URL'\n", false},
		{"no subscription sections", "config config 'main'\n\toption enabled '1'\n", false},
		{"symlink file", valid, false},
		{"hardlink file", valid, false},
		{"symlink config directory", valid, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			manualUCIMust(t, os.Chmod(root, 0700))
			dir := filepath.Join(root, "config")
			manualUCIMust(t, os.Mkdir(dir, 0700))
			manualUCIMust(t, os.Chmod(dir, 0700))
			path := filepath.Join(dir, "nikki")
			manualUCIMust(t, os.WriteFile(path, []byte(tc.config), 0600))
			manualUCIMust(t, os.Chmod(path, 0600))
			switch tc.name {
			case "hardlink file":
				manualUCIMust(t, os.Link(path, path+".link"))
			case "symlink file":
				manualUCIMust(t, os.Rename(path, path+".fixture"))
				manualUCIMust(t, os.Symlink("nikki.fixture", path))
			case "symlink config directory":
				manualUCIMust(t, os.Rename(dir, dir+".fixture"))
				manualUCIMust(t, os.Symlink("config.fixture", dir))
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var count int
			n, err := readManualSourcesCount(ctx, root, &count)
			if !tc.ok {
				if err == nil || len(n.urls) != 0 || len(n.names) != 0 {
					t.Fatal("invalid fixture accepted or partial sources returned")
				}
				return
			}
			if err != nil {
				t.Fatal("could not read valid synthetic subscriptions")
			}
			if !slices.Equal(n.sections[first], []string{"first", "duplicate"}) || !slices.Equal(n.sections[second], []string{"second"}) || n.preferences[first] != "remote" || n.preferences[second] != "local" || count != 3 || !slices.Equal(n.urls, []string{first, second}) || !maps.Equal(n.names, map[string]string{first: "Primary 180", second: "Secondary 180"}) {
				t.Fatal("unexpected subscription order, deduplication, or names")
			}
		})
	}
}

func TestReadManualFactorySource(t *testing.T) {
	st, err := os.Stat("/usr/bin/ucode")
	if os.IsNotExist(err) {
		t.Skip("requires OpenWrt ucode and its UCI module")
	}
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0111 == 0 {
		t.Fatal("ucode is present but not executable")
	}
	const factory = `config subscription 'subscription'
	option name 'default'
	option url 'http://example.com/default.yaml'
	option user_agent 'clash'
	option prefer 'remote'
`
	const namedURL = "https://named.invalid/feed"
	const anonURL = "https://anonymous.invalid/subscription/feed"
	const other = `config subscription 'other'
	option url '` + namedURL + `'
config subscription
	option url '` + anonURL + `'
`
	const profile = "config config 'config'\n option profile 'subscription:other'\n"
	const valid = profile + factory + other
	for _, tc := range []struct {
		name, config, cache string
		ok                  bool
	}{
		{"factory and HTTPS feeds", valid, "", true},
		{"cache directory without factory cache", valid, "empty", true},
		{"wrong section name", profile + strings.Replace(factory, "'subscription'", "'sample'", 1) + other, "", false},
		{"anonymous example", profile + strings.Replace(factory, " 'subscription'", "", 1) + other, "", false},
		{"changed name", strings.Replace(valid, "'default'", "'Default'", 1), "", false},
		{"changed URL", strings.Replace(valid, "default.yaml", "different.yaml", 1), "", false},
		{"changed agent", strings.Replace(valid, "'clash'", "'other'", 1), "", false},
		{"changed preference", strings.Replace(valid, "'remote'", "'local'", 1), "", false},
		{"missing preference", strings.Replace(valid, "\toption prefer 'remote'\n", "", 1), "", false},
		{"extra option", profile + factory + " option enabled '0'\n" + other, "", false},
		{"extra list", profile + factory + " list headers 'extra'\n" + other, "", false},
		{"repeated option", profile + factory + " option prefer 'remote'\n" + other, "", false},
		{"duplicate declaration", profile + factory + factory + other, "", false},
		{"second example", valid + strings.Replace(factory, "'subscription'", "'sample'", 1), "", false},
		{"other HTTP", valid + "config subscription 'custom'\n option url 'http://different.invalid/feed'\n", "", false},
		{"active example", strings.Replace(valid, "subscription:other", "subscription:subscription", 1), "", false},
		{"bare reference", valid + "config subscription_header 'head'\n option target 'subscription'\n", "", false},
		{"list reference", valid + "config config 'second_config'\n list targets 'nikki.subscription'\n", "", false},
		{"unresolved active profile", strings.Replace(valid, "subscription:other", "subscription:missing", 1), "", false},
		{"sole example", factory, "", false},
		{"cache exists", valid, "file", false},
		{"cache is dangling symlink", valid, "link", false},
		{"cache directory is dangling symlink", valid, "parent link", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			manualUCIMust(t, os.Chmod(root, 0700))
			dir := filepath.Join(root, "config")
			manualUCIMust(t, os.Mkdir(dir, 0700))
			path := filepath.Join(dir, "nikki")
			manualUCIMust(t, os.WriteFile(path, []byte(tc.config), 0600))
			manualUCIMust(t, os.Chmod(path, 0600))
			cacheDir := filepath.Join(root, "nikki", "subscriptions")
			if tc.cache == "parent link" {
				manualUCIMust(t, os.Mkdir(filepath.Dir(cacheDir), 0700))
				manualUCIMust(t, os.Symlink("missing", cacheDir))
			} else if tc.cache != "" {
				manualUCIMust(t, os.MkdirAll(cacheDir, 0700))
			}
			cachePath := filepath.Join(cacheDir, "subscription.yaml")
			switch tc.cache {
			case "file":
				manualUCIMust(t, os.WriteFile(cachePath, nil, 0600))
			case "link":
				manualUCIMust(t, os.Symlink("missing", cachePath))
			}
			ctx := context.Background()
			var count int
			got, err := readManualSourcesCount(ctx, root, &count)
			data, readErr := os.ReadFile(path)
			if readErr != nil || string(data) != tc.config {
				t.Fatal("offline UCI changed")
			}
			if !tc.ok {
				if err != ErrNikkiSources104 || len(got.urls) != 0 || count != 0 {
					t.Fatal("ambiguous or incompatible example did not fail closed")
				}
				return
			}
			if err != nil || count != 2 || !slices.Equal(got.urls, []string{namedURL, anonURL}) || !slices.Equal(got.sections[namedURL], []string{"other"}) {
				t.Fatal("expected exactly the two HTTPS sources in original order")
			}
			originalEntries, originalCount, err := nikki.OfflineSubscriptionEntries(ctx, dir)
			if err != nil || originalCount != 3 || len(originalEntries) != 3 || originalEntries[0].URL != "http://example.com/default.yaml" || originalEntries[2].URL != anonURL {
				t.Fatal("ordinary offline reader did not preserve the original inventory")
			}
			anon := got.sections[anonURL]
			if len(anon) != 1 || !strings.HasPrefix(anon[0], "cfg") || !slices.Equal(anon, originalEntries[2].Sections) {
				t.Fatal("native anonymous section identifier changed")
			}
			withAnon := strings.Replace(tc.config, "subscription:other", "subscription:"+anon[0], 1)
			manualUCIMust(t, os.WriteFile(path, []byte(withAnon), 0600))
			activeAnon, err := readManualSources(ctx, root)
			if err != nil || !slices.Equal(activeAnon.sections[anonURL], anon) {
				t.Fatal("profile pointing to the original anonymous HTTPS section was rejected or remapped")
			}
		})
	}
}
