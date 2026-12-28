package migration

import (
	"bytes"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"

	bolt "github.com/metacubex/bbolt"
	"golang.org/x/sys/unix"
)

func manualSelectorFixture(t *testing.T) (root, path string) {
	t.Helper()
	root = filepath.Join(t.TempDir(), "restored")
	dir := filepath.Join(root, "nikki", "run")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return root, filepath.Join(dir, manualSelectorCacheName)
}

func manualSelectorFixtureDB(t *testing.T, path string, fill func(*bolt.Tx) error) {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("fixture requires a root-owned cache")
	}
	db, err := bolt.Open(path, 0600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	err = db.Update(fill)
	if closeErr := db.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestReadManualSelectorCacheExact(t *testing.T) {
	root, path := manualSelectorFixture(t)
	manualSelectorFixtureDB(t, path, func(tx *bolt.Tx) error {
		bucket, err := tx.CreateBucket([]byte("selected"))
		if err != nil {
			return err
		}
		for _, row := range [][2]string{{"Group", "Node"}, {"Group ", " Node "}, {"other", "unused"}} {
			if err := bucket.Put([]byte(row[0]), []byte(row[1])); err != nil {
				return err
			}
		}
		return nil
	})
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var initial, after unix.Stat_t
	if err := unix.Stat(path, &initial); err != nil {
		t.Fatal(err)
	}
	got, err := readManualSelectorCache(root, []string{"Group ", "missing", "Group", "group", "Group"})
	if err != nil || !maps.Equal(got, map[string]string{"Group": "Node", "Group ": " Node "}) {
		t.Fatalf("exact lookup failed: %v", err)
	}
	if err := unix.Stat(path, &after); err != nil {
		t.Fatal(err)
	}
	if !manualSelectorSameFile(initial, after) || initial.Atim != after.Atim {
		t.Fatal("read changed cache metadata")
	}
	data, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, data) {
		t.Fatalf("cache bytes changed: %v", err)
	}
}

func TestReadManualSelectorCacheMissing(t *testing.T) {
	for _, missing := range []string{"file", "run", "bucket", "key"} {
		t.Run(missing, func(t *testing.T) {
			root, path := manualSelectorFixture(t)
			switch missing {
			case "run":
				if err := os.Remove(filepath.Dir(path)); err != nil {
					t.Fatal(err)
				}
			case "bucket", "key":
				manualSelectorFixtureDB(t, path, func(tx *bolt.Tx) error {
					if missing == "bucket" {
						return nil
					}
					_, err := tx.CreateBucket([]byte("selected"))
					return err
				})
			}
			got, err := readManualSelectorCache(root, []string{"missing"})
			if err != nil || len(got) != 0 {
				t.Fatalf("missing %s: len=%d err=%v", missing, len(got), err)
			}
			if missing == "file" || missing == "run" {
				if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("cache should remain absent: %v", err)
				}
			}
		})
	}
}

func TestReadManualSelectorCacheUnsafe(t *testing.T) {
	for _, name := range []string{"etc", "relative", "root-link", "run-link", "file-link", "writable-run", "writable-file", "hardlink", "fifo", "directory", "wrong-owner", "oversized", "corrupt"} {
		t.Run(name, func(t *testing.T) {
			root, path := manualSelectorFixture(t)
			var err error
			switch name {
			case "etc":
				root = "/etc/restored"
			case "relative":
				root = "restored"
			case "root-link":
				alias := filepath.Join(t.TempDir(), "restored")
				err = os.Symlink(root, alias)
				root = alias
			case "run-link":
				dir := filepath.Dir(path)
				if err := os.Remove(dir); err != nil {
					t.Fatal(err)
				}
				err = os.Symlink(t.TempDir(), dir)
			case "file-link":
				err = os.Symlink(filepath.Join(t.TempDir(), "missing"), path)
			case "writable-run":
				err = os.Chmod(filepath.Dir(path), 0770)
			case "fifo":
				err = unix.Mkfifo(path, 0600)
			case "directory":
				err = os.Mkdir(path, 0700)
			default:
				if name != "wrong-owner" {
					manualSelectorFixtureDB(t, path, func(*bolt.Tx) error { return nil })
				} else if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
					t.Fatal(err)
				}
				switch name {
				case "writable-file":
					err = os.Chmod(path, 0602)
				case "hardlink":
					err = os.Link(path, path+".link")
				case "wrong-owner":
					if os.Geteuid() == 0 {
						err = os.Chown(path, 65534, -1)
					}
				case "oversized":
					err = os.Truncate(path, manualSelectorCacheMax+1)
				case "corrupt":
					err = os.WriteFile(path, make([]byte, 8192), 0600)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			if got, err := readManualSelectorCache(root, []string{"Group"}); got != nil || err != ErrNikkiRules104 {
				t.Fatalf("expected sanitized rejection, len=%d err=%v", len(got), err)
			}
		})
	}
}

func TestReadManualSelectorCacheNestedKey(t *testing.T) {
	root, path := manualSelectorFixture(t)
	manualSelectorFixtureDB(t, path, func(tx *bolt.Tx) error {
		selected, err := tx.CreateBucket([]byte("selected"))
		if err != nil {
			return err
		}
		if err := selected.Put([]byte("Group"), []byte("Node")); err != nil {
			return err
		}
		_, err = selected.CreateBucket([]byte("nested"))
		return err
	})
	got, err := readManualSelectorCache(root, []string{"Group"})
	if err != nil || len(got) != 1 || got["Group"] != "Node" {
		t.Fatalf("lookup of requested key failed: %v", err)
	}
	if got, err := readManualSelectorCache(root, []string{"Group", "nested"}); got != nil || err != ErrNikkiRules104 {
		t.Fatalf("expected rejection without partial results, len=%d err=%v", len(got), err)
	}
}

func TestReadManualSelectorCacheLock(t *testing.T) {
	root, path := manualSelectorFixture(t)
	manualSelectorFixtureDB(t, path, func(*bolt.Tx) error { return nil })
	lock, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if got, err := readManualSelectorCache(root, []string{"Group"}); got != nil || err != ErrNikkiRules104 {
		t.Fatalf("expected lock rejection, len=%d err=%v", len(got), err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("exclusive lock was not rejected promptly")
	}
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if _, err := readManualSelectorCache(root, []string{"Group"}); err != nil {
		t.Fatalf("read after unlocking failed: %v", err)
	}
}

func TestReadManualSelectorCacheChanged(t *testing.T) {
	_, path := manualSelectorFixture(t)
	manualSelectorFixtureDB(t, path, func(*bolt.Tx) error { return nil })
	fd, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	var initial unix.Stat_t
	if err := unix.Fstat(fd, &initial); err != nil {
		t.Fatal(err)
	}
	checks := 0
	got, err := readManualSelectorBolt(fd, initial, func() bool {
		checks++
		if checks == 2 {
			if err := os.Rename(path, path+".old"); err != nil {
				t.Fatal(err)
			}
			manualSelectorFixtureDB(t, path, func(*bolt.Tx) error { return nil })
		}
		var current unix.Stat_t
		return unix.Lstat(path, &current) == nil && manualSelectorSameFile(initial, current)
	}, []string{"Group"})
	if checks != 2 || got != nil || err != ErrNikkiRules104 {
		t.Fatalf("expected rejection after replacement, checks=%d len=%d err=%v", checks, len(got), err)
	}
}
