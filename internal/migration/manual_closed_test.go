package migration

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	bolt "github.com/metacubex/bbolt"
)

func TestClosedStopInventory(t *testing.T) {
	for _, kind := range []string{"closed", "open", "legacy journal", "unrelated history", "wrong ID", "active", "sealed", "commit", "late marker", "changed receipt"} {
		t.Run(kind, func(t *testing.T) {
			root, control, id, key, j := manualInspectionFixture(t, kind != "legacy journal")
			mark := filepath.Join(control, "stopping.json")
			closed := manualClosedPath(control, key)
			if kind != "open" {
				manualUCIMust(t, os.Rename(mark, closed))
				mark = closed
			}
			var syncDir func(*os.File) error
			switch kind {
			case "commit":
				syncDir = func(*os.File) error { t.Fatal("unexpected commit"); return nil }
			case "wrong ID":
				id = strings.Repeat("d", 32)
			case "active":
				manualUCIMust(t, write104(filepath.Join(control, "active.json"), []byte("busy")))
			case "sealed":
				manualUCIMust(t, write104(filepath.Join(key, shutdownFile), []byte("sealed")))
			case "unrelated history":
				prior := strings.Repeat("e", 32)
				manualUCIMust(t, write104(filepath.Join(control, "retired-"+prior), []byte(prior)))
			}
			before, err := os.Lstat(mark)
			manualUCIMust(t, err)
			calls := 0
			check := func() error { return nil }
			inspect := func(got manualJournal, k string, guard func() error) error {
				calls++
				if got != j || k != key || guard() != nil {
					t.Fatal("wrong journal")
				}
				switch kind {
				case "late marker":
					manualUCIMust(t, write104(filepath.Join(control, "stopping.json"), []byte("unexpected")))
				case "changed receipt":
					manualUCIMust(t, os.Remove(filepath.Join(j.Receipt, "arch")))
				}
				return nil
			}
			err = withStopMarker(root, control, id, check, inspect, true, syncDir)
			ok := kind == "closed" || kind == "unrelated history"
			entered := ok || kind == "late marker" || kind == "changed receipt"
			if (err == nil) != ok || (calls == 1) != entered {
				t.Fatalf("unexpected result %v, calls=%d", err, calls)
			}
			after, err := os.Lstat(mark)
			if err != nil || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
				t.Fatal("inspection changed marker")
			}
			if ok && withManualStopInventory(root, control, id, check, inspect) == nil {
				t.Fatal("open inspection accepted closed return")
			}
		})
	}
}

func TestClosedStopCacheDiff(t *testing.T) {
	for _, kind := range []string{"same", "cursor", "selected", "missing", "new", "mapping", "other", "sequence", "nested", "absent"} {
		t.Run(kind, func(t *testing.T) {
			tmp := t.TempDir()
			for i, root := range []string{tmp, filepath.Join(tmp, "current")} {
				dir := filepath.Join(root, "restored/nikki/run")
				manualUCIMust(t, os.MkdirAll(dir, 0700))
				if i == 1 && kind == "absent" {
					continue
				}
				manualSelectorFixtureDB(t, filepath.Join(dir, "cache.db"), func(tx *bolt.Tx) error {
					for _, name := range []string{"selected", "fakeip", "storage"} {
						b, err := tx.CreateBucket([]byte(name))
						if err != nil {
							return err
						}
						if i == 1 && name == "selected" && kind == "missing" {
							continue
						}
						val := "private-value"
						if i == 1 && kind == "selected" && name == "selected" {
							val = "DIRECT"
						}
						if err := b.Put([]byte("private-key"), []byte(val)); err != nil {
							return err
						}
					}
					if i == 1 {
						switch kind {
						case "new":
							return tx.Bucket([]byte("selected")).Put([]byte("x"), []byte("y"))
						case "cursor":
							return tx.Bucket([]byte("fakeip")).Put([]byte("key-offset-fake-ip"), []byte{198, 18, 0, 3})
						case "mapping":
							return tx.Bucket([]byte("fakeip")).Put([]byte("private-key"), []byte{198, 18, 0, 3})
						case "other":
							return tx.Bucket([]byte("storage")).Put([]byte("key-offset-fake-ip"), []byte("other"))
						case "sequence":
							return tx.Bucket([]byte("selected")).SetSequence(3)
						case "nested":
							_, err := tx.Bucket([]byte("selected")).CreateBucket([]byte("inner"))
							return err
						}
					}
					return nil
				})
			}
			got, err := compareCacheCopies(tmp)
			if kind == "absent" || kind == "nested" {
				if !errors.Is(err, ErrNikkiRules104) || got != (ManualCacheDiff{}) {
					t.Fatal("accepted incomplete inventory")
				}
				return
			}
			manualUCIMust(t, err)
			want := ManualCacheDiff{CacheCompared: true, CacheSelected: 1}
			switch kind {
			case "cursor":
				want.CachePoolStateDelta = 1
			case "selected", "missing", "new":
				want.CacheSelectionDelta = 1
				if kind == "missing" {
					want.CacheSelected = 0
				} else if kind == "new" {
					want.CacheSelected = 2
				}
			case "mapping":
				want.CachePoolDataDelta = 1
			case "other":
				want.CacheOtherDelta = 1
			case "sequence":
				want.CacheBucketDelta = 1
			}
			if got != want {
				t.Fatalf("incorrect diff %+v", got)
			}
			encoded, err := json.Marshal(got)
			if err != nil || bytes.Contains(encoded, []byte("private")) || bytes.Contains(encoded, []byte("DIRECT")) {
				t.Fatal("leaked cache contents")
			}
		})
	}
}
