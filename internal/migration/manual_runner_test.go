package migration

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestManualAPKArgs(t *testing.T) {
	root, kit := t.TempDir(), t.TempDir()
	for _, dir := range []string{root, kit} {
		manualUCIMust(t, os.Chmod(dir, 0700))
	}
	preview, err := os.MkdirTemp("/tmp", "wb-apk-preview-*")
	manualUCIMust(t, err)
	t.Cleanup(func() { manualUCIMust(t, os.RemoveAll(preview)) })
	index := filepath.Join(kit, "packages.adb")
	manualUCIMust(t, os.WriteFile(index, []byte("synthetic index"), 0600))
	del := []string{"del", "luci-app-wellboard", "wellboard", "wellboard-core", "flock"}
	add := []string{"-X", index, "add", "nikki", "luci-app-nikki", "luci-i18n-nikki-ru", "mihomo-alpha"}
	simulate := func(args []string) []string { return append([]string{"--simulate"}, args...) }
	for _, tc := range []struct {
		name, base string
		args       []string
	}{
		{"delete", root, del}, {"simulate delete", root, simulate(del)},
		{"add", root, add}, {"simulate add", root, simulate(add)},
		{"preview add", preview, simulate(add)},
		{"release holds", root, append([]string{"del"}, manualHoldNames()...)},
		{"preview release", preview, simulate([]string{"del", "curl", "yq"})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := manualAPKArgs(root, kit, tc.base, tc.args...)
			if err != nil {
				t.Fatal("valid operation rejected", err)
			}
			want := []string{"--root", tc.base, "--root-tmpfs=no", "--arch", bpiArch104, "--no-network", "--no-cache", "--repositories-file", "/dev/null", "--no-progress", "--no-logfile", "--no-scripts", "--no-commit-hooks"}
			// The fixed options precede the operation. Only add may supply the local
			// archive trust option, and no caller-provided override is accepted.
			filtered := make([]string, 0, len(got))
			trust := 0
			for _, arg := range got {
				if arg == "--allow-untrusted" {
					trust++
					continue
				}
				filtered = append(filtered, arg)
			}
			if trust > 1 || (slices.Contains(tc.args, "del") && trust != 0) {
				t.Fatal("unexpected trust option")
			}
			want = append(want, tc.args...)
			if !slices.Equal(filtered, want) {
				t.Fatalf("unexpected fixed arguments or operation: %q", filtered)
			}
		})
	}
	foreign := t.TempDir()
	manualUCIMust(t, os.Chmod(foreign, 0700))
	foreignIndex := filepath.Join(foreign, "packages.adb")
	manualUCIMust(t, os.WriteFile(foreignIndex, []byte("synthetic index"), 0600))
	links := t.TempDir()
	rootLink, kitLink, previewLink := filepath.Join(links, "root"), filepath.Join(links, "kit"), filepath.Join(links, "wb-apk-preview-link")
	for link, target := range map[string]string{rootLink: root, kitLink: kit, previewLink: preview} {
		manualUCIMust(t, os.Symlink(target, link))
	}
	replaceIndex := func(path string) []string { out := slices.Clone(add); out[1] = path; return out }
	for _, tc := range []struct {
		name, root, kit, base string
		args                  []string
	}{
		{"foreign base", root, kit, foreign, simulate(add)},
		{"hold mutation on preview", root, kit, preview, []string{"del", "curl"}},
		{"duplicate hold", root, kit, root, []string{"del", "curl", "curl"}},
		{"foreign hold", root, kit, root, []string{"del", "curl", "ip-full"}},
		{"versioned hold", root, kit, root, []string{"del", "curl>=1"}},
		{"unsorted holds", root, kit, root, []string{"del", "yq", "curl"}},
		{"hold in rollback direction", root, kit, root, []string{"add", "curl"}},
		{"preview mutation", root, kit, preview, add},
		{"preview delete", root, kit, preview, simulate(del)},
		{"preview delete mutation", root, kit, preview, del},
		{"foreign index", root, kit, root, replaceIndex(foreignIndex)},
		{"remote index", root, kit, root, replaceIndex("https://example.invalid/packages.adb")},
		{"arbitrary command", root, kit, root, []string{"upgrade"}},
		{"extra package", root, kit, root, append(slices.Clone(del), "busybox")},
		{"missing package", root, kit, root, del[:len(del)-1]},
		{"reordered delete", root, kit, root, []string{"del", "wellboard", "luci-app-wellboard", "wellboard-core", "flock"}},
		{"override root", root, kit, root, append([]string{"--root", foreign}, del...)},
		{"caller trust override", root, kit, root, append([]string{"--allow-untrusted"}, del...)},
		{"duplicate simulate", root, kit, root, simulate(simulate(add))},
		{"late simulate", root, kit, root, append(slices.Clone(add), "--simulate")},
		{"root symlink", rootLink, kit, rootLink, del},
		{"kit symlink", root, kitLink, root, replaceIndex(filepath.Join(kitLink, "packages.adb"))},
		{"preview symlink", root, kit, previewLink, simulate(add)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := manualAPKArgs(tc.root, tc.kit, tc.base, tc.args...); err == nil {
				t.Fatal("unsafe APK operation accepted")
			}
		})
	}
	t.Run("index symlink", func(t *testing.T) {
		manualUCIMust(t, os.Remove(index))
		manualUCIMust(t, os.Symlink(foreignIndex, index))
		if _, err := manualAPKArgs(root, kit, root, add...); err == nil {
			t.Fatal("accepted symlink index")
		}
	})
}
