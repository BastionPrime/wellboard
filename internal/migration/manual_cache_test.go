package migration

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestReadManualCache(t *testing.T) {
	const first = "https://first.example.invalid/feed"
	const second = "https://second.example.invalid/feed"
	for _, name := range []string{"separate feeds", "missing cache", "duplicate URL with different caches", "unsafe section name", "extra candidate", "shared section", "symlink cache"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			nikkiDir := filepath.Join(root, "nikki")
			dir := filepath.Join(nikkiDir, "subscriptions")
			for _, path := range []string{root, nikkiDir, dir} {
				if path != root {
					manualUCIMust(t, os.Mkdir(path, 0700))
				}
				manualUCIMust(t, os.Chmod(path, 0700))
			}
			write := func(path string, port int) {
				t.Helper()
				data := fmt.Sprintf("proxies:\n  - {name: One, type: ss, server: 203.0.113.2, port: %d, cipher: aes-128-gcm, password: synthetic-cache-fixture}\n", port)
				manualUCIMust(t, os.WriteFile(path, []byte(data), 0600))
			}
			firstFile, secondFile := filepath.Join(dir, "zulu.yaml"), filepath.Join(dir, "alpha.yaml")
			write(firstFile, 18443)
			write(secondFile, 18444)
			feeds := NikkiSources104{
				urls:     []string{first, second},
				sections: map[string][]string{first: {"zulu"}, second: {"alpha"}},
			}
			ids := map[string]string{first: "feed-one", second: "feed-two"}
			switch name {
			case "extra candidate":
				ids["https://extra.invalid/feed"] = "third"
			case "shared section":
				feeds.sections[second] = []string{"zulu"}
			case "missing cache":
				manualUCIMust(t, os.Remove(secondFile))
			case "duplicate URL with different caches":
				write(filepath.Join(dir, "alternate.yaml"), 18445)
				feeds.sections[second] = []string{"alpha", "alternate"}
			case "unsafe section name":
				write(filepath.Join(nikkiDir, "outside.yaml"), 18444)
				feeds.sections[second] = []string{"../outside"}
			case "symlink cache":
				manualUCIMust(t, os.Rename(secondFile, secondFile+".fixture"))
				manualUCIMust(t, os.Symlink("alpha.yaml.fixture", secondFile))
			}
			got, err := readManualCache(root, feeds, ids)
			if name != "separate feeds" {
				if err == nil || len(got) != 0 {
					t.Fatal("unsafe cache accepted or partial result returned")
				}
				return
			}
			if err != nil || len(got) != 2 || len(got[ids[first]]) != 1 || len(got[ids[second]]) != 1 {
				t.Fatal("expected exactly one server per WellBoard subscription")
			}
			a, b := got[ids[first]][0], got[ids[second]][0]
			if a.SourceID != ids[first] || b.SourceID != ids[second] || a.ID == "" || b.ID == "" || a.ID == b.ID {
				t.Fatal("server IDs or source bindings are incorrect")
			}
			if a.Name != "One" || b.Name != "One" || a.Type != "ss" || b.Type != "ss" ||
				fmt.Sprint(a.Raw["port"]) != "18443" || fmt.Sprint(b.Raw["port"]) != "18444" {
				t.Fatal("server names, types, or source-specific ports changed")
			}
		})
	}
}
