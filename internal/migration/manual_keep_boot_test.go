package migration

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func keepBootMust(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func keepBootFixture(t *testing.T) (etc, live, held string) {
	t.Helper()
	root := t.TempDir()
	etc = filepath.Join(root, "etc")
	live = filepath.Join(etc, "rc.d")
	keys := filepath.Join(root, "keys")
	for _, dir := range []string{etc, live, keys} {
		keepBootMust(t, os.Mkdir(dir, 0700))
	}
	held = filepath.Join(keys, "keep-boot")
	for _, name := range []string{"S99nikki", "K10nikki", "S19firewall"} {
		keepBootMust(t, os.Symlink(keepBootTarget(name), filepath.Join(live, name)))
	}
	return
}

func keepBootOK() error { return nil }

func keepBootAssertClean(t *testing.T, etc, live string) {
	t.Helper()
	keepBootMust(t, manualKeepBootReady(etc))
	for _, name := range []string{"S99nikki", "K10nikki", "S19firewall"} {
		got, err := os.Readlink(filepath.Join(live, name))
		if err != nil || got != keepBootTarget(name) {
			t.Fatal(name, got, err)
		}
	}
	for _, name := range candidateBootOrder104 {
		if _, err := os.Lstat(filepath.Join(live, name)); !os.IsNotExist(err) {
			t.Fatal(name, err)
		}
	}
}

func TestManualKeepBootInterrupt(t *testing.T) {
	// Guard before held creation, before each anchor, before commit,
	// before each publication and after the final publication.
	for cut := 1; cut <= 12; cut++ {
		t.Run(fmt.Sprint(cut), func(t *testing.T) {
			etc, live, held := keepBootFixture(t)
			calls := 0
			err := stageManualKeepBoot(etc, held, func() error {
				calls++
				if calls == cut {
					return ErrSnapshot
				}
				return nil
			})
			if (err == nil) != (cut == 12) {
				t.Fatal(cut, calls, err)
			}
			if cut == 12 {
				keepBootMust(t, checkManualKeepBoot(etc, held))
			}
			keepBootMust(t, undoManualKeepBoot(etc, held, keepBootOK))
			keepBootMust(t, undoManualKeepBoot(etc, held, keepBootOK))
			keepBootAssertClean(t, etc, live)
		})
	}
}

func TestManualKeepBootUndoInterrupt(t *testing.T) {
	for cut := 1; cut <= 5; cut++ {
		t.Run(fmt.Sprint(cut), func(t *testing.T) {
			etc, live, held := keepBootFixture(t)
			keepBootMust(t, stageManualKeepBoot(etc, held, keepBootOK))
			keepBootMust(t, checkManualKeepBoot(etc, held))
			calls := 0
			if err := undoManualKeepBoot(etc, held, func() error {
				calls++
				if calls == cut {
					return ErrSnapshot
				}
				return nil
			}); err == nil {
				t.Fatal("expected interruption")
			}
			for i, name := range candidateBootOrder104 {
				_, err := os.Lstat(filepath.Join(live, name))
				if i >= len(candidateBootOrder104)-(cut-1) {
					if !os.IsNotExist(err) {
						t.Fatal(name, err)
					}
				} else {
					keepBootMust(t, err)
				}
			}
			keepBootMust(t, undoManualKeepBoot(etc, held, keepBootOK))
			keepBootAssertClean(t, etc, live)
		})
	}
}

func TestManualKeepBootNoHeld(t *testing.T) {
	etc, live, held := keepBootFixture(t)
	path := filepath.Join(live, candidateBootOrder104[0])
	keepBootMust(t, os.Symlink(keepBootTarget(candidateBootOrder104[0]), path))
	keepBootMust(t, undoManualKeepBoot(etc, held, func() error { t.Fatal("guard called"); return nil }))
	if got, err := os.Readlink(path); err != nil || got != keepBootTarget(candidateBootOrder104[0]) {
		t.Fatal(got, err)
	}
	if manualKeepBootReady(etc) == nil || stageManualKeepBoot(etc, held, keepBootOK) == nil {
		t.Fatal("foreign candidate accepted")
	}
	if _, err := os.Lstat(held); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestManualKeepBootInterference(t *testing.T) {
	for _, kind := range []string{"replacement", "alias", "regular", "held-entry", "held-link", "rc-parent"} {
		t.Run(kind, func(t *testing.T) {
			etc, live, held := keepBootFixture(t)
			keepBootMust(t, stageManualKeepBoot(etc, held, keepBootOK))
			name := candidateBootOrder104[0]
			path := filepath.Join(live, name)
			switch kind {
			case "replacement":
				keepBootMust(t, os.Remove(path))
				keepBootMust(t, os.Symlink(keepBootTarget(name), path))
			case "alias":
				keepBootMust(t, os.Symlink(keepBootTarget(name), filepath.Join(live, "S99other")))
			case "regular":
				keepBootMust(t, os.Remove(path))
				keepBootMust(t, os.WriteFile(path, []byte("foreign"), 0600))
			case "held-entry":
				keepBootMust(t, os.WriteFile(filepath.Join(held, "foreign"), []byte("foreign"), 0600))
			case "held-link":
				keepBootMust(t, os.Rename(held, held+"-saved"))
				keepBootMust(t, os.Symlink(held+"-saved", held))
			case "rc-parent":
				keepBootMust(t, os.Rename(live, live+"-saved"))
				keepBootMust(t, os.Symlink(live+"-saved", live))
			}
			if checkManualKeepBoot(etc, held) == nil || undoManualKeepBoot(etc, held, keepBootOK) == nil {
				t.Fatal("interference accepted")
			}
			other := candidateBootOrder104[1]
			if got, err := os.Readlink(filepath.Join(live, other)); err != nil || got != keepBootTarget(other) {
				t.Fatal("unrelated candidate mutated", got, err)
			}
		})
	}
}

func TestManualKeepBootGuardReplacement(t *testing.T) {
	etc, live, held := keepBootFixture(t)
	keepBootMust(t, stageManualKeepBoot(etc, held, keepBootOK))
	if stageManualKeepBoot(etc, held, keepBootOK) == nil {
		t.Fatal("existing slot accepted")
	}
	called := false
	err := undoManualKeepBoot(etc, held, func() error {
		if !called {
			called = true
			keepBootMust(t, os.Rename(live, live+"-saved"))
			keepBootMust(t, os.Mkdir(live, 0700))
		}
		return nil
	})
	if err == nil {
		t.Fatal("replaced rc.d accepted")
	}
	for _, name := range candidateBootOrder104 {
		if got, err := os.Readlink(filepath.Join(live+"-saved", name)); err != nil || got != keepBootTarget(name) {
			t.Fatal(name, got, err)
		}
	}
}
