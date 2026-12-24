package migration

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func manualWorkspaceTestHome(t *testing.T, mode os.FileMode) string {
	t.Helper()
	home := filepath.Join(t.TempDir(), "home")
	manualUCIMust(t, os.Mkdir(home, 0700))
	manualUCIMust(t, os.Chmod(home, mode))
	return home
}

func TestManualWorkspace(t *testing.T) {
	for _, mode := range []os.FileMode{0700, 0750} {
		t.Run(strconv.FormatUint(uint64(mode), 8), func(t *testing.T) {
			home := manualWorkspaceTestHome(t, mode)
			workspace := filepath.Join(home, "wb-recovery")
			control := filepath.Join(workspace, "control")
			_, _ = manualWorkspace(home, false)
			manualUCINotCreated(t, workspace)
			manualUCIMust(t, os.Mkdir(workspace, 0700))
			_, _ = manualWorkspace(home, false)
			manualUCINotCreated(t, control)
			manualUCIMust(t, os.Remove(workspace))

			for _, create := range []bool{true, true, false} {
				got, err := manualWorkspace(home, create)
				if err != nil || got != control {
					t.Fatalf("create=%t: did not return the control directory", create)
				}
				for path, want := range map[string]os.FileMode{home: mode, workspace: 0700, control: 0700} {
					st, err := os.Lstat(path)
					manualUCIMust(t, err)
					if !st.IsDir() || st.Mode().Perm() != want {
						t.Fatalf("create=%t: wrong directory type or mode for %s", create, filepath.Base(path))
					}
				}
			}
		})
	}
}

func TestManualWorkspaceRejectsUnsafeDirectories(t *testing.T) {
	for _, tc := range []struct {
		name  string
		depth int
		mode  os.FileMode
		link  bool
	}{
		{"group writable home", 0, 0770, false},
		{"symlink home", 0, 0700, true},
		{"public workspace", 1, 0755, false},
		{"symlink workspace", 1, 0700, true},
		{"public control", 2, 0755, false},
		{"symlink control", 2, 0700, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := manualWorkspaceTestHome(t, 0700)
			workspace := filepath.Join(home, "wb-recovery")
			control := filepath.Join(workspace, "control")
			paths := []string{home, workspace, control}
			for _, path := range paths[1 : tc.depth+1] {
				manualUCIMust(t, os.Mkdir(path, 0700))
			}
			unsafe := paths[tc.depth]
			manualUCIMust(t, os.Chmod(unsafe, tc.mode))
			target := unsafe + ".fixture"
			if tc.link {
				manualUCIMust(t, os.Rename(unsafe, target))
				manualUCIMust(t, os.Symlink(filepath.Base(target), unsafe))
			}
			before, err := os.Lstat(unsafe)
			manualUCIMust(t, err)
			for _, create := range []bool{false, true} {
				if _, err := manualWorkspace(home, create); err == nil {
					t.Fatalf("create=%t: accepted unsafe directory", create)
				}
				after, err := os.Lstat(unsafe)
				manualUCIMust(t, err)
				if !os.SameFile(before, after) || before.Mode() != after.Mode() {
					t.Fatal("unsafe entry was replaced or its mode changed")
				}
				if tc.link {
					got, err := os.Readlink(unsafe)
					if err != nil || got != filepath.Base(target) {
						t.Fatal("fixture symlink was changed")
					}
				}
				if tc.depth+1 < len(paths) {
					manualUCINotCreated(t, paths[tc.depth+1])
				}
			}
		})
	}
}

func TestManualWorkspaceForeignOwner(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires test container uid 0")
	}
	for _, name := range []string{"home", "workspace", "control"} {
		t.Run(name, func(t *testing.T) {
			home := manualWorkspaceTestHome(t, 0750)
			control, err := manualWorkspace(home, true)
			manualUCIMust(t, err)
			path := map[string]string{"home": home, "workspace": filepath.Dir(control), "control": control}[name]
			manualUCIMust(t, os.Chown(path, 65534, 65534))
			for _, create := range []bool{false, true} {
				if _, err := manualWorkspace(home, create); err == nil {
					t.Fatal("accepted foreign owner")
				}
			}
		})
	}
}

func TestManualWorkspaceLegacyControl(t *testing.T) {
	home := manualWorkspaceTestHome(t, 0750)
	old := filepath.Join(home, "wb-recovery-control")
	manualUCIMust(t, os.Mkdir(old, 0700))
	for _, create := range []bool{false, true} {
		if _, err := manualWorkspace(home, create); err != ErrRollbackExists {
			t.Fatal("failed to report old control", err)
		}
	}
	manualUCINotCreated(t, filepath.Join(home, manualWorkspaceName))
	if !privateDir(old) {
		t.Fatal("modified old control")
	}
}
