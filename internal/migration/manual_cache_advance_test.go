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

	"github.com/metacubex/mihomo/component/profile/cachefile"
)

func TestManualCacheAdvance(t *testing.T) {
	const offset = "key-offset-fake-ip"
	for _, tc := range []struct {
		name string
		last byte
		deny bool
	}{
		{"after fifteen lookups", 19, false},
		{"short of last mapping", 18, true},
		{"beyond last mapping", 20, true},
		{"changed choice", 19, true},
		{"disabled DNS", 19, true},
		{"another pool", 19, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			addr := func(n byte) netip.Addr { return netip.AddrFrom4([4]byte{198, 18, 0, n}) }
			var path string
			f := newShutdownFixtureWithCache(t, legacyLogStart, func(p string) {
				path = p
				prefix := "198.18.0.1/16"
				if tc.name == "another pool" {
					prefix = "198.19.0.1/16"
				}
				cfg := fmt.Sprintf("profile: {store-fake-ip: true}\ndns: {enable: %t, enhanced-mode: fake-ip, fake-ip-range: %s}\n", tc.name != "disabled DNS", prefix)
				manualUCIMust(t, os.WriteFile(filepath.Join(filepath.Dir(p), "config.yaml"), []byte(cfg), 0600))
				shutdownCacheOpen(t, p, func(c *cachefile.CacheFile) {
					c.SetSelected("menu", "automatic")
					c.SetSubscriptionInfo("feed", "initial")
					pool := c.FakeIpStore()
					for i := byte(4); i <= 19; i++ {
						host := fmt.Sprintf("dns-%02d.example.invalid", i)
						pool.PutByIP(addr(i), host)
						pool.PutByHost(host, addr(i))
						if i == 4 {
							pool.PutByHost(offset, addr(i))
						}
					}
				})
				manualUCIMust(t, os.Chmod(p, 0644))
			})
			before := shutdownCacheRead(t, path)
			original, err := os.ReadFile(path)
			manualUCIMust(t, err)
			manualUCIMust(t, os.WriteFile(f.log, []byte(legacyLogStart+legacyLogStop), 0600))
			shutdownCacheOpen(t, path, func(c *cachefile.CacheFile) {
				c.FakeIpStore().PutByHost(offset, addr(tc.last))
				if tc.name == "changed choice" {
					c.SetSelected("menu", "DIRECT")
				}
			})
			after := shutdownCacheRead(t, path)
			updated, err := os.ReadFile(path)
			manualUCIMust(t, err)
			want := maps.Clone(before.rows)
			want[[2]string{"fakeip", offset}] = string(addr(tc.last).AsSlice())
			txs := 1
			if tc.name == "changed choice" {
				want[[2]string{"selected", "menu"}] = "DIRECT"
				txs++
			}
			if len(before.rows) != 35 || after.tx-before.tx != txs || !maps.Equal(want, after.rows) || bytes.Equal(original, updated) {
				t.Fatal("unexpected cache fixture")
			}
			err = f.seal(func() error { return nil })
			if tc.deny {
				if !errors.Is(err, ErrManualCacheChanged) {
					t.Fatal("expected refusal", err)
				}
				manualUCINotCreated(t, filepath.Join(f.rec.KeyDir, shutdownFile))
				return
			}
			if err != nil {
				t.Fatalf("one verified cursor advance: %v", err)
			}
			s, err := readShutdown(f.j, f.rec.KeyDir)
			manualUCIMust(t, err)
			testShutdownCacheReturn(t, f, s, original, updated)
		})
	}
}
