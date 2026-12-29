package migration

import (
	"bytes"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/metacubex/mihomo/component/profile/cachefile"
	"github.com/wellboard/wellboard/internal/store"
)

func TestShutdownHistory(t *testing.T) {
	home := manualWorkspaceTestHome(t, 0700)
	control, err := manualWorkspace(home, true)
	manualUCIMust(t, err)
	base := filepath.Dir(control)
	etc, _ := manualTreeFixture(t)
	const auth = `auth: enabled, ubus login as "root" via http://127.0.0.1/ubus`
	const listen = "wellboard dev listening on 127.0.0.1:8090 (state=/etc/wellboard templates=/usr/share/wellboard/templates)"
	start := func(stamp string) string { return stamp + auth + "\n" + stamp + listen + "\n" }
	initial := start("2026/12/29 02:00:00 ")
	restarted := initial + "2026/12/29 02:02:03 wellboard dev shutting down\n" + start("2026/12/29 02:02:30 ")
	log := filepath.Join(etc, legacyManagerLog)
	manualUCIMust(t, write104(log, []byte(initial)))
	config := filepath.Join(etc, "nikki/run/config.yaml")
	manualUCIMust(t, os.WriteFile(config, []byte("profile: {store-fake-ip: true}\ndns: {enable: true, enhanced-mode: fake-ip}\n"), 0600))
	cache := filepath.Join(etc, shutdownCachePath)
	const offset = "key-offset-fake-ip"
	addr := func(n byte) netip.Addr { return netip.AddrFrom4([4]byte{198, 18, 0, n}) }
	shutdownCacheOpen(t, cache, func(c *cachefile.CacheFile) {
		c.SetSelected("group", "one")
		c.SetSelected("menu", "group")
		p := c.FakeIpStore()
		for i := byte(4); i < 17; i++ {
			name := fmt.Sprintf("old-%02d.invalid", i)
			p.PutByIP(addr(i), name)
			p.PutByHost(name, addr(i))
		}
		p.PutByHost(offset, addr(6))
	})
	manualUCIMust(t, os.Chmod(cache, 0644))
	read := func() (ServicePIDs104, error) {
		return ServicePIDs104{Nikki: 43, NikkiSupervisor: 42, WellBoard: 45, NikkiPolicy: strings.Repeat("a", 64), NikkiLAN: "br-lan"}, nil
	}
	ok := func() error { return nil }
	first, err := prepareManualBackup(home, etc, read, ok)
	manualUCIMust(t, err)
	archive, key, err := preparedManualPaths(control, first.ID)
	manualUCIMust(t, err)
	plan, err := savedManualServices(key)
	manualUCIMust(t, err)
	slot, scratch := manualInstallDirs(control, first.ID)
	j := manualJournal{Root: home, Archive: archive, Slot: slot, Scratch: scratch, Services: plan, TrackShutdown: true,
		Backup: filepath.Join(home, "program"), Kit: filepath.Join(home, "kit"), Receipt: filepath.Join(base, "wb-receipt-"+first.ID),
		ProgramSHA: strings.Repeat("a", 64), ControllerSHA: strings.Repeat("b", 64), Pin: strings.Repeat("c", 64)}
	for _, d := range []string{j.Backup, j.Kit, j.Receipt} {
		manualUCIMust(t, os.Mkdir(d, 0700))
	}
	manualUCIMust(t, writeManualJournal(key, j))
	manualUCIMust(t, armManualJournal(control, key))
	for _, phase := range []manualStage{manualRestored, manualStarting, manualChecking, manualClosed} {
		manualUCIMust(t, advanceManualMarker(control, key, phase, sync104))
	}
	manualUCIMust(t, os.WriteFile(log, []byte(restarted), 0600))
	shutdownCacheOpen(t, cache, func(c *cachefile.CacheFile) {
		p := c.FakeIpStore()
		p.PutByHost(offset, addr(8))
		for i := byte(9); i <= 11; i++ {
			name := fmt.Sprintf("new-%02d.invalid", i)
			p.DelByIP(addr(i))
			p.PutByIP(addr(i), name)
			p.PutByHost(name, addr(i))
		}
		c.SetSelected("group", "")
	})
	second, err := prepareManualBackup(home, etc, read, ok)
	manualUCIMust(t, err)
	a, k, err := preparedManualPaths(control, second.ID)
	manualUCIMust(t, err)
	root := filepath.Join(t.TempDir(), "restored")
	manualUCIMust(t, os.Chmod(filepath.Dir(root), 0700))
	_, err = restoreManualPair(a, k, root)
	manualUCIMust(t, err)
	var h shutdownHistory
	manualUCIMust(t, h.prepare(a, k, root))
	if h.position != addr(11) || !h.valid() {
		t.Fatal("could not predict the last reused address before shutdown")
	}
	saved, err := scanManualTree(root)
	manualUCIMust(t, err)
	original, err := os.ReadFile(cache)
	manualUCIMust(t, err)
	stop := "2026/12/29 02:05:07 wellboard dev shutting down\n"
	manualUCIMust(t, os.WriteFile(log, []byte(restarted+stop), 0600))
	for _, tc := range []struct {
		name string
		pos  byte
	}{
		{"prior", 8}, {"short", 10}, {"beyond", 12}, {"tail", 16}, {"changed selector", 11}, {"second transaction", 11}, {"exact", 11},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manualUCIMust(t, os.WriteFile(cache, original, 0644))
			shutdownCacheOpen(t, cache, func(c *cachefile.CacheFile) {
				c.FakeIpStore().PutByHost(offset, addr(tc.pos))
				switch tc.name {
				case "changed selector":
					c.SetSelected("menu", "DIRECT")
				case "second transaction":
					c.FakeIpStore().PutByHost(offset, addr(tc.pos))
				}
			})
			live, err := scanManualTree(etc)
			manualUCIMust(t, err)
			var s manualShutdown
			if !captureShutdownLine(etc, saved[legacyManagerLog], live[legacyManagerLog], &s) {
				t.Fatal("missing stop line")
			}
			got := captureShutdownCache(root, etc, saved, live, &s, &h)
			if got != (tc.name == "exact") || got != s.hasCache() {
				t.Fatal("wrong historical replay decision")
			}
			if got {
				data, err := os.ReadFile(cache)
				manualUCIMust(t, err)
				restored := bytes.Clone(original)
				if !s.applyCachePatch(restored) || !bytes.Equal(data, restored) || store.Digest(data) != s.CacheTo {
					t.Fatal("wrong restored cache")
				}
			}
		})
	}
	rules := manualPairRules{cache: true, capture: &manualShutdown{}, history: &h}
	if _, err := checkManualPairWith(etc, a, k, false, rules); err != nil || !rules.capture.validCache() {
		t.Fatal("full pair rejected", err)
	}
	if _, err := checkManualPairWith(etc, a, k, false, manualPairRules{cache: true, capture: &manualShutdown{}}); !errors.Is(err, ErrManualCacheChanged) {
		t.Fatal("unproven cursor accepted")
	}
	manualUCIMust(t, os.Rename(filepath.Join(control, "retired-"+first.ID), filepath.Join(control, "missing")))
	if h.valid() || h.prepare(a, k, root) == nil || h.position.IsValid() {
		t.Fatal("missing historical marker accepted")
	}
}

func TestShutdownHistoryNoPrevious(t *testing.T) {
	control, err := manualWorkspace(manualWorkspaceTestHome(t, 0700), true)
	manualUCIMust(t, err)
	base := filepath.Dir(control)
	id := strings.Repeat("a", 32)
	archive, key := filepath.Join(base, "wb-archive-"+id), filepath.Join(base, "wb-keys-"+id)
	manualUCIMust(t, os.Mkdir(archive, 0700))
	manualUCIMust(t, write104(filepath.Join(archive, "data.wbk"), []byte("synthetic")))
	manualUCIMust(t, write104(filepath.Join(control, "prepared"), []byte(id)))
	var h shutdownHistory
	if err := h.prepare(archive, key, ""); err != nil || h.position.IsValid() {
		t.Fatal("expected no reusable offset")
	}
	manualUCIMust(t, write104(filepath.Join(control, "closed-"+strings.Repeat("d", 64)), []byte("foreign")))
	if h.prepare(archive, key, "") == nil {
		t.Fatal("foreign marker accepted")
	}
}
