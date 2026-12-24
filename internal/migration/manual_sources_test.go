package migration

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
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
