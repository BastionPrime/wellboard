package migration

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"testing"
)

func TestReturnManualData(t *testing.T) {
	etc, _ := manualTreeFixture(t)
	parent := filepath.Dir(etc)
	archiveDir, keyDir, scratch := filepath.Join(parent, "archives"), filepath.Join(parent, "keys"), filepath.Join(parent, "scratch")
	for _, dir := range []string{archiveDir, keyDir, scratch} {
		manualUCIMust(t, os.Mkdir(dir, 0700))
		manualUCIMust(t, os.Chmod(dir, 0700))
	}
	want, err := scanManualTree(etc)
	manualUCIMust(t, err)
	if _, err := runManualUCI(etc, archiveDir, keyDir, true); err != nil {
		t.Fatal("could not create UCI fixture")
	}
	if _, err := runManualPair(etc, archiveDir, keyDir, true); err != nil {
		t.Fatal("could not create paired archive fixture")
	}
	call := func(stopped func() error) error {
		return returnManualData(etc, archiveDir, keyDir, scratch, stopped)
	}
	stopped := func() error { return nil }
	nikki, wellboard := filepath.Join(etc, "nikki"), filepath.Join(etc, "wellboard")
	uci := filepath.Join(etc, "config", "nikki")
	manualUCIMust(t, os.Remove(uci))
	manualUCIMust(t, os.RemoveAll(nikki))
	manualUCIMust(t, os.RemoveAll(wellboard))
	checkTree := func(t *testing.T) {
		t.Helper()
		got, err := scanManualTree(etc)
		if err != nil || !maps.Equal(got, want) {
			t.Fatal("returned tree differs in paths, bytes, or permissions")
		}
		manualUCINotCreated(t, uci)
	}
	t.Run("guard refusal without substitution", func(t *testing.T) {
		if call(func() error { return errors.New("synthetic guard refusal") }) == nil {
			t.Fatal("return ignored guard refusal")
		}
		manualUCINotCreated(t, nikki)
		manualUCINotCreated(t, wellboard)
		manualUCINotCreated(t, uci)
	})

	if !t.Run("restore both and repeat", func(t *testing.T) {
		if call(stopped) != nil {
			t.Fatal("could not return both data trees")
		}
		checkTree(t)
		if call(stopped) != nil {
			t.Fatal("repeat return failed")
		}
		checkTree(t)
	}) {
		return
	}
	manualUCIMust(t, os.RemoveAll(nikki))
	state := filepath.Join(wellboard, "state.json")
	original, err := os.ReadFile(state)
	manualUCIMust(t, err)
	st, err := os.Lstat(state)
	manualUCIMust(t, err)

	t.Run("changed existing tree blocks missing peer", func(t *testing.T) {
		changed := []byte("{\"fixture\":2}\n")
		manualUCIMust(t, os.WriteFile(state, changed, 0600))
		t.Cleanup(func() { manualUCIMust(t, os.WriteFile(state, original, 0600)) })
		if call(stopped) == nil {
			t.Fatal("return accepted a changed existing tree")
		}
		manualUCINotCreated(t, nikki)
		got, err := os.ReadFile(state)
		if err != nil || string(got) != string(changed) {
			t.Fatal("return modified the conflicting file")
		}
	})
	t.Run("link in existing tree blocks missing peer", func(t *testing.T) {
		link := filepath.Join(wellboard, "link")
		manualUCIMust(t, os.Symlink("state.json", link))
		t.Cleanup(func() { manualUCIMust(t, os.Remove(link)) })
		if call(stopped) == nil {
			t.Fatal("return accepted a link in the existing tree")
		}
		manualUCINotCreated(t, nikki)
		target, err := os.Readlink(link)
		if err != nil || target != "state.json" {
			t.Fatal("return modified the conflicting link")
		}
	})
	t.Run("damage in skipped WellBoard still blocks missing Nikki", func(t *testing.T) {
		path := filepath.Join(archiveDir, "data.wbk")
		data, err := os.ReadFile(path)
		manualUCIMust(t, err)
		data[len(data)-1] ^= 1
		manualUCIMust(t, os.WriteFile(path, data, 0600))
		t.Cleanup(func() { data[len(data)-1] ^= 1; manualUCIMust(t, os.WriteFile(path, data, 0600)) })
		if call(stopped) == nil {
			t.Fatal("corruption in skipped tree was ignored")
		}
		manualUCINotCreated(t, nikki)
		got, err := os.Lstat(state)
		if err != nil || !os.SameFile(st, got) {
			t.Fatal("replaced matching tree")
		}
	})
	t.Run("resume with one tree already returned", func(t *testing.T) {
		if call(stopped) != nil {
			t.Fatal("could not resume the return")
		}
		checkTree(t)
		got, err := os.Lstat(state)
		if err != nil || !os.SameFile(st, got) {
			t.Fatal("resume replaced an already returned file")
		}
	})

	manualUCIMust(t, os.RemoveAll(nikki))
	manualUCIMust(t, os.RemoveAll(wellboard))
	t.Run("damaged data archive without substitution", func(t *testing.T) {
		path := filepath.Join(archiveDir, "data.wbk")
		data, err := os.ReadFile(path)
		manualUCIMust(t, err)
		if len(data) == 0 {
			t.Fatal("empty data archive fixture")
		}
		data[len(data)-1] ^= 1
		manualUCIMust(t, os.WriteFile(path, data, 0600))
		if call(stopped) == nil {
			t.Fatal("return accepted a damaged data archive")
		}
		manualUCINotCreated(t, nikki)
		manualUCINotCreated(t, wellboard)
		manualUCINotCreated(t, uci)
	})
}

func TestManualDataInterrupted(t *testing.T) {
	etc, _ := manualTreeFixture(t)
	parent := filepath.Dir(etc)
	archive, key, scratch := filepath.Join(parent, "archive"), filepath.Join(parent, "key"), filepath.Join(parent, "scratch")
	for _, dir := range []string{archive, key, scratch} {
		manualUCIMust(t, os.Mkdir(dir, 0700))
	}
	nikki, wb := filepath.Join(etc, "nikki"), filepath.Join(etc, "wellboard")
	big := filepath.Join(nikki, "run", "large.db")
	manualUCIMust(t, os.WriteFile(big, make([]byte, 8<<20), 0600))
	want, err := scanManualTree(etc)
	manualUCIMust(t, err)
	_, err = runManualUCI(etc, archive, key, true)
	manualUCIMust(t, err)
	_, err = runManualPair(etc, archive, key, true)
	manualUCIMust(t, err)
	manualUCIMust(t, os.RemoveAll(nikki))
	manualUCIMust(t, os.RemoveAll(wb))
	if returnManualData(etc, archive, key, scratch, func() error {
		if _, err := os.Lstat(big); err == nil {
			return ErrSnapshot
		}
		return nil
	}) == nil {
		t.Fatal("guard ignored after first tree")
	}
	manualUCINotCreated(t, wb)
	if os.Getenv("WB_TEST_TIGHT_VOLUME") == "1" {
		manualUCIMust(t, os.WriteFile(filepath.Join(parent, "reserved"), make([]byte, 12<<20), 0600))
	}
	entries, err := os.ReadDir(scratch)
	if err != nil || len(entries) != 1 {
		t.Fatal("expected exactly one interrupted stage")
	}
	stage := filepath.Join(scratch, entries[0].Name())
	staged := filepath.Join(stage, "wellboard", "state.json")
	originalState, err := os.ReadFile(staged)
	manualUCIMust(t, err)
	reject := func() {
		t.Helper()
		if returnManualData(etc, archive, key, scratch, func() error { return nil }) == nil {
			t.Fatal("accepted unverified stage")
		}
		manualUCINotCreated(t, wb)
	}
	manualUCIMust(t, os.WriteFile(staged, []byte("changed"), 0600))
	reject()
	if data, err := os.ReadFile(staged); err != nil || string(data) != "changed" {
		t.Fatal("discarded a changed staged file")
	}
	manualUCIMust(t, os.WriteFile(staged, originalState, 0600))
	extra := filepath.Join(stage, "unrelated")
	manualUCIMust(t, os.WriteFile(extra, []byte("foreign"), 0600))
	reject()
	if data, err := os.ReadFile(extra); err != nil || string(data) != "foreign" {
		t.Fatal("lost an unrelated entry")
	}
	manualUCIMust(t, os.Remove(extra))
	other := filepath.Join(scratch, ".wb-return-unrelated")
	manualUCIMust(t, os.Mkdir(other, 0700))
	manualUCIMust(t, os.Rename(stage, filepath.Join(other, "saved")))
	manualUCIMust(t, os.Symlink(filepath.Join(other, "saved"), stage))
	reject()
	manualUCIMust(t, os.Remove(stage))
	manualUCIMust(t, os.Rename(filepath.Join(other, "saved"), stage))
	original, err := os.Lstat(big)
	manualUCIMust(t, err)
	stopped := func() error { return nil }
	if err := returnManualData(etc, archive, key, scratch, stopped); err != nil {
		t.Fatalf("resume after Nikki: %v", err)
	}
	after, err := os.Lstat(big)
	manualUCIMust(t, err)
	got, err := scanManualTree(etc)
	if err != nil || !maps.Equal(got, want) || !os.SameFile(original, after) {
		t.Fatal("incorrect resume")
	}
	manualUCINotCreated(t, stage)
	if !privateDir(other) {
		t.Fatal("unrelated scratch directory removed")
	}
}

func copyNikkiDefaults(t *testing.T, src, nikki string) {
	t.Helper()
	base := filepath.Join(src, "nikki")
	manualUCIMust(t, filepath.Walk(base, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(base, path)
		if err != nil {
			return err
		}
		dest := filepath.Join(nikki, rel)
		if info.IsDir() {
			if err := os.Mkdir(dest, 0700); err != nil {
				return err
			}
		} else {
			if !info.Mode().IsRegular() || info.Size() > 1<<20 {
				return ErrSnapshot
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if err := os.WriteFile(dest, data, 0600); err != nil {
				return err
			}
		}
		return os.Chmod(dest, info.Mode().Perm())
	}))
}

func TestManualFactoryDataSuccessiveBackups(t *testing.T) {
	src := os.Getenv("WB_TEST_NIKKI_FACTORY_ETC")
	if src == "" {
		t.Skip("no unpacked Nikki package")
	}
	etc, _ := manualTreeFixture(t)
	want, err := scanManualTree(etc)
	manualUCIMust(t, err)
	stopped := func() error { return nil }
	parent := t.TempDir()
	var previous string
	var held os.FileInfo
	for _, name := range []string{"trial", "installed"} {
		t.Run(name, func(t *testing.T) {
			root := filepath.Join(parent, name)
			manualUCIMust(t, os.Mkdir(root, 0700))
			archive, key, scratch := filepath.Join(root, "archive"), filepath.Join(root, "key"), filepath.Join(root, "scratch")
			for _, dir := range []string{archive, key, scratch} {
				manualUCIMust(t, os.Mkdir(dir, 0700))
			}
			_, err := runManualUCI(etc, archive, key, true)
			manualUCIMust(t, err)
			_, err = runManualPair(etc, archive, key, true)
			manualUCIMust(t, err)
			nikki := filepath.Join(etc, "nikki")
			manualUCIMust(t, os.RemoveAll(nikki))
			manualUCIMust(t, os.RemoveAll(filepath.Join(etc, "wellboard")))
			copyNikkiDefaults(t, src, nikki)
			if err := returnManualData(etc, archive, key, scratch, stopped); err != nil {
				t.Fatalf("factory data return for %s: %v", name, err)
			}
			_, slot := manualFactorySlots(etc, archive)
			if prior, e := manualReturnSlot(slot); e != nil || !prior {
				t.Fatal("missing factory after return", e)
			}
			if previous != "" {
				info, err := os.Lstat(previous)
				if err != nil || !os.SameFile(info, held) || filepath.Dir(previous) == slot {
					t.Fatal("previous data tree changed or reused")
				}
			}
			previous = filepath.Join(slot, "nikki")
			held, err = os.Lstat(previous)
			manualUCIMust(t, err)
			got, err := scanManualTree(etc)
			if err != nil || !maps.Equal(got, want) {
				t.Fatal("different contents or permissions")
			}
		})
	}
}

// Optional packaging fixture: extracted etc/nikki and etc/config/nikki from
// nikki-2026.10.10-r1.apk. The fixture itself is never moved or edited.
func TestManualDataPackage(t *testing.T) {
	src := os.Getenv("WB_TEST_NIKKI_FACTORY_ETC")
	if src == "" {
		t.Skip("no unpacked Nikki package")
	}
	etc, _ := manualTreeFixture(t)
	parent := filepath.Dir(etc)
	archive, key, scratch := filepath.Join(parent, "archive"), filepath.Join(parent, "key"), filepath.Join(parent, "scratch")
	for _, dir := range []string{archive, key, scratch} {
		manualUCIMust(t, os.Mkdir(dir, 0700))
	}
	want, err := scanManualTree(etc)
	manualUCIMust(t, err)
	_, err = runManualUCI(etc, archive, key, true)
	manualUCIMust(t, err)
	_, err = runManualPair(etc, archive, key, true)
	manualUCIMust(t, err)
	nikki, wb := filepath.Join(etc, "nikki"), filepath.Join(etc, "wellboard")
	manualUCIMust(t, os.RemoveAll(nikki))
	manualUCIMust(t, os.RemoveAll(wb))
	copyNikkiDefaults(t, src, nikki)
	config := filepath.Join(etc, "config", "nikki")
	original, err := os.ReadFile(config)
	manualUCIMust(t, err)
	manualUCIMust(t, os.Remove(config))
	factory, err := os.ReadFile(filepath.Join(src, "config", "nikki"))
	manualUCIMust(t, err)
	manualUCIMust(t, os.WriteFile(config, factory, 0600))
	stopped := func() error { return nil }
	extra := filepath.Join(nikki, "profiles", "local.yaml")
	manualUCIMust(t, os.WriteFile(extra, []byte("edited"), 0600))
	if !errors.Is(returnManualData(etc, archive, key, scratch, stopped), ErrManualTreeChanged) {
		t.Fatal("accepted nonfactory tree")
	}
	manualUCINotCreated(t, wb)
	manualUCIMust(t, os.Remove(extra))
	_, slot := manualFactorySlots(etc, archive)
	held := filepath.Join(slot, "nikki")
	if returnManualData(etc, archive, key, scratch, func() error {
		if _, err := os.Lstat(held); err == nil {
			return ErrSnapshot
		}
		return nil
	}) == nil {
		t.Fatal("ignored interruption after parking")
	}
	if _, err := os.Lstat(held); err != nil {
		t.Fatalf("factory not parked: %v", err)
	}
	manualUCINotCreated(t, nikki)
	manualUCINotCreated(t, wb)
	password, err := manualKey(filepath.Join(key, "uci.key"))
	manualUCIMust(t, err)
	defer clear(password)
	for i := 0; i < 2; i++ {
		manualUCIMust(t, returnManualData(etc, archive, key, scratch, stopped))
		manualUCIMust(t, returnManualUCI(etc, filepath.Join(archive, "uci.wbk"), password, stopped))
		got, err := scanManualTree(etc)
		if err != nil || !maps.Equal(got, want) {
			t.Fatal("different contents or permissions")
		}
		restored, err := os.ReadFile(config)
		if err != nil || string(restored) != string(original) {
			t.Fatal("UCI not restored")
		}
	}
}
