package migration

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestWatchFiles104(t *testing.T) {
	etc := legacyBootFixture104(t)
	script := filepath.Join(etc, "init.d", WatchService104)
	link := filepath.Join(etc, "rc.d", "S17"+WatchService104)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(script, []byte("foreign"), 0755))
	if watchFiles104(etc, true) == nil {
		t.Fatal("foreign script")
	}
	if b, err := os.ReadFile(script); err != nil || string(b) != "foreign" {
		t.Fatal("overwrote script")
	}
	must(os.Remove(script))
	must(os.Symlink("../init.d/"+WatchService104, link))
	if watchFiles104(etc, true) == nil {
		t.Fatal("dangling link")
	}
	must(os.Remove(link))
	must(watchFiles104(etc, true))
	must(os.Remove(link))
	must(watchFiles104(etc, true))
	must(watchFiles104(etc, false))
	must(os.Chmod(script, 0777))
	if watchFiles104(etc, false) == nil {
		t.Fatal("unsafe mode")
	}
}

func TestWatchBeforeMutation104(t *testing.T) {
	tr, _ := trialFixture104(t)
	etc := filepath.Dir(tr.slot)
	called := false
	off := func() error { return nil }
	err := saveOrRollback104(etc, off, func() error { return checkRestored104(etc) }, tr.stage, func() error {
		called = true
		if checkRestored104(etc) != nil {
			t.Fatal("changed before watch")
		}
		return ErrSnapshot
	})
	if !called || !errors.Is(err, ErrReverted104) || checkRestored104(etc) != nil {
		t.Fatal(err)
	}
}
