package migration

import (
	"bytes"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

type shutdownFixture struct {
	j               manualJournal
	rec             manualActive
	etc, log, stage string
	before          manualTree
}

func newShutdownFixture(t *testing.T, origin string) shutdownFixture {
	t.Helper()
	return newShutdownFixtureWithCache(t, origin, func(path string) {
		manualUCIMust(t, write104(path, []byte("selected")))
	})
}

func newShutdownFixtureWithCache(t *testing.T, origin string, createCache func(string)) shutdownFixture {
	t.Helper()
	etc, _ := manualTreeFixture(t)
	home := filepath.Dir(etc)
	manualUCIMust(t, os.Chmod(home, 0700))
	manualUCIMust(t, os.Rename(etc, filepath.Join(home, "etc")))
	etc = filepath.Join(home, "etc")
	private := func(name string) string {
		path := filepath.Join(home, name)
		manualUCIMust(t, os.Mkdir(path, 0700))
		return path
	}
	log := filepath.Join(etc, legacyManagerLog)
	if origin != "" {
		manualUCIMust(t, write104(log, []byte(origin)))
	}
	createCache(filepath.Join(etc, "nikki/run/cache.db"))
	key := private("keys")
	j := manualJournal{
		Root: home, Backup: private("backup"), Slot: private("slot"), Archive: private("archive"),
		Scratch: private("scratch"), Kit: private("kit"), Receipt: private("receipt"), Candidate: private("candidate"),
		Pin: strings.Repeat("a", 64), ProgramSHA: strings.Repeat("b", 64), ControllerSHA: strings.Repeat("c", 64), TrackShutdown: true,
	}
	_, err := runManualUCI(etc, j.Archive, key, true)
	manualUCIMust(t, err)
	j.Services = fixtureServicePlan(t, key)
	_, err = runManualPair(etc, j.Archive, key, true)
	manualUCIMust(t, err)
	manualUCIMust(t, writeManualJournal(key, j))
	rec, err := manualRecordIdentity(private("control"), key)
	manualUCIMust(t, err)
	secret, err := manualKey(filepath.Join(key, "uci.key"))
	manualUCIMust(t, err)
	defer clear(secret)
	binding, err := manualDataKey(j.Archive, secret)
	manualUCIMust(t, err)
	defer clear(binding)
	before, err := scanManualTree(etc)
	manualUCIMust(t, err)
	return shutdownFixture{j, rec, etc, log, manualDataStage(j.Scratch, binding), before}
}

func (f shutdownFixture) seal(guard func() error) error {
	return sealStoppedOrigin(f.j, f.rec, guard, func(rules manualPairRules, check func() error) error {
		if err := check(); err != nil {
			return err
		}
		_, err := checkManualPairWith(f.etc, f.j.Archive, f.rec.KeyDir, false, rules)
		return err
	})
}

func (f shutdownFixture) restore(guard func() error) error {
	return returnManualData(f.etc, f.j.Archive, f.rec.KeyDir, f.j.Scratch, guard)
}

func TestManualShutdownRecord(t *testing.T) {
	ok := func() error { return nil }
	f := newShutdownFixture(t, legacyLogStart)
	key, j := f.rec.KeyDir, f.j
	file := filepath.Join(key, shutdownFile)
	set := func(path, text string) { manualUCIMust(t, os.WriteFile(path, []byte(text), 0600)) }
	read := func(path string) []byte {
		t.Helper()
		b, err := os.ReadFile(path)
		manualUCIMust(t, err)
		return b
	}
	saved := map[string][]byte{}
	for _, path := range []string{j.Archive + "/data.wbk", j.Archive + "/uci.wbk", key + "/services.wbk", key + "/journal.wbk"} {
		saved[path] = read(path)
	}
	const target = legacyLogStart + legacyLogStop
	const other = legacyLogStart + "2026/12/29 01:02:04 wellboard 1.0.4 shutting down\n"
	set(f.log, target)
	if _, e := readShutdown(j, key); e == nil {
		t.Fatal("accepted missing proof after activation")
	}
	if r, e := restartPairRules(j, key, true); e != nil || r.resume == nil || r.change != (manualShutdown{}) {
		t.Fatal("lost pre-publication cancellation")
	}
	if _, e := runManualPair(f.etc, j.Archive, key, false); !errors.Is(e, ErrManualTreeChanged) {
		t.Fatal("ordinary preflight accepted a shutdown line")
	}
	for _, tc := range []struct{ name, path, text, original string }{
		{"second line", f.log, target + legacyLogStop, target},
		{"changed prefix", f.log, "X" + target[1:], target},
		{"changed cache", f.etc + "/nikki/run/cache.db", "different", "selected"},
		{"changed state", f.etc + "/wellboard/state.json", "other", "{\"fixture\":1}\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			set(tc.path, tc.text)
			defer set(tc.path, tc.original)
			if !errors.Is(f.seal(ok), ErrManualTreeChanged) {
				t.Fatal("accepted unrelated data change")
			}
			manualUCINotCreated(t, file)
		})
	}
	t.Run("changed during publication", func(t *testing.T) {
		cut := false
		err := f.seal(func() error {
			matches, e := filepath.Glob(key + "/.wb-journal-*/" + shutdownFile)
			manualUCIMust(t, e)
			if len(matches) == 1 && !cut {
				cut = true
				set(f.log, other)
			}
			return nil
		})
		if !cut || err == nil {
			t.Fatal("missed replacement immediately before rename")
		}
		manualUCINotCreated(t, file)
		set(f.log, target)
	})
	t.Run("exclusive lock", func(t *testing.T) {
		dir, e := keepBootOpen(key, true)
		manualUCIMust(t, e)
		defer dir.Close()
		manualUCIMust(t, unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB))
		if !errors.Is(f.seal(ok), ErrRollbackExists) {
			t.Fatal("ignored concurrent operation")
		}
		manualUCINotCreated(t, file)
	})
	cut := false
	if err := f.seal(func() error {
		if !keepMissing(file) {
			cut = true
			return ErrSnapshot
		}
		return nil
	}); err == nil || !cut {
		t.Fatal("missed interruption immediately after publication")
	}
	raw := read(file)
	info, err := os.Lstat(file)
	manualUCIMust(t, err)
	if info.Mode() != 0600 || bytes.Contains(raw, []byte("shutting down")) {
		t.Fatal("unprotected shutdown record")
	}
	change, err := readShutdown(j, key)
	manualUCIMust(t, err)
	if change.Before != f.before[legacyManagerLog] || change.Line != legacyLogStop || change.Journal != f.rec.Journal || change.Pin != j.Pin {
		t.Fatal("wrong shutdown record")
	}
	manualUCIMust(t, f.seal(ok))
	now, err := os.Lstat(file)
	if err != nil || !os.SameFile(info, now) || !bytes.Equal(raw, read(file)) {
		t.Fatal("replaced a published record on retry")
	}
	set(f.log, other)
	if f.seal(ok) == nil || !bytes.Equal(raw, read(file)) {
		t.Fatal("accepted another syntactically valid line")
	}
	for _, resume := range []bool{false, true} {
		rules, e := restartPairRules(j, key, resume)
		manualUCIMust(t, e)
		if _, e := checkManualPairWith(f.etc, j.Archive, key, false, rules); e == nil {
			t.Fatal("restart accepted another line")
		}
	}
	set(f.log, target)
	guard, err := pinShutdown(j, key, ok)
	manualUCIMust(t, err)
	manualUCIMust(t, os.Rename(file, file+".hold"))
	if guard() == nil || f.restore(ok) == nil {
		t.Fatal("lost proof accepted")
	}
	manualUCIMust(t, os.Symlink(file+".hold", file))
	if _, e := readShutdown(j, key); e == nil {
		t.Fatal("linked proof accepted")
	}
	manualUCIMust(t, os.Remove(file))
	manualUCIMust(t, write104(file, raw))
	if guard() == nil {
		t.Fatal("pinned proof replaced")
	}
	wrong := j
	wrong.Pin = strings.Repeat("f", 64)
	if _, e := readShutdown(wrong, key); e == nil {
		t.Fatal("different receipt accepted")
	}
	manualUCIMust(t, os.WriteFile(file, append(bytes.Clone(raw), 'x'), 0600))
	if _, e := readShutdown(j, key); e == nil {
		t.Fatal("damaged proof accepted")
	}
	manualUCIMust(t, os.Remove(file))
	manualUCIMust(t, os.Rename(file+".hold", file))
	for path, b := range saved {
		if !bytes.Equal(b, read(path)) {
			t.Fatal("initial protected records changed")
		}
	}
}

func TestManualShutdownReplay(t *testing.T) {
	ok := func() error { return nil }
	f := newShutdownFixture(t, legacyLogStart)
	const target = legacyLogStart + legacyLogStop
	manualUCIMust(t, os.WriteFile(f.log, []byte(target), 0600))
	manualUCIMust(t, f.seal(ok))
	j, key := f.j, f.rec.KeyDir
	change, err := readShutdown(j, key)
	manualUCIMust(t, err)
	want := maps.Clone(f.before)
	want[legacyManagerLog] = change.After
	var verified manualTree
	_, err = checkManualPairWith(f.etc, j.Archive, key, false, manualPairRules{change: change, verified: &verified})
	if err != nil || !maps.Equal(want, verified) {
		t.Fatal("park verification differs from the sealed origin and stop record", err)
	}
	baseline := manualCrashBaseline()
	manualUCIMust(t, verifyManualRollbackPair(j.Archive, key, j.Scratch, baseline, change))
	other := change
	other.Line = strings.Replace(legacyLogStop, "01:02:03", "01:02:04", 1)
	if verifyManualRollbackPair(j.Archive, key, j.Scratch, baseline, other) == nil {
		t.Fatal("rollback verified a mismatched line while skipping both roots")
	}
	other = change
	other.Before.Digest = strings.Repeat("d", 64)
	if verifyManualRollbackPair(j.Archive, key, j.Scratch, baseline, other) == nil {
		t.Fatal("rollback verified a mismatched prefix")
	}
	verify := func(t *testing.T) {
		t.Helper()
		tree, err := scanManualTree(f.etc)
		if err != nil || !maps.Equal(tree, want) {
			t.Fatal("wrong data, modes, or log after return", err)
		}
		if b, e := os.ReadFile(f.log); e != nil || string(b) != target {
			t.Fatal("shutdown missing or duplicated")
		}
		manualUCINotCreated(t, f.stage)
	}
	for _, n := range []int{0, 1, 2} {
		t.Run([]string{"before moves", "only Nikki moved", "both moved"}[n], func(t *testing.T) {
			before, err := os.Lstat(f.log)
			manualUCIMust(t, err)
			manualUCIMust(t, os.Mkdir(f.stage, 0700))
			for _, root := range []string{"nikki", "wellboard"}[:n] {
				manualUCIMust(t, os.Rename(filepath.Join(f.etc, root), filepath.Join(f.stage, root)))
			}
			if n == 2 {
				log := filepath.Join(f.stage, legacyManagerLog)
				for _, text := range []string{legacyLogStart, legacyLogStart + other.Line + legacyLogStop, strings.Replace(target, "01:02:03", "01:02:04", 1)} {
					manualUCIMust(t, os.WriteFile(log, []byte(text), 0600))
					if f.restore(ok) == nil {
						t.Fatal("accepted substituted parked log")
					}
					if b, e := os.ReadFile(log); e != nil || string(b) != text {
						t.Fatal("altered rejected parked log")
					}
					manualUCINotCreated(t, f.etc+"/nikki")
				}
				manualUCIMust(t, os.WriteFile(log, []byte(target), 0600))
			}
			manualUCIMust(t, f.restore(ok))
			verify(t)
			after, err := os.Lstat(f.log)
			if err != nil || !os.SameFile(before, after) {
				t.Fatal("replaced original log during recovery")
			}
		})
	}
	t.Run("interrupted extraction and idempotent retry", func(t *testing.T) {
		for _, root := range []string{"nikki", "wellboard"} {
			manualUCIMust(t, os.RemoveAll(filepath.Join(f.etc, root)))
		}
		for _, root := range []string{"nikki", "wellboard"} {
			cut := false
			e := f.restore(func() error {
				if !keepMissing(filepath.Join(f.etc, root)) {
					cut = true
					return ErrSnapshot
				}
				return nil
			})
			if !cut || e == nil {
				t.Fatal("did not interrupt return after", root)
			}
		}
		manualUCIMust(t, f.restore(ok))
		verify(t)
		manualUCIMust(t, f.restore(ok))
		verify(t)
	})
	t.Run("original offline backup", func(t *testing.T) {
		dest := filepath.Join(j.Scratch, "independent")
		_, e := restoreManualPair(j.Archive, key, dest)
		manualUCIMust(t, e)
		original, e := scanManualTree(dest)
		if e != nil || !maps.Equal(original, f.before) {
			t.Fatal("offline copy changed", e)
		}
	})
}

func TestManualShutdownUnchanged(t *testing.T) {
	for _, tc := range []struct{ name, prefix string }{{"missing", ""}, {"unchanged", legacyLogStart}} {
		t.Run(tc.name, func(t *testing.T) {
			ok := func() error { return nil }
			f := newShutdownFixture(t, tc.prefix)
			manualUCIMust(t, f.seal(ok))
			change, e := readShutdown(f.j, f.rec.KeyDir)
			if e != nil || change.Line != "" || change.Journal != f.rec.Journal {
				t.Fatal("missing sealed decision for unchanged log", e)
			}
			manualUCIMust(t, f.restore(ok))
			manualUCIMust(t, os.WriteFile(f.log, []byte(tc.prefix+legacyLogStop), 0600))
			if f.restore(ok) == nil {
				t.Fatal("accepted a new line after the sealed decision")
			}
		})
	}
}
