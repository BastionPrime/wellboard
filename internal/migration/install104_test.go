package migration

import (
	"github.com/wellboard/wellboard/internal/store"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRetainedWorld104(t *testing.T) {
	for _, engine := range legacyPackages104[5:] {
		pkgs := recoveryPackages104(engine.name)
		pins := ""
		for _, p := range pkgs {
			pins += p.name + "><" + p.identity + "\n"
		}
		world := "base\n" + pins + "other=2\n"
		expected := "base\n" + engine.name + "><" + engine.identity + "\nother=2\n"
		if got, err := retainedWorld104([]byte(world), pkgs); err != nil || got != store.Digest([]byte(expected)) {
			t.Fatal("wrong world", engine.name, err)
		}
		for _, bad := range []string{world + pins, strings.Replace(world, "nikki><", "nikki=", 1), strings.TrimSuffix(world, "\n"), "base\n", world + "nikki\n"} {
			if _, err := retainedWorld104([]byte(bad), pkgs); err == nil {
				t.Fatal("ambiguous world accepted")
			}
		}
	}
}

func TestMissingConfig104(t *testing.T) {
	for _, scenario := range []string{"missing", "symlink", "foreign-db", "wrong-file", "changed-boot"} {
		t.Run(scenario, func(t *testing.T) {
			etc := legacyBootFixture104(t)
			root := t.TempDir()
			if err := os.Rename(etc, filepath.Join(root, "etc")); err != nil {
				t.Fatal(err)
			}
			etc = filepath.Join(root, "etc")
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			must(SaveWithBoot104(etc, func() error { return nil }))
			cfg := filepath.Join(etc, "config")
			must(os.Remove(cfg))
			must(os.MkdirAll(filepath.Join(root, "lib/apk/db"), 0755))
			must(os.Mkdir(filepath.Join(etc, "apk"), 0755))
			for path, data := range map[string]string{"lib/apk/db/installed": "retained", "etc/apk/arch": "arch", "etc/apk/world": "world"} {
				must(os.WriteFile(filepath.Join(root, path), []byte(data), 0600))
			}
			record := recoveryRecord104{Arch: store.Digest([]byte("arch")), Retained: store.Digest([]byte("retained")), RetainedWorld: store.Digest([]byte("world"))}
			switch scenario {
			case "symlink":
				must(os.Symlink(t.TempDir(), cfg))
			case "foreign-db":
				record.Retained = "invalid"
			case "wrong-file":
				must(os.WriteFile(filepath.Join(etc, ".wellboard-uci104/nikki"), []byte("changed"), 0600))
			case "changed-boot":
				must(os.Remove(filepath.Join(etc, ".wellboard-uci104/boot/S99nikki")))
			}
			err := ensureParkedConfig104(root, record)
			if (err == nil) != (scenario == "missing") {
				t.Fatal(err)
			}
			st, e := os.Lstat(cfg)
			if scenario == "missing" {
				if e != nil || !st.IsDir() || st.Mode().Perm() != 0700 {
					t.Fatal("wrong mode", e)
				}
			} else if scenario == "symlink" {
				if e != nil || st.Mode()&os.ModeSymlink == 0 {
					t.Fatal("link replaced")
				}
			} else if !os.IsNotExist(e) {
				t.Fatal("unsafe recreation")
			}
		})
	}
}
