package migration

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/metacubex/mihomo/component/profile/cachefile"
)

func TestShutdownHistoryAfterTrial(t *testing.T) {
	home := manualWorkspaceTestHome(t, 0700)
	control, err := manualWorkspace(home, true)
	manualUCIMust(t, err)
	base := filepath.Dir(control)
	fixture, _ := manualTreeFixture(t)
	etc := filepath.Join(home, "etc")
	manualUCIMust(t, os.Rename(fixture, etc))
	cache := filepath.Join(etc, shutdownCachePath)
	log := filepath.Join(etc, legacyManagerLog)
	const offset = "key-offset-fake-ip"
	ip := func(n byte) netip.Addr { return netip.AddrFrom4([4]byte{198, 18, 0, n}) }
	start := func(minute int) string {
		stamp := fmt.Sprintf("2026/12/29 02:%02d:00 ", minute)
		return stamp + "auth: DISABLED (dev mode or --no-auth) — do not expose this port\n" +
			stamp + "wellboard dev listening on 127.0.0.1:8090 (dev mode) (state=/etc/wellboard templates=/usr/share/wellboard/templates)\n" +
			stamp + "monitoring: mihomo API 127.0.0.1:9090 (proxied at /api/mihomo/*), metacubexd at /ui/metacubexd/\n"
	}
	stop := func(minute int) string {
		return fmt.Sprintf("2026/12/29 02:%02d:00 wellboard dev shutting down\n", minute)
	}
	get := func(path string) []byte {
		t.Helper()
		b, e := os.ReadFile(path)
		manualUCIMust(t, e)
		return b
	}
	appendLog := func(s string) {
		t.Helper()
		f, e := os.OpenFile(log, os.O_APPEND|os.O_WRONLY, 0)
		manualUCIMust(t, e)
		_, e = f.WriteString(s)
		manualUCIMust(t, errors.Join(e, f.Close()))
	}
	read := func() (ServicePIDs104, error) {
		return ServicePIDs104{Nikki: 43, NikkiSupervisor: 42, WellBoard: 45, NikkiPolicy: strings.Repeat("a", 64), NikkiLAN: "br-lan"}, nil
	}
	ok := func() error { return nil }
	backup := func(refresh string) string {
		t.Helper()
		r, e := prepareManualBackupAt(home, etc, refresh, read, ok)
		if e != nil || !r.RestoreVerified || r.InstallAuthorized || !validManualBackupID(r.ID) || r.ID == refresh {
			t.Fatal("unexpected backup state", e)
		}
		return r.ID
	}
	prepare := func(id string) (string, string, string, shutdownHistory) {
		t.Helper()
		a, k, e := preparedManualPaths(control, id)
		manualUCIMust(t, e)
		tmp := t.TempDir()
		manualUCIMust(t, os.Chmod(tmp, 0700))
		root := filepath.Join(tmp, "restored")
		_, e = restoreManualPair(a, k, root)
		manualUCIMust(t, e)
		var h shutdownHistory
		manualUCIMust(t, h.prepare(a, k, root))
		if entries, e := os.ReadDir(tmp); e != nil || len(entries) != 1 || entries[0].Name() != "restored" {
			t.Fatal("history left plaintext outside restored")
		}
		return a, k, root, h
	}
	for _, name := range []string{"program", "kit", "candidate"} {
		manualUCIMust(t, os.Mkdir(filepath.Join(home, name), 0700))
	}
	stage := func(id string) (manualJournal, manualActive) {
		t.Helper()
		a, k, e := preparedManualPaths(control, id)
		manualUCIMust(t, e)
		plan, e := savedManualServices(k)
		manualUCIMust(t, e)
		slot, scratch := manualInstallDirs(control, id)
		j := manualJournal{Root: home, Archive: a, Slot: slot, Scratch: scratch, Services: plan, TrackShutdown: true,
			Backup: filepath.Join(home, "program"), Kit: filepath.Join(home, "kit"), Receipt: filepath.Join(base, "wb-receipt-"+id), Candidate: filepath.Join(home, "candidate"),
			ProgramSHA: strings.Repeat("a", 64), ControllerSHA: strings.Repeat("b", 64), Pin: strings.Repeat("c", 64)}
		manualUCIMust(t, os.Mkdir(j.Receipt, 0700))
		manualUCIMust(t, writeManualJournal(k, j))
		manualUCIMust(t, publishManualMarker(control, k, "stopping.json", ok))
		rec, e := stoppingManualRecord(control)
		manualUCIMust(t, e)
		return j, rec
	}
	seal := func(j manualJournal, rec manualActive, h *shutdownHistory) error {
		return advanceStoppingManual(control, rec.KeyDir, false, func() error {
			return sealStoppedOrigin(j, rec, func() error {
				if !h.valid() {
					return ErrSnapshot
				}
				return nil
			}, func(rules manualPairRules, guard func() error) error {
				if err := guard(); err != nil {
					return err
				}
				rules.history = h
				_, err := checkManualPairWith(etc, j.Archive, rec.KeyDir, false, rules)
				return err
			})
		}, sync104)
	}
	allocate := func(first, last byte) {
		t.Helper()
		shutdownCacheOpen(t, cache, func(c *cachefile.CacheFile) {
			p := c.FakeIpStore()
			evicted := fmt.Sprintf("old-%02d.invalid", first)
			if addr, found := p.GetByHost(evicted); !found || addr != ip(first) {
				t.Fatal("missing original mapping")
			}
			for i := first; i <= last; i++ {
				host := fmt.Sprintf("new-%d.invalid", i)
				if i == last {
					host = evicted
				}
				if _, found := p.GetByHost(host); found {
					t.Fatal("a cache hit must not consume another address")
				}
				p.DelByIP(ip(i))
				p.PutByIP(ip(i), host)
				p.PutByHost(host, ip(i))
			}
			if addr, found := p.GetByHost(evicted); !found || addr != ip(last) {
				t.Fatal("evicted name was not reassigned")
			}
		})
	}
	store := func(n byte) {
		shutdownCacheOpen(t, cache, func(c *cachefile.CacheFile) { c.FakeIpStore().PutByHost(offset, ip(n)) })
	}
	manualUCIMust(t, write104(log, []byte(start(1))))
	manualUCIMust(t, os.WriteFile(filepath.Join(etc, "nikki/run/config.yaml"), []byte("profile: {store-fake-ip: true, store-selected: true}\ndns: {enable: true, enhanced-mode: fake-ip}\n"), 0600))
	want := map[string]string{"auto": "server-03", "menu": "auto", "manual": "server-04", "file": "server-02", "other": "DIRECT", "unrelated": "unchanged"}
	shutdownCacheOpen(t, cache, func(c *cachefile.CacheFile) {
		for _, name := range []string{"auto", "menu", "manual", "file", "other", "unrelated"} {
			c.SetSelected(name, want[name])
		}
		p := c.FakeIpStore()
		for n := byte(4); n <= 24; n++ {
			name := fmt.Sprintf("old-%02d.invalid", n)
			p.PutByIP(ip(n), name)
			p.PutByHost(name, ip(n))
		}
		p.PutByHost(offset, ip(6))
	})
	manualUCIMust(t, os.Chmod(cache, 0644))
	failed := backup("")
	_, last := stage(failed)
	appendLog(stop(2))
	store(8)
	manualUCIMust(t, advanceStoppingManual(control, last.KeyDir, true, ok, sync104))
	appendLog(start(3))
	manualUCIMust(t, advanceManualStartPath(control, last.KeyDir, manualChecking, sync104, true))
	manualUCIMust(t, finishManualJournal(control, last.KeyDir))
	manualUCINotCreated(t, filepath.Join(last.KeyDir, shutdownFile))
	allocate(9, 11)
	fixed := backup("")
	_, _, root, _ := prepare(fixed)
	choices, err := poolChoices(root)
	if err != nil || !maps.Equal(choices, want) {
		t.Fatal("fixed choices lost before refresh", err)
	}
	shutdownCacheOpen(t, cache, func(c *cachefile.CacheFile) { c.SetSelected("auto", "") })
	want["auto"] = ""
	if _, e := prepareManualBackup(home, etc, read, ok); !errors.Is(e, ErrManualCacheChanged) {
		t.Fatal("unconfirmed refresh", e)
	}
	trial := backup(fixed)
	if !refreshMarker(filepath.Join(control, "retired-"+fixed), fixed) || !keepMissing(manualClosedPath(control, filepath.Join(base, "wb-keys-"+fixed))) {
		t.Fatal("wrong retired-only marker")
	}
	_, tk, tr, first := prepare(trial)
	choices, err = poolChoices(tr)
	if err != nil || !maps.Equal(choices, want) || first.position != ip(11) || !first.valid() {
		t.Fatal("wrong trial history or selection", err)
	}
	tj, rec := stage(trial)
	appendLog(stop(4))
	store(11)
	stopped, err := scanManualTree(etc)
	manualUCIMust(t, err)
	manualUCIMust(t, seal(tj, rec, &first))
	proof := filepath.Join(tk, shutdownFile)
	manualUCIMust(t, os.Mkdir(filepath.Join(tk, "trial-"+tj.Pin), 0700))
	sealed := get(proof)
	change, err := readShutdown(tj, tk)
	if err != nil || !change.validCache() {
		t.Fatal("trial did not seal the stop", err)
	}
	for _, n := range []string{"wellboard", "nikki"} {
		manualUCIMust(t, os.Rename(filepath.Join(etc, n), filepath.Join(home, "parked-"+n)))
	}
	manualUCIMust(t, returnManualData(etc, tj.Archive, tk, tj.Scratch, ok))
	if got, e := scanManualTree(etc); e != nil || !maps.Equal(got, stopped) {
		t.Fatal("wrong restored trial", e)
	}
	for _, phase := range []manualStage{manualRestored, manualStarting} {
		manualUCIMust(t, advanceManualMarker(control, tk, phase, sync104))
	}
	appendLog(start(5))
	manualUCIMust(t, advanceManualMarker(control, tk, manualChecking, sync104))
	manualUCIMust(t, finishManualJournal(control, tk))
	allocate(12, 13)
	install := backup("")
	a, k, next, h := prepare(install)
	if h.position != ip(13) || !h.valid() {
		t.Fatal("missing post-trial history")
	}
	choices, err = poolChoices(next)
	if err != nil || !maps.Equal(choices, want) {
		t.Fatal("lost automatic selection after return", err)
	}
	if _, ok := h.pins[filepath.Join(last.KeyDir, "journal.wbk")]; ok {
		t.Fatal("selected an older closed journal")
	}
	if _, ok := h.pins[filepath.Join(tk, "journal.wbk")]; !ok {
		t.Fatal("trial journal not pinned")
	}
	t.Run("missing proof after trial", func(t *testing.T) {
		held := filepath.Join(home, "held-proof")
		manualUCIMust(t, os.Rename(proof, held))
		defer func() { manualUCIMust(t, os.Rename(held, proof)) }()
		var rejected shutdownHistory
		if err := rejected.prepare(a, k, next); err == nil || rejected.position.IsValid() {
			t.Fatal("trial without its shutdown record accepted")
		}
	})
	manualUCIMust(t, h.prepare(a, k, next))
	t.Run("corrupt prior shutdown", func(t *testing.T) {
		bad := bytes.Clone(sealed)
		bad[len(bad)-1] ^= 1
		manualUCIMust(t, os.WriteFile(proof, bad, 0600))
		defer func() { manualUCIMust(t, os.WriteFile(proof, sealed, 0600)) }()
		var rejected shutdownHistory
		if err := rejected.prepare(a, k, next); err == nil || rejected.position.IsValid() {
			t.Error("corrupt prior shutdown accepted")
		}
		if h.valid() {
			t.Error("proof changed during preflight without invalidation")
		}
	})
	t.Run("cursor inconsistent with prior return", func(t *testing.T) {
		file := filepath.Join(next, shutdownCachePath)
		original := get(file)
		defer func() { manualUCIMust(t, os.WriteFile(file, original, 0644)) }()
		shutdownCacheOpen(t, file, func(c *cachefile.CacheFile) { c.FakeIpStore().PutByHost(offset, ip(10)) })
		var rejected shutdownHistory
		if err := rejected.prepare(a, k, next); err == nil || rejected.position.IsValid() {
			t.Fatal("wrong restart cursor accepted")
		}
	})
	t.Run("changed shutdown line", func(t *testing.T) {
		file := filepath.Join(next, legacyManagerLog)
		original := get(file)
		defer func() { manualUCIMust(t, os.WriteFile(file, original, 0600)) }()
		wrong := bytes.Replace(original, []byte(stop(4)), []byte("2026/12/29 02:04:01 wellboard dev shutting down\n"), 1)
		manualUCIMust(t, os.WriteFile(file, wrong, 0600))
		var rejected shutdownHistory
		if err := rejected.prepare(a, k, next); err == nil || rejected.position.IsValid() {
			t.Fatal("wrong shutdown log accepted")
		}
	})
	manualUCIMust(t, h.prepare(a, k, next))
	if !h.valid() || h.position != ip(13) {
		t.Fatal("history lost after restoring proof")
	}
	ij, irec := stage(install)
	appendLog(stop(6))
	store(13)
	manualUCIMust(t, seal(ij, irec, &h))
	final, err := readShutdown(ij, k)
	if err != nil || !final.validCache() || final.Journal == change.Journal || !bytes.Equal(get(proof), sealed) {
		t.Fatal("second transition reused or changed the old proof", err)
	}
	if got, e := currentManualRecord(control); e != nil || got != irec {
		t.Fatal("wrong active record", e)
	}
	t.Log("cancelled stop -> fixed backup -> refresh -> trial -> sealed return -> fresh backup -> independent sealed activation")
}
