package migration

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestManualPair(t *testing.T) {
	for _, tc := range []struct {
		name, changed string
		want          error
	}{
		{name: "create and verify"},
		{name: "without UCI"},
		{name: "UCI changed", changed: "config/nikki", want: ErrManualUCIChanged},
		{name: "data changed", changed: "wellboard/state.json", want: ErrManualTreeChanged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			etc, tree := manualTreeFixture(t)
			dataFiles := 0
			for _, entry := range tree {
				if entry.Digest != "" {
					dataFiles++
				}
			}
			root := t.TempDir()
			manualUCIMust(t, os.Chmod(root, 0700))
			archiveDir, keyDir := filepath.Join(root, "archives"), filepath.Join(root, "keys")
			manualUCIMust(t, os.Mkdir(archiveDir, 0700))
			manualUCIMust(t, os.Mkdir(keyDir, 0700))
			run := func(create bool) (ManualPairReport, error) {
				return runManualPair(etc, archiveDir, keyDir, create)
			}
			dataArchive := filepath.Join(archiveDir, "data.wbk")
			if tc.name == "without UCI" {
				for _, create := range []bool{true, false} {
					got, err := run(create)
					if err == nil || got.RestoreVerified || got.InstallAuthorized {
						t.Fatalf("create=%t: pair accepted without UCI backup", create)
					}
				}
				manualUCINotCreated(t, dataArchive)
				return
			}
			if _, err := runManualUCI(etc, archiveDir, keyDir, true); err != nil {
				t.Fatal("could not create UCI fixture")
			}
			manualUCINotCreated(t, dataArchive)
			check := func(create bool) {
				t.Helper()
				got, err := run(create)
				if err != nil || !got.RestoreVerified || got.InstallAuthorized || got.UCIFiles != 1 || got.DataFiles != dataFiles {
					t.Fatalf("create=%t: expected one UCI file and %d data files verified, without install authorization", create, dataFiles)
				}
			}
			check(true)
			for _, path := range []string{dataArchive, filepath.Join(archiveDir, "uci.wbk"), filepath.Join(keyDir, "uci.key")} {
				st, err := os.Lstat(path)
				if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 {
					t.Fatalf("expected a regular 0600 file: %s", filepath.Base(path))
				}
			}
			check(false)
			if tc.changed == "" {
				got, err := run(true)
				if err == nil || got.InstallAuthorized {
					t.Fatal("repeated pair creation accepted")
				}
				check(false)
				return
			}
			mutation := "# changed UCI fixture\n"
			if tc.changed == "wellboard/state.json" {
				mutation = "{\"fixture\":2}\n"
			}
			manualUCIMust(t, os.WriteFile(filepath.Join(etc, tc.changed), []byte(mutation), 0600))
			got, err := run(false)
			if !errors.Is(err, tc.want) || got.RestoreVerified || got.InstallAuthorized {
				t.Fatal("verification did not reject the changed input with the expected error")
			}
		})
	}
}

func TestManualPairInvalidDirs(t *testing.T) {
	for _, pair := range [][2]string{{"/root/wb-archive", "/root/wb-archive"}, {"/root//wb-archive", "/root/wb-key"}, {"/root/wb-a/../wb-b", "/root/wb-key"}, {"/tmp/wb-a", "/root/wb-key"}} {
		if manualLocalDirs(pair[0], pair[1]) {
			t.Fatal("accepted unsafe backup paths")
		}
	}
}

func TestManualBackupWorkspacePaths(t *testing.T) {
	home := t.TempDir()
	manualUCIMust(t, os.Chmod(home, 0750))
	base := filepath.Join(home, manualWorkspaceName)
	key := filepath.Join(base, "wb-keys-new")
	if manualBackupPath(home, key) {
		t.Fatal("accepted missing recovery workspace")
	}
	control, err := manualWorkspace(home, true)
	manualUCIMust(t, err)
	if !manualBackupPath(home, key) || !manualBackupPath(home, filepath.Join(home, "wb-archive")) {
		t.Fatal("refused legitimate backup")
	}
	for _, invalid := range []string{base, control, home + "/wb-recovery-control", home + "/wb-other/wb-key", base + "//wb-key", base + "/control/wb-keys", base + "/wb-archive/../wb-key", base + "/keys"} {
		if manualBackupPath(home, invalid) {
			t.Fatal("accepted reserved or unrelated path")
		}
	}
	manualUCIMust(t, os.Mkdir(home+"/wb-recovery-control", 0700))
	if manualBackupPath(home, key) {
		t.Fatal("accepted conflicting legacy workspace")
	}
}
