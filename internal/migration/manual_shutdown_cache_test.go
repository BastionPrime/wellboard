package migration

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	bolt "github.com/metacubex/bbolt"
	"github.com/metacubex/mihomo/component/profile/cachefile"
)

func shutdownCacheOpen(t *testing.T, path string, write func(*cachefile.CacheFile)) {
	t.Helper()
	db, err := bolt.Open(path, 0644, &bolt.Options{Timeout: time.Second, NoStatistics: true})
	manualUCIMust(t, err)
	defer func() { manualUCIMust(t, db.Close()) }()
	write(&cachefile.CacheFile{DB: db})
}

type shutdownCacheState struct {
	tx   int
	rows map[[2]string]string
}

func shutdownCacheRead(t *testing.T, path string) shutdownCacheState {
	t.Helper()
	db, err := bolt.Open(path, 0, &bolt.Options{ReadOnly: true, Timeout: time.Second})
	manualUCIMust(t, err)
	defer func() { manualUCIMust(t, db.Close()) }()
	s := shutdownCacheState{rows: make(map[[2]string]string)}
	manualUCIMust(t, db.View(func(tx *bolt.Tx) error {
		s.tx = tx.ID()
		return tx.ForEach(func(name []byte, bucket *bolt.Bucket) error {
			return bucket.ForEach(func(k, v []byte) error {
				s.rows[[2]string{string(name), string(k)}] = string(v)
				return nil
			})
		})
	}))
	return s
}

func TestManualShutdownCacheWrites(t *testing.T) {
	const offset = "key-offset-fake-ip"
	first := netip.MustParseAddr("198.18.0.4")
	for _, tc := range []struct {
		name     string
		pairs    int
		cursor   bool
		advance  bool
		change   string
		expectTx int
	}{
		{"control", 0, false, false, "", 0},
		{"save identical offset", 0, true, false, "", 1},
		{"lookup", 1, false, false, "", 2},
		{"lookup then save", 1, true, true, "", 3},
		{"save then fifteen lookups", 15, true, false, "", 31},
		{"selector changed to DIRECT", 0, false, false, "selected", 1},
		{"subscription changed", 0, false, false, "subscriptioninfo", 1},
		{"cursor changed", 0, false, false, "cursor", 1},
		{"persistence off", 0, true, false, "disabled", 1},
		{"missing shutdown line", 0, true, false, "no log", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var path string
			f := newShutdownFixtureWithCache(t, legacyLogStart, func(p string) {
				path = p
				config := filepath.Join(filepath.Dir(p), "config.yaml")
				cfg := fmt.Sprintf("mode: rule\nprofile:\n  store-fake-ip: %t\n", tc.change != "disabled")
				manualUCIMust(t, os.WriteFile(config, []byte(cfg), 0600))
				shutdownCacheOpen(t, path, func(c *cachefile.CacheFile) {
					c.SetSelected("menu", "automatic")
					c.SetSubscriptionInfo("feed", "initial")
					s := c.FakeIpStore()
					s.PutByIP(first, "first.example.invalid")
					s.PutByHost("first.example.invalid", first)
					s.PutByHost(offset, first)
				})
				manualUCIMust(t, os.Chmod(path, 0644))
			})
			read := func(file string) []byte {
				t.Helper()
				data, err := os.ReadFile(file)
				manualUCIMust(t, err)
				return data
			}
			key, j := f.rec.KeyDir, f.j
			sealed := map[string][]byte{}
			for _, name := range []string{j.Archive + "/data.wbk", j.Archive + "/uci.wbk", key + "/journal.wbk", key + "/services.wbk"} {
				sealed[name] = read(name)
			}
			before := shutdownCacheRead(t, path)
			original := read(path)
			want := maps.Clone(before.rows)
			if len(want) != 5 || want[[2]string{"selected", "menu"}] != "automatic" || want[[2]string{"subscriptioninfo", "feed"}] != "initial" || want[[2]string{"fakeip", offset}] != string(first.AsSlice()) {
				t.Fatal("incomplete cache fixture")
			}
			log := legacyLogStart
			if tc.change != "no log" {
				log += legacyLogStop
			}
			manualUCIMust(t, os.WriteFile(f.log, []byte(log), 0600))
			shutdownCacheOpen(t, path, func(c *cachefile.CacheFile) {
				s := c.FakeIpStore()
				if tc.cursor && !tc.advance {
					s.PutByHost(offset, first)
				}
				ip := first
				for i := 0; i < tc.pairs; i++ {
					host := fmt.Sprintf("new-%d.example.invalid", i)
					ip = ip.Next()
					s.PutByIP(ip, host)
					s.PutByHost(host, ip)
					want[[2]string{"fakeip", string(ip.AsSlice())}] = host
					want[[2]string{"fakeip", host}] = string(ip.AsSlice())
				}
				if tc.advance {
					s.PutByHost(offset, ip)
					want[[2]string{"fakeip", offset}] = string(ip.AsSlice())
				}
				switch tc.change {
				case "cursor":
					s.PutByHost(offset, first.Next())
					want[[2]string{"fakeip", offset}] = string(first.Next().AsSlice())
				case "selected":
					c.SetSelected("menu", "DIRECT")
					want[[2]string{"selected", "menu"}] = "DIRECT"
				case "subscriptioninfo":
					c.SetSubscriptionInfo("feed", "replacement")
					want[[2]string{"subscriptioninfo", "feed"}] = "replacement"
				}
			})
			after := shutdownCacheRead(t, path)
			updated := read(path)
			if after.tx-before.tx != tc.expectTx || !maps.Equal(want, after.rows) || bytes.Equal(original, updated) != (tc.expectTx == 0) {
				t.Fatalf("unexpected database mutation, tx delta=%d", after.tx-before.tx)
			}
			ok := func() error { return nil }
			err := f.seal(ok)
			t.Logf("transactions=%d extra_rows=%d logical_match=%t byte_match=%t cache_refusal=%t", after.tx-before.tx, len(after.rows)-len(before.rows), maps.Equal(before.rows, after.rows), bytes.Equal(original, updated), errors.Is(err, ErrManualCacheChanged))
			if tc.change == "" && tc.expectTx <= 1 {
				manualUCIMust(t, err)
				change, err := readShutdown(j, key)
				if err != nil || change.Line != legacyLogStop || change.hasCache() != (tc.expectTx == 1) {
					t.Fatal("wrong shutdown decision", err)
				}
				if tc.expectTx == 1 {
					testShutdownCacheReturn(t, f, change, original, updated)
				}
			} else {
				if !errors.Is(err, ErrManualCacheChanged) {
					t.Fatalf("expected a cache-specific refusal, got %v", err)
				}
				manualUCINotCreated(t, filepath.Join(key, shutdownFile))
				if tc.change == "" {
					rules, err := restartPairRules(j, key, true)
					manualUCIMust(t, err)
					report, err := checkManualPairWith(f.etc, j.Archive, key, false, rules)
					if err != nil || !report.RestoreVerified || report.InstallAuthorized {
						t.Fatal("refusal prevented safe cancellation", err)
					}
				}
			}
			for file, data := range sealed {
				if !bytes.Equal(data, read(file)) {
					t.Fatal("modified original records")
				}
			}
			if !bytes.Equal(updated, read(path)) || string(read(f.log)) != log {
				t.Fatal("modified stopped files")
			}
		})
	}
}

func testShutdownCacheReturn(t *testing.T, f shutdownFixture, change manualShutdown, original, updated []byte) {
	t.Helper()
	j, key := f.j, f.rec.KeyDir
	ok := func() error { return nil }
	file := filepath.Join(f.etc, shutdownCachePath)
	read := func(path string) []byte {
		t.Helper()
		b, err := os.ReadFile(path)
		manualUCIMust(t, err)
		return b
	}
	record := filepath.Join(key, shutdownFile)
	raw := read(record)
	if len(raw) >= journalLimit || bytes.Contains(raw, []byte("example.invalid")) || bytes.Contains(raw, []byte(change.CachePatch)) {
		t.Fatal("invalid protected record")
	}
	t.Logf("cache_bytes=%d sealed_record_bytes=%d", len(original), len(raw))
	manualUCIMust(t, f.seal(ok))
	if !bytes.Equal(raw, read(record)) {
		t.Fatal("republished the shutdown record")
	}
	var verified manualTree
	_, err := checkManualPairWith(f.etc, j.Archive, key, false, manualPairRules{change: change, verified: &verified})
	manualUCIMust(t, err)
	want, err := scanManualTree(f.etc)
	manualUCIMust(t, err)
	if !maps.Equal(want, verified) || verified[shutdownCachePath].Mode != 0644 {
		t.Fatal("park manifest differs from stopped state")
	}
	manualUCIMust(t, verifyManualRollbackPair(j.Archive, key, j.Scratch, manualCrashBaseline(), change))
	corrupt := change
	patch, err := base64.StdEncoding.DecodeString(change.CachePatch)
	manualUCIMust(t, err)
	patch[2] ^= 1
	corrupt.CachePatch = base64.StdEncoding.EncodeToString(patch)
	if verifyManualRollbackPair(j.Archive, key, j.Scratch, manualCrashBaseline(), corrupt) == nil {
		t.Fatal("skipped verification of the cache patch with no roots selected")
	}
	manualUCIMust(t, os.Mkdir(f.stage, 0700))
	manualUCIMust(t, os.Rename(filepath.Join(f.etc, "nikki"), filepath.Join(f.stage, "nikki")))
	parked := filepath.Join(f.stage, shutdownCachePath)
	manualUCIMust(t, os.WriteFile(parked, original, 0644))
	if f.restore(ok) == nil || !bytes.Equal(original, read(parked)) {
		t.Fatal("accepted or overwrote an incorrect parked cache")
	}
	manualUCINotCreated(t, file)
	manualUCIMust(t, os.WriteFile(parked, updated, 0644))
	manualUCIMust(t, f.restore(ok))
	if !bytes.Equal(updated, read(file)) {
		t.Fatal("lost parked cache bytes")
	}
	for _, name := range []string{"nikki", "wellboard"} {
		manualUCIMust(t, os.RemoveAll(filepath.Join(f.etc, name)))
	}
	manualUCINotCreated(t, f.stage)
	manualUCIMust(t, os.Rename(record, record+".hold"))
	if f.restore(ok) == nil {
		t.Fatal("missing proof allowed extraction")
	}
	manualUCINotCreated(t, file)
	manualUCIMust(t, os.Rename(record+".hold", record))
	cut := false
	if f.restore(func() error {
		if !keepMissing(file) {
			cut = true
			return ErrSnapshot
		}
		return nil
	}) == nil || !cut || !bytes.Equal(updated, read(file)) {
		t.Fatal("interrupted extraction lost the stopped cache")
	}
	manualUCIMust(t, f.restore(ok))
	manualUCIMust(t, f.restore(ok))
	got, err := scanManualTree(f.etc)
	manualUCIMust(t, err)
	if !maps.Equal(got, want) || !bytes.Equal(updated, read(file)) {
		t.Fatal("restored tree differs from stopped state")
	}
	dest := filepath.Join(j.Scratch, "independent")
	_, err = restoreManualPair(j.Archive, key, dest)
	manualUCIMust(t, err)
	if !bytes.Equal(original, read(filepath.Join(dest, shutdownCachePath))) {
		t.Fatal("offline backup changed")
	}
}

func TestManualShutdownCacheLarge(t *testing.T) {
	const size = 4 << 20
	const pairs = 8192
	const key = "key-offset-fake-ip"
	var db *bolt.DB
	defer func() {
		if db != nil {
			db.Close()
		}
	}()
	var path string
	var original []byte
	ip := netip.MustParseAddr("198.18.0.3")
	f := newShutdownFixtureWithCache(t, legacyLogStart, func(p string) {
		path = p
		manualUCIMust(t, os.WriteFile(filepath.Join(filepath.Dir(p), "config.yaml"), []byte("profile: {store-fake-ip: true}\n"), 0600))
		var err error
		db, err = bolt.Open(path, 0644, &bolt.Options{NoStatistics: true, InitialMmapSize: size, Timeout: time.Second})
		manualUCIMust(t, err)
		manualUCIMust(t, os.Chmod(path, 0644))
		manualUCIMust(t, db.Update(func(tx *bolt.Tx) error {
			selection, e := tx.CreateBucket([]byte("selected"))
			if e != nil {
				return e
			}
			for i := 0; i < 6; i++ {
				if e = selection.Put([]byte(fmt.Sprintf("group-%d", i)), []byte("automatic")); e != nil {
					return e
				}
			}
			pool, e := tx.CreateBucket([]byte("fakeip"))
			if e != nil {
				return e
			}
			for i := 0; i < pairs; i++ {
				ip = ip.Next()
				host := []byte(fmt.Sprintf("fixture-%05d.example.invalid", i))
				if e = pool.Put(ip.AsSlice(), host); e != nil {
					return e
				}
				if e = pool.Put(host, ip.AsSlice()); e != nil {
					return e
				}
			}
			return pool.Put([]byte(key), ip.AsSlice())
		}))
		cache := cachefile.CacheFile{DB: db}
		for i := 0; i < 4; i++ {
			cache.FakeIpStore().PutByHost(key, ip)
		}
		original, err = os.ReadFile(path)
		manualUCIMust(t, err)
		if len(original) != size {
			t.Fatalf("expected a 4 MiB multi-page database, got %d bytes", len(original))
		}
	})
	manualUCIMust(t, os.WriteFile(f.log, []byte(legacyLogStart+legacyLogStop), 0600))
	cache := cachefile.CacheFile{DB: db}
	cache.FakeIpStore().PutByHost(key, ip)
	manualUCIMust(t, db.Close())
	db = nil
	updated, err := os.ReadFile(path)
	manualUCIMust(t, err)
	if len(updated) != size || bytes.Equal(original, updated) || !bytes.Equal(replayShutdownOffset(original), updated) {
		t.Fatal("live database and isolated replay differ")
	}
	var swapped bool
	proof := filepath.Join(f.rec.KeyDir, shutdownFile)
	err = f.seal(func() error {
		files, e := filepath.Glob(filepath.Join(f.rec.KeyDir, ".wb-journal-*", shutdownFile))
		manualUCIMust(t, e)
		if len(files) == 1 && !swapped {
			swapped = true
			manualUCIMust(t, os.WriteFile(path+".new", updated, 0644))
			manualUCIMust(t, os.Chmod(path+".new", 0644))
			manualUCIMust(t, os.Rename(path+".new", path))
		}
		return nil
	})
	if !swapped || !errors.Is(err, ErrManualTreeChanged) {
		t.Fatal("expected refusal on cache replacement during publication", err)
	}
	manualUCINotCreated(t, proof)
	ok := func() error { return nil }
	manualUCIMust(t, f.seal(ok))
	change, err := readShutdown(f.j, f.rec.KeyDir)
	manualUCIMust(t, err)
	if !change.hasCache() || !change.applyCachePatch(bytes.Clone(original)) {
		t.Fatal("missing usable cache proof")
	}
	info, err := os.Stat(proof)
	manualUCIMust(t, err)
	t.Logf("cache_bytes=%d records=%d sealed_record_bytes=%d swapped_refused=%t", len(updated), len(shutdownCacheRead(t, path).rows), info.Size(), swapped)
	manualUCIMust(t, os.RemoveAll(filepath.Join(f.etc, "nikki")))
	manualUCIMust(t, f.restore(ok))
	got, err := os.ReadFile(path)
	manualUCIMust(t, err)
	if !bytes.Equal(got, updated) {
		t.Fatal("large cache differs after recovery without parking")
	}
}
