package migration

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"testing"
)

func TestRestoreManualPairOffline(t *testing.T) {
	etc, _ := manualTreeFixture(t)
	root := t.TempDir()
	manualUCIMust(t, os.Chmod(root, 0700))
	archiveDir, keyDir, moved := filepath.Join(root, "archives"), filepath.Join(root, "keys"), filepath.Join(root, "moved-source")
	for _, dir := range []string{archiveDir, keyDir, moved} {
		manualUCIMust(t, os.Mkdir(dir, 0700))
	}
	want, err := scanManualTree(etc)
	manualUCIMust(t, err)
	rel := filepath.Join("config", "nikki")
	uci, err := os.ReadFile(filepath.Join(etc, rel))
	manualUCIMust(t, err)
	uciStat, err := os.Lstat(filepath.Join(etc, rel))
	manualUCIMust(t, err)
	if _, err := runManualUCI(etc, archiveDir, keyDir, true); err != nil {
		t.Fatal("could not create UCI fixture")
	}
	if _, err := runManualPair(etc, archiveDir, keyDir, true); err != nil {
		t.Fatal("could not create paired archive fixture")
	}
	for _, name := range []string{"config", "wellboard", "nikki"} {
		manualUCIMust(t, os.Rename(filepath.Join(etc, name), filepath.Join(moved, name)))
		manualUCINotCreated(t, filepath.Join(etc, name))
	}

	if _, err := restoreManualPair(archiveDir, keyDir, filepath.Join(root, "restored")); err == nil {
		t.Fatal("accepted parent containing keys")
	}
	scratch := filepath.Join(root, "scratch")
	manualUCIMust(t, os.Mkdir(scratch, 0700))
	dest := filepath.Join(scratch, "restored")
	report, err := restoreManualPair(archiveDir, keyDir, dest)
	if err != nil || !report.RestoreVerified || report.InstallAuthorized {
		t.Fatal("expected verified offline restore without installation authorization")
	}
	checkRestored := func() {
		t.Helper()
		entries, err := os.ReadDir(dest)
		manualUCIMust(t, err)
		if len(entries) != 3 || entries[0].Name() != "config" || entries[1].Name() != "nikki" || entries[2].Name() != "wellboard" {
			t.Fatal("unexpected restored root layout")
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				t.Fatal("restored root is not a directory")
			}
		}
		got, err := scanManualTree(dest)
		manualUCIMust(t, err)
		if !maps.Equal(got, want) {
			t.Fatal("restored data paths, bytes, or modes differ")
		}
		path := filepath.Join(dest, rel)
		st, err := os.Lstat(path)
		manualUCIMust(t, err)
		if !st.Mode().IsRegular() || st.Mode().Perm() != uciStat.Mode().Perm() {
			t.Fatal("restored config/nikki is missing or has incorrect type or mode")
		}
		data, err := os.ReadFile(path)
		manualUCIMust(t, err)
		if !bytes.Equal(data, uci) {
			t.Fatal("restored config/nikki bytes differ")
		}
	}
	checkRestored()
	sentinel := filepath.Join(dest, "keep")
	manualUCIMust(t, os.WriteFile(sentinel, []byte("synthetic existing destination"), 0600))
	if got, err := restoreManualPair(archiveDir, keyDir, dest); err == nil || got.RestoreVerified || got.InstallAuthorized {
		t.Fatal("restore accepted an existing destination")
	}
	kept, err := os.ReadFile(sentinel)
	manualUCIMust(t, err)
	if string(kept) != "synthetic existing destination" {
		t.Fatal("existing destination was modified")
	}
	manualUCIMust(t, os.Remove(sentinel))
	checkRestored()

	archive := filepath.Join(archiveDir, "uci.wbk")
	raw, err := os.ReadFile(archive)
	manualUCIMust(t, err)
	if len(raw) == 0 {
		t.Fatal("UCI archive is empty")
	}
	// A fresh valid UCI archive made with the same key is still a different snapshot.
	key, err := manualKey(filepath.Join(keyDir, "uci.key"))
	manualUCIMust(t, err)
	defer clear(key)
	original := filepath.Join(archiveDir, "original.wbk")
	manualUCIMust(t, os.Rename(archive, original))
	manualUCIMust(t, backupManualUCI(moved, archive, key))
	if _, err := openManualUCI(archive, key); err != nil {
		t.Fatal("replacement fixture must be valid")
	}
	mismatch := filepath.Join(scratch, "mismatch")
	if got, err := restoreManualPair(archiveDir, keyDir, mismatch); err == nil || got.RestoreVerified {
		t.Fatal("accepted foreign UCI snapshot")
	}
	manualUCINotCreated(t, mismatch)
	manualUCIMust(t, os.Remove(archive))
	manualUCIMust(t, os.Rename(original, archive))
	raw[len(raw)-1] ^= 1
	manualUCIMust(t, os.WriteFile(archive, raw, 0600))
	partial := filepath.Join(scratch, "partial")
	if got, err := restoreManualPair(archiveDir, keyDir, partial); err == nil || got.RestoreVerified || got.InstallAuthorized {
		t.Fatal("restore accepted a damaged UCI archive")
	}
	manualUCINotCreated(t, partial)
}
