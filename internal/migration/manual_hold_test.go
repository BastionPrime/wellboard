package migration

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/store"
)

func manualHoldFixture(t *testing.T, explicit ...string) manualState {
	t.Helper()
	s := manualCrashBaseline()
	for _, name := range append(manualHoldNames(), "busybox") {
		s.db = append(s.db, []byte(manualRecord104(package104{name: name, arch: bpiArch104, version: "1-r1", identity: "Q1AAAAAAAAAAAAAAAAAAAAAAAAAAA="}))...)
	}
	lines := strings.Fields(string(s.world))
	lines = append(lines, "busybox")
	lines = append(lines, explicit...)
	slices.Sort(lines)
	s.world = []byte(strings.Join(lines, "\n") + "\n")
	var err error
	s.hold, err = manualHoldFor(s)
	manualUCIMust(t, err)
	return s
}

func TestManualHoldInventory(t *testing.T) {
	all := manualHoldNames()
	for bits := 0; bits < 1<<len(all); bits++ {
		var have, want []string
		for i, name := range all {
			if bits&(1<<i) != 0 {
				have = append(have, name+"><Q1AAAAAAAAAAAAAAAAAAAAAAAAAAA=")
			} else {
				want = append(want, name)
			}
		}
		base := manualHoldFixture(t, have...)
		orig := bytes.Clone(base.world)
		held, got, err := manualHeldState(base)
		if err != nil || !slices.Equal(got, want) || !bytes.Equal(base.world, orig) || !bytes.Equal(held.db, base.db) {
			t.Fatalf("case %d: unexpected holds: %v, %v", bits, got, err)
		}
		for _, line := range have {
			if !slices.Contains(strings.Fields(string(held.world)), line) {
				t.Fatalf("case %d: existing user request lost", bits)
			}
		}
		for _, name := range want {
			if !slices.Contains(strings.Fields(string(held.world)), name) {
				t.Fatalf("case %d: missing hold", bits)
			}
		}
	}
	s := manualHoldFixture(t, "curl>=3", "yq@vendor", "kmod-dummy")
	if s.hold != "kmod-nf-socket kmod-nft-socket" {
		t.Fatal("existing requests must retain their constraints")
	}
	if hold, err := manualHoldFor(manualCrashBaseline()); err != nil || hold != "" {
		t.Fatal("added a missing package")
	}
	for _, change := range []func(*manualState){
		func(s *manualState) { s.world = append([]byte("!yq\n"), s.world...) },
		func(s *manualState) { s.world = append([]byte("zzzz\n"), s.world...) },
		func(s *manualState) { s.world = append(s.world, []byte("nikki\n")...) },
		func(s *manualState) { s.db = append(s.db, []byte("P:curl\n\n")...) },
	} {
		bad := manualHoldFixture(t)
		change(&bad)
		if _, err := manualHoldFor(bad); !errors.Is(err, ErrAPKInventory) {
			t.Fatal("unsafe projection accepted")
		}
	}
}

func TestManualHoldPhases(t *testing.T) {
	base := manualHoldFixture(t)
	held, _, err := manualHeldState(base)
	manualUCIMust(t, err)
	removed, _, err := manualRemovedState(held)
	manualUCIMust(t, err)
	oldRemoved, _, err := manualRemovedState(base)
	manualUCIMust(t, err)
	var candidate []package104
	records := map[string]string{}
	installed := removed
	installed.db = bytes.Clone(removed.db)
	installed.world = bytes.Clone(removed.world)
	for _, name := range []string{"wellboard", "wellboard-core", "luci-app-wellboard", "flock"} {
		p := package104{name: name, version: "1.0.5-r1", arch: bpiArch104, identity: "Q1AAAAAAAAAAAAAAAAAAAAAAAAAAA="}
		candidate = append(candidate, p)
		raw := manualRecord104(p)
		records[name] = store.Digest([]byte(strings.TrimSuffix(raw, "\n")))
		installed.db = append(installed.db, raw...)
		installed.world = append(installed.world, name+"><"+p.identity+"\n"...)
	}
	verify := func(origin, current manualState, want string) {
		t.Helper()
		got, err := manualPackagePhase(origin, current, candidate, records)
		if got != want || (err == nil) != (want != "") {
			t.Fatalf("got %q (%v), want %q", got, err, want)
		}
	}
	verify(base, base, "original")
	verify(base, held, "held")
	verify(base, removed, "removed")
	verify(base, installed, "candidate")
	verify(base, oldRemoved, "")
	legacy := base
	legacy.hold = ""
	verify(legacy, oldRemoved, "removed")
	verify(legacy, held, "")
	verify(legacy, installed, "")
	for _, bad := range []string{"curl", base.hold + " junk", "yq curl"} {
		wrong := base
		wrong.hold = bad
		verify(wrong, held, "")
	}
	for _, cur := range []manualState{held, removed, installed} {
		for _, n := range manualHoldNames() {
			bad := cur
			bad.world = bytes.Replace(cur.world, []byte(n+"\n"), nil, 1)
			verify(base, bad, "")
			bad.world = append(bytes.Clone(cur.world), []byte(n+"\n")...)
			verify(base, bad, "")
			bad = cur
			bad.db = bytes.Replace(cur.db, []byte("P:"+n+"\n"), []byte("P:other\n"), 1)
			verify(base, bad, "")
		}
	}
}

func TestManualHoldPreflight(t *testing.T) {
	base := manualHoldFixture(t)
	held, names, err := manualHeldState(base)
	manualUCIMust(t, err)
	removed, _, err := manualRemovedState(held)
	manualUCIMust(t, err)
	var release strings.Builder
	release.WriteString("World updated, but the following packages are not removed due to:\n")
	for _, n := range names {
		fmt.Fprintf(&release, "  %s: nikki luci-app-nikki luci-i18n-nikki-ru\n", n)
	}
	release.WriteString("\nOK: retained\n")
	pkgs := []package104{{name: "flock", version: "2.41.5-r1"}, {name: "wellboard", version: "1-r1", arch: bpiArch104}}
	plan := func(action string, packages []package104) string {
		var lines []string
		for _, p := range packages {
			if p.name != "mihomo-alpha" {
				lines = append(lines, action+" "+p.name+" ("+p.version+")")
			}
		}
		for i, line := range lines {
			lines[i] = fmt.Sprintf("(%d/%d) %s", i+1, len(lines), line)
		}
		return strings.Join(lines, "\n") + "\nOK: packages\n"
	}
	del, add := manualForwardArgs("/candidate", pkgs)
	steps := []struct {
		state manualState
		args  []string
		plan  string
		back  bool
	}{
		{base, append([]string{"add"}, names...), "OK: retained\n", false},
		{held, append([]string{"del"}, names...), release.String(), true},
		{held, del, plan("Purging", indexedPackages()), false},
		{removed, add, plan("Installing", pkgs), false},
		{removed, manualReinstallArgs("/kit"), plan("Installing", indexedPackages()), true},
	}
	for fail := -1; fail <= len(steps); fail++ {
		t.Run(fmt.Sprintf("fail=%d", fail), func(t *testing.T) {
			var roots []string
			runner := func(back bool) func(string, ...string) ([]byte, error) {
				return func(root string, args ...string) ([]byte, error) {
					i := len(roots)
					if i >= len(steps) || steps[i].back != back || filepath.Dir(root) != "/tmp" || !privateDir(root) || !strings.HasPrefix(filepath.Base(root), "wb-apk-preview-") || !slices.Equal(args, append([]string{"--simulate"}, steps[i].args...)) {
						t.Fatal("unexpected operation during preflight")
					}
					roots = append(roots, root)
					got, err := readManualPackageState(root)
					want := steps[i].state
					if err != nil || !bytes.Equal(got.db, want.db) || !bytes.Equal(got.world, want.world) || !bytes.Equal(got.arch, want.arch) {
						t.Fatal("wrong projected package database")
					}
					if fail == i {
						return []byte("(1/1) Purging busybox (1-r1)\n" + steps[i].plan), nil
					}
					if fail == len(steps) {
						manualUCIMust(t, os.WriteFile(filepath.Join(root, "etc/apk/world"), []byte("other\n"), 0600))
					}
					return []byte(steps[i].plan), nil
				}
			}
			err := previewManualSteps(base, "/kit", "/candidate", pkgs, runner(false), runner(true))
			if fail == -1 && (err != nil || len(roots) != len(steps)) || fail == len(steps) && (!errors.Is(err, ErrAPKInventory) || len(roots) != 1) || fail >= 0 && fail < len(steps) && (!errors.Is(err, ErrAPKSolver) || len(roots) != fail+1) {
				t.Fatalf("preflight result %v after %d calls", err, len(roots))
			}
			for _, root := range roots {
				manualUCINotCreated(t, root)
			}
		})
	}
}
