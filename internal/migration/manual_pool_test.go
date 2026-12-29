package migration

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	bolt "github.com/metacubex/bbolt"
	"github.com/wellboard/wellboard/internal/generator"
)

func poolFixture(t *testing.T, fixed string) (menuFixture, map[string]string) {
	t.Helper()
	f := makeMenuFixture(t)
	choices := maps.Clone(f.proof)
	choices["Transit"], choices["Extra"] = fixed, "Untouched"
	manualSelectorFixtureDB(t, filepath.Join(f.root, shutdownCachePath), func(tx *bolt.Tx) error {
		b, err := tx.CreateBucket([]byte("selected"))
		if err != nil {
			return err
		}
		for k, v := range choices {
			if err := b.Put([]byte(k), []byte(v)); err != nil {
				return err
			}
		}
		return nil
	})
	return f, choices
}

func poolJSON(t *testing.T, f menuFixture, fixed string, edit func([]map[string]any)) []byte {
	t.Helper()
	var rows []map[string]any
	for _, e := range f.entries {
		row := map[string]any{"name": e.name, "type": e.kind, "all": slices.Clone(e.all), "udp": e.udp, "now": e.now}
		if e.kind == "Fallback" {
			row["testUrl"], row["expectedStatus"], row["fixed"] = generator.HealthCheckURL, "*", fixed
		}
		rows = append(rows, row)
	}
	if edit != nil {
		edit(rows)
	}
	data, err := json.Marshal(map[string]any{"proxies": rows})
	manualUCIMust(t, err)
	return data
}

func TestManualPoolTarget(t *testing.T) {
	f, live := poolFixture(t, "Edge07")
	target, err := preparedPool(f.root, f.feeds, 89, 14)
	manualUCIMust(t, err)
	if target.group != "Transit" || len(target.selectors) != 4 || !maps.Equal(live, target.saved) {
		t.Fatal("wrong target")
	}
	fixed := poolJSON(t, f, "Edge07", nil)
	if _, err := decodeSelectorGroups(fixed, []string{"Transit"}); err == nil {
		t.Fatal("ordinary import accepted fixed choice")
	}
	before, err := target.match(fixed, live)
	if err != nil || before.automatic || before.now != "Edge07" {
		t.Fatal("fixed not confirmed", err)
	}
	live["Transit"] = ""
	auto := poolJSON(t, f, "", func(rows []map[string]any) { rows[0]["now"] = "Edge14" })
	after, err := target.match(auto, live)
	if err != nil || !after.automatic || after.now != "Edge14" {
		t.Fatal("fallback not verified", err)
	}
	if _, err := decodeSelectorGroups(auto, []string{"Transit"}); err != nil {
		t.Fatal("automatic choice rejected by importer")
	}
	if _, err := target.match(fixed, live); err == nil {
		t.Fatal("API and cache disagree")
	}
	for _, name := range []string{"Manual", "Other", "Extra", "ByFeed", "Menu", "Transit"} {
		for _, remove := range []bool{false, true} {
			bad := maps.Clone(live)
			if remove {
				delete(bad, name)
			} else {
				bad[name] = "Edge10"
			}
			if _, err := target.match(auto, bad); err == nil {
				t.Fatal("cache change accepted", name, remove)
			}
		}
	}
	live["Added"] = "entry"
	if _, err := target.match(auto, live); err == nil {
		t.Fatal("extra key accepted")
	}
	if target.saved["Transit"] != "Edge07" {
		t.Fatal("archive choice overwritten")
	}
}

func TestManualPoolRefuseShape(t *testing.T) {
	f, live := poolFixture(t, "Edge07")
	target, err := preparedPool(f.root, f.feeds, 89, 14)
	manualUCIMust(t, err)
	for name, edit := range map[string]func([]map[string]any){
		"missing fixed":  func(r []map[string]any) { delete(r[0], "fixed") },
		"null fixed":     func(r []map[string]any) { r[0]["fixed"] = nil },
		"other fixed":    func(r []map[string]any) { r[0]["fixed"] = "Edge01" },
		"different now":  func(r []map[string]any) { r[0]["now"] = "Edge01" },
		"other type":     func(r []map[string]any) { r[0]["type"] = "Selector" },
		"changed order":  func(r []map[string]any) { slices.Reverse(r[0]["all"].([]string)) },
		"changed probe":  func(r []map[string]any) { r[0]["testUrl"] = "https://other.invalid" },
		"wrong status":   func(r []map[string]any) { r[0]["expectedStatus"] = "200" },
		"disabled UDP":   func(r []map[string]any) { r[0]["udp"] = false },
		"manual UDP":     func(r []map[string]any) { r[2]["udp"] = false },
		"menu direct":    func(r []map[string]any) { r[1]["now"] = "DIRECT" },
		"other selector": func(r []map[string]any) { r[2]["now"] = "Edge03" },
		"duplicate pool": func(r []map[string]any) { r[4] = r[0] },
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := target.match(poolJSON(t, f, "Edge07", edit), live); err == nil {
				t.Fatal("accepted")
			}
		})
	}
	for _, x := range []struct {
		rule, members int
		fixed         string
	}{{88, 14, "Edge07"}, {89, 13, "Edge07"}, {89, 14, "Edge15"}} {
		g, _ := poolFixture(t, x.fixed)
		if _, err := preparedPool(g.root, g.feeds, x.rule, x.members); err == nil {
			t.Fatal("unbound target accepted")
		}
	}
}

func TestManualPoolEmptyChoice(t *testing.T) {
	f, want := poolFixture(t, "")
	if _, err := readManualSelectorCache(f.root, []string{"Transit"}); err == nil {
		t.Fatal("normal selector allowed empty")
	}
	tree, err := scanManualTree(f.root)
	manualUCIMust(t, err)
	copy, err := poolLiveChoices(f.root, t.TempDir(), tree[shutdownCachePath])
	manualUCIMust(t, err)
	if !maps.Equal(copy, want) {
		t.Fatal("lost empty key")
	}
	entry := tree[shutdownCachePath]
	entry.Digest = strings.Repeat("0", 64)
	if _, err := poolLiveChoices(f.root, t.TempDir(), entry); err == nil {
		t.Fatal("stale digest accepted")
	}
}

func TestManualPoolBackup(t *testing.T) {
	c := refreshFixture(t)
	lock, err := keepBootOpen(c.control, true)
	manualUCIMust(t, err)
	defer lock.Close()
	if _, err := pinPoolBackup(lock, strings.Repeat("0", 32)); err == nil {
		t.Fatal("wrong reservation accepted")
	}
	w, err := pinPoolBackup(lock, c.id)
	manualUCIMust(t, err)
	defer w.prepared.Close()
	config, err := manualConfigDigest(filepath.Join(c.etc, "config"))
	manualUCIMust(t, err)
	original, err := scanManualTree(c.etc)
	manualUCIMust(t, err)
	manualUCIMust(t, pinPoolLive(w, c.etc, original, config, true))
	manualUCIMust(t, os.WriteFile(c.cache, []byte("changed cache"), 0600))
	manualUCIMust(t, pinPoolLive(w, c.etc, original, config, false))
	if err := pinPoolLive(w, c.etc, original, config, true); err == nil {
		t.Fatal("stale cache authorized new write")
	}
	manualUCIMust(t, os.WriteFile(filepath.Join(c.control, "active.json"), []byte("{}"), 0600))
	if w.checkReservation("", false, false) == nil {
		t.Fatal("late operation missed before controller write")
	}
	if _, err := pinPoolBackup(lock, c.id); err == nil {
		t.Fatal("active operation accepted")
	}
}

func TestManualPoolTransition(t *testing.T) {
	fixed := poolReading{now: "Saved"}
	auto := poolReading{now: "New", automatic: true}
	for _, tc := range []struct {
		name, action, saved         string
		before, second, after, last poolReading
		lost, changed, attempt, ok  bool
	}{
		{"preview", "preview", "Saved", fixed, fixed, auto, auto, false, false, false, true},
		{"verify automatic", "preview", "Saved", auto, auto, auto, auto, false, false, false, true},
		{"enable", "enable-auto", "Saved", fixed, fixed, auto, auto, false, false, true, true},
		{"restore", "restore-fixed", "Saved", auto, auto, fixed, fixed, false, false, true, true},
		{"unknown action", "reset", "Saved", fixed, fixed, auto, auto, false, false, false, false},
		{"no archived pin", "restore-fixed", "", auto, auto, fixed, fixed, false, false, false, false},
		{"already clear", "enable-auto", "Saved", auto, auto, auto, auto, false, false, false, false},
		{"foreign pin", "enable-auto", "Other", fixed, fixed, auto, auto, false, false, false, false},
		{"cannot restore", "enable-auto", "bad\nname", poolReading{now: "bad\nname"}, poolReading{now: "bad\nname"}, auto, auto, false, false, false, false},
		{"drift before", "enable-auto", "Saved", fixed, auto, auto, auto, false, false, false, false},
		{"lost response", "enable-auto", "Saved", fixed, fixed, auto, auto, true, false, true, false},
		{"guard failed", "enable-auto", "Saved", fixed, fixed, auto, auto, false, true, true, false},
		{"not changed", "enable-auto", "Saved", fixed, fixed, fixed, fixed, false, false, true, false},
		{"late drift", "enable-auto", "Saved", fixed, fixed, auto, fixed, false, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := []poolReading{tc.before, tc.second, tc.after, tc.last}
			calls := 0
			observe := func(raw []byte) (poolReading, error) {
				if len(steps) == 0 || (raw != nil) != (len(steps) == 3 && tc.action != "preview") {
					t.Fatal("unexpected read")
				}
				first := steps[0]
				steps = steps[1:]
				return first, nil
			}
			change := func(restore string, allow func([]byte) bool) (bool, bool) {
				if !allow([]byte("live")) {
					return false, false
				}
				if tc.action == "enable-auto" && restore != "" || tc.action == "restore-fixed" && restore != tc.saved {
					t.Fatal("wrong command")
				}
				calls++
				return true, !tc.lost
			}
			var r ManualPoolReport
			err := r.transition(tc.action, tc.saved, observe, change, func() error {
				if tc.changed {
					return ErrSnapshot
				}
				return nil
			})
			if (err == nil) != tc.ok || r.Attempted != tc.attempt || r.Acknowledged != (tc.attempt && !tc.lost) || calls > 1 || (calls == 1) != tc.attempt || tc.ok && tc.attempt && (len(steps) != 0 || r.Automatic != tc.after.automatic) {
				t.Fatalf("unexpected result %+v %v", r, err)
			}
		})
	}
}
