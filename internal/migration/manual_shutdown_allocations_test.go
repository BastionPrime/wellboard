package migration

import (
	"bytes"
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

func TestShutdownHistoricalAllocations(t *testing.T) {
	for _, tc := range []struct {
		name    string
		empty   bool
		unusual bool
		wrong   bool
	}{
		{"ordinary", false, false, false},
		{"empty answers", true, false, false},
		{"dns labels", false, true, false},
		{"historical pool", true, true, false},
		{"automatic group sorts first", true, true, false},
		{"no saved selection", true, true, true},
		{"cursor short of end", true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const size = 4 << 20
			const slots = 5906
			const key = "key-offset-fake-ip"
			var path string
			var saved, end netip.Addr
			f := newShutdownFixtureWithCache(t, legacyLogStart, func(p string) {
				path = p
				config := []byte("profile: {store-fake-ip: true}\ndns: {enable: true, enhanced-mode: fake-ip, fake-ip-range: 198.18.0.1/16}\n")
				manualUCIMust(t, os.WriteFile(filepath.Join(filepath.Dir(p), "config.yaml"), config, 0600))
				db, err := bolt.Open(p, 0644, &bolt.Options{NoStatistics: true, InitialMmapSize: size, Timeout: time.Second})
				manualUCIMust(t, err)
				defer func() { manualUCIMust(t, db.Close()) }()
				manualUCIMust(t, os.Chmod(p, 0644))
				manualUCIMust(t, db.Update(func(tx *bolt.Tx) error {
					selected, err := tx.CreateBucket([]byte("selected"))
					if err != nil {
						return err
					}
					for i := 0; i < 6; i++ {
						value := "automatic"
						if tc.name == "no saved selection" || i == 0 && tc.name == "automatic group sorts first" {
							value = ""
						}
						if err := selected.Put([]byte(fmt.Sprintf("group-%d", i)), []byte(value)); err != nil {
							return err
						}
					}
					pool, err := tx.CreateBucket([]byte("fakeip"))
					if err != nil {
						return err
					}
					end = netip.MustParseAddr("198.18.0.3")
					for n := 1; n <= slots; n++ {
						end = end.Next()
						if n == slots-817 {
							saved = end
						}
						host := fmt.Sprintf("name-%05d.example.invalid", n)
						if tc.empty && (n == 141 || n == 2654 || n == 5557) {
							host = ""
						}
						if tc.unusual {
							switch n {
							case 512, 5180:
								host = fmt.Sprintf("_srv-%d._udp.example.invalid", n)
							case 1090:
								host = "label-.example.invalid"
							}
						}
						if err := pool.Put(end.AsSlice(), []byte(host)); err != nil {
							return err
						}
						if host != "" {
							if err := pool.Put([]byte(host), end.AsSlice()); err != nil {
								return err
							}
						}
					}
					return pool.Put([]byte(key), saved.AsSlice())
				}))
			})
			before := shutdownCacheRead(t, path)
			original, err := os.ReadFile(path)
			manualUCIMust(t, err)
			wantRows := slots*2 + 1
			if tc.empty {
				wantRows -= 3
			}
			if len(original) != size || len(before.rows) != wantRows+6 || before.rows[[2]string{"fakeip", key}] != string(saved.AsSlice()) {
				t.Fatal("wrong archive layout")
			}
			target := end
			if tc.name == "cursor short of end" {
				target = end.Prev()
			}
			manualUCIMust(t, os.WriteFile(f.log, []byte(legacyLogStart+legacyLogStop), 0600))
			shutdownCacheOpen(t, path, func(c *cachefile.CacheFile) { c.FakeIpStore().PutByHost(key, target) })
			after := shutdownCacheRead(t, path)
			updated, err := os.ReadFile(path)
			manualUCIMust(t, err)
			want := maps.Clone(before.rows)
			want[[2]string{"fakeip", key}] = string(target.AsSlice())
			if after.tx-before.tx != 1 || !maps.Equal(want, after.rows) || len(updated) != size || bytes.Equal(original, updated) {
				t.Fatal("expected exactly one cursor transaction")
			}
			replay := replayShutdownCursor(original, netip.MustParsePrefix("198.18.0.1/16"))
			err = f.seal(func() error { return nil })
			t.Logf("rows=%d transaction=1 replay_exact=%t cache_refused=%t", wantRows, bytes.Equal(replay, updated), errors.Is(err, ErrManualCacheChanged))
			if tc.wrong {
				if !errors.Is(err, ErrManualCacheChanged) || bytes.Equal(replay, updated) {
					t.Fatal("wrong cursor was accepted")
				}
				manualUCINotCreated(t, filepath.Join(f.rec.KeyDir, shutdownFile))
				return
			}
			if err != nil || !bytes.Equal(replay, updated) {
				t.Fatalf("verified cursor advance refused: %v", err)
			}
			change, err := readShutdown(f.j, f.rec.KeyDir)
			manualUCIMust(t, err)
			if !change.hasCache() || !change.applyCachePatch(bytes.Clone(original)) {
				t.Fatal("missing sealed cache patch")
			}
			if tc.empty && tc.unusual {
				testShutdownCacheReturn(t, f, change, original, updated)
			}
		})
	}
}
