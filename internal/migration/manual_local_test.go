package migration

import (
	"os"
	"path/filepath"
	"testing"
)

func TestManualUCILocal(t *testing.T) {
	for _, tc := range []string{"round trip", "source changed", "key replaced", "same directory"} {
		t.Run(tc, func(t *testing.T) {
			etc, archive, _, _ := manualUCIFixture(t, 4)
			archiveDir := filepath.Dir(archive)
			keyDir := filepath.Join(filepath.Dir(archiveDir), "keys")
			manualUCIMust(t, os.Mkdir(keyDir, 0700))
			key := filepath.Join(keyDir, "uci.key")
			if tc == "same directory" {
				if _, err := runManualUCI(etc, archiveDir, archiveDir, true); err == nil {
					t.Fatal("accepted a shared archive and key directory")
				}
				manualUCINotCreated(t, archive)
				manualUCINotCreated(t, filepath.Join(archiveDir, "uci.key"))
				return
			}
			checkReport := func(create bool) {
				t.Helper()
				report, err := runManualUCI(etc, archiveDir, keyDir, create)
				if err != nil || report.Files != 4 || !report.RestoreVerified {
					t.Fatalf("create=%t: expected four verified files", create)
				}
			}
			checkReport(true)
			for dir, name := range map[string]string{archiveDir: "uci.wbk", keyDir: "uci.key"} {
				entries, err := os.ReadDir(dir)
				if err != nil || len(entries) != 1 || entries[0].Name() != name {
					t.Fatalf("expected only %s in its directory", name)
				}
				st, err := os.Lstat(filepath.Join(dir, name))
				if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 {
					t.Fatalf("expected a regular 0600 file: %s", name)
				}
			}
			checkReport(false)
			switch tc {
			case "round trip":
				if _, err := runManualUCI(etc, archiveDir, keyDir, true); err == nil {
					t.Fatal("repeated creation succeeded")
				}
				checkReport(false)
				return
			case "source changed":
				manualUCIMust(t, os.WriteFile(filepath.Join(etc, "config", "nikki"), []byte("# changed fixture\n"), 0600))
			case "key replaced":
				_, otherArchive, _, _ := manualUCIFixture(t, 4)
				otherArchiveDir := filepath.Dir(otherArchive)
				otherKeyDir := filepath.Join(filepath.Dir(otherArchiveDir), "keys")
				manualUCIMust(t, os.Mkdir(otherKeyDir, 0700))
				if _, err := runManualUCI(etc, otherArchiveDir, otherKeyDir, true); err != nil {
					t.Fatal("could not create independent key fixture")
				}
				manualUCIMust(t, os.Rename(filepath.Join(otherKeyDir, "uci.key"), key))
			}
			report, err := runManualUCI(etc, archiveDir, keyDir, false)
			if (tc == "source changed") != (err == ErrManualUCIChanged) {
				t.Fatalf("unexpected verification status: %v", err)
			}
			if err == nil || report.RestoreVerified {
				t.Fatal("verification accepted modified input")
			}
		})
	}
}
