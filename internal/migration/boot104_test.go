package migration

import (
	"github.com/wellboard/wellboard/internal/store"
	"os"
	"path/filepath"
	"testing"
)

func TestBoot104Interrupted(t *testing.T) {
	for _, phase := range []string{"save", "restore", "collision", "changed-init"} {
		t.Run(phase, func(t *testing.T) {
			etc := legacyBootFixture104(t)
			calls := 0
			off := func() error { return nil }
			interrupt := func() error {
				calls++
				if calls == 3 {
					return ErrSnapshot
				}
				return nil
			}
			save := off
			if phase == "save" {
				save = interrupt
			}
			err := SaveWithBoot104(etc, save)
			if phase == "save" {
				if err == nil {
					t.Fatal("expected interruption")
				}
			} else if err != nil {
				t.Fatal(err)
			}
			switch phase {
			case "restore":
				if RestoreWithBoot104(etc, func() error {
					calls++
					if calls == 5 {
						return ErrSnapshot
					}
					return nil
				}) == nil {
					t.Fatal("expected interruption")
				}
			case "collision":
				p := filepath.Join(etc, "rc.d", "S99nikki")
				if os.WriteFile(p, []byte("keep"), 0600) != nil || RestoreWithBoot104(etc, off) == nil {
					t.Fatal("collision")
				}
				if data, err := os.ReadFile(p); err != nil || string(data) != "keep" {
					t.Fatal("lost foreign file")
				}
				return
			case "changed-init":
				if os.WriteFile(filepath.Join(etc, "init.d", "nikki"), []byte("changed"), 0700) != nil || RestoreWithBoot104(etc, off) == nil {
					t.Fatal("changed script accepted")
				}
				return
			}
			if err := RestoreWithBoot104(etc, off); err != nil {
				t.Fatal(err)
			}
			links, err := bootScan104(filepath.Join(etc, "rc.d"))
			if err != nil || len(links) != 4 {
				t.Fatal("missing boot links", err)
			}
		})
	}
}

func legacyBootFixture104(t *testing.T) string {
	t.Helper()
	etc := t.TempDir()
	for _, d := range []string{"init.d", "rc.d", "config"} {
		if err := os.Mkdir(filepath.Join(etc, d), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(etc, "wellboard"), 0700); err != nil {
		t.Fatal(err)
	}
	old := initScripts104
	initScripts104 = map[string]string{}
	t.Cleanup(func() { initScripts104 = old })
	for _, name := range uciNames104 {
		initScripts104[name] = store.Digest([]byte(name))
		for _, d := range []string{"init.d", "config"} {
			if err := os.WriteFile(filepath.Join(etc, d, name), []byte(name), 0700); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, key := range bootOrder104 {
		if err := os.Symlink("../init.d/"+key[3:], filepath.Join(etc, "rc.d", key)); err != nil {
			t.Fatal(err)
		}
	}
	return etc
}
