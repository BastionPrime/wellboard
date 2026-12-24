package migration

import (
	"encoding/base64"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/store"
)

func TestManualPackagePhase(t *testing.T) {
	baseline := manualCrashBaseline()
	fixtureID := func(n byte) string {
		raw := make([]byte, 20)
		raw[0] = n
		return "Q1" + base64.StdEncoding.EncodeToString(raw)
	}
	other := package104{name: "busybox", version: "1.37.0-r1", arch: bpiArch104, identity: fixtureID(1)}
	baseline.db = append(baseline.db, []byte(manualRecord104(other))...)
	baseline.world = append(baseline.world, []byte("busybox\n")...)
	engine := manualFixture104[3]
	removed := baseline
	removed.db = []byte(manualRecord104(engine) + manualRecord104(other))
	removed.world = []byte("mihomo-alpha\nbusybox\n")
	candidate := []package104{
		{name: "wellboard", version: "1.0.5-r129", arch: bpiArch104, identity: fixtureID(2)},
		{name: "wellboard-core", version: "1.0.5-r129", arch: bpiArch104, identity: fixtureID(3)},
		{name: "luci-app-wellboard", version: "1.0.5-r129", arch: bpiArch104, identity: fixtureID(4)},
		{name: "flock", version: "2.41.5-r1", arch: bpiArch104, identity: fixtureID(5)},
	}
	records := make(map[string]string)
	var db, world strings.Builder
	db.Write(removed.db)
	world.Write(removed.world)
	pin := func(p package104) string { return p.name + "><" + p.identity + "\n" }
	for _, p := range candidate {
		record := manualRecord104(p)
		records[p.name] = store.Digest([]byte(strings.TrimSuffix(record, "\n")))
		db.WriteString(record)
		world.WriteString(pin(p))
	}
	installed := removed
	installed.db = []byte(db.String())
	installed.world = []byte(world.String())
	for _, tc := range []struct {
		name  string
		state manualState
	}{
		{"original", baseline}, {"removed", removed}, {"candidate", installed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := manualPackagePhase(baseline, tc.state, candidate, records)
			if err != nil || got != tc.name {
				t.Fatalf("expected phase %s, got %q (error=%t)", tc.name, got, err != nil)
			}
		})
	}
	for _, tc := range []struct {
		name   string
		mutate func(*manualState)
	}{
		{"extra package", func(s *manualState) {
			s.db = append([]byte(string(s.db)), []byte(manualRecord104(package104{name: "extra", version: "1-r1", arch: bpiArch104, identity: fixtureID(6)}))...)
		}},
		{"unrelated world change", func(s *manualState) {
			s.world = []byte(strings.Replace(string(s.world), "busybox\n", "busybox>=1\n", 1))
		}},
		{"unrelated DB change", func(s *manualState) {
			s.db = []byte(strings.Replace(string(s.db), manualRecord104(other), strings.Replace(manualRecord104(other), "V:1.37.0-r1", "V:1.37.0-r2", 1), 1))
		}},
		{"metadata changed with same identity", func(s *manualState) {
			r := manualRecord104(candidate[0])
			s.db = []byte(strings.Replace(string(s.db), r, strings.TrimSuffix(r, "\n")+"T:changed description\n\n", 1))
		}},
		{"incomplete candidate", func(s *manualState) {
			s.db = []byte(strings.Replace(string(s.db), manualRecord104(candidate[3]), "", 1))
			s.world = []byte(strings.Replace(string(s.world), pin(candidate[3]), "", 1))
		}},
		{"unknown version", func(s *manualState) {
			p := candidate[0]
			p.version = "1.0.5-r130"
			s.db = []byte(strings.Replace(string(s.db), manualRecord104(candidate[0]), manualRecord104(p), 1))
		}},
		{"unknown architecture", func(s *manualState) {
			p := candidate[0]
			p.arch = "x86_64"
			s.db = []byte(strings.Replace(string(s.db), manualRecord104(candidate[0]), manualRecord104(p), 1))
		}},
		{"different engine", func(s *manualState) {
			p := engine
			p.name = "mihomo-meta"
			s.db = []byte(strings.Replace(string(s.db), manualRecord104(engine), manualRecord104(p), 1))
			s.world = []byte(strings.Replace(string(s.world), "mihomo-alpha\n", "mihomo-meta\n", 1))
		}},
		{"unpinned candidate", func(s *manualState) {
			s.world = []byte(strings.Replace(string(s.world), pin(candidate[0]), candidate[0].name+"\n", 1))
		}},
		{"pinned engine", func(s *manualState) {
			s.world = []byte(strings.Replace(string(s.world), "mihomo-alpha\n", pin(engine), 1))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cur := installed
			tc.mutate(&cur)
			if _, err := manualPackagePhase(baseline, cur, candidate, records); err == nil {
				t.Fatal("accepted unsafe package phase")
			}
		})
	}
}

func TestManualBuildPins(t *testing.T) {
	oldPackages, oldRecords, oldPaths := candidatePackages104, candidateRecords104, candidatePaths104
	oldFlock, oldFlockRecord := manualFlockPackage, manualFlockRecord
	t.Cleanup(func() {
		candidatePackages104, candidateRecords104, candidatePaths104 = oldPackages, oldRecords, oldPaths
		manualFlockPackage, manualFlockRecord = oldFlock, oldFlockRecord
	})
	fixtureID := func(n byte) string {
		raw := make([]byte, 20)
		raw[0] = n
		return "Q1" + base64.StdEncoding.EncodeToString(raw)
	}
	candidate := []package104{
		{name: "wellboard", version: "1.0.5-r129", arch: bpiArch104, identity: fixtureID(2), digest: strings.Repeat("a", 64)},
		{name: "wellboard-core", version: "1.0.5-r129", arch: bpiArch104, identity: fixtureID(3), digest: strings.Repeat("b", 64)},
		{name: "luci-app-wellboard", version: "1.0.5-r129", arch: bpiArch104, identity: fixtureID(4), digest: strings.Repeat("c", 64)},
	}
	flock := package104{name: "flock", version: "2.41.5-r1", arch: bpiArch104, identity: fixtureID(5), digest: strings.Repeat("d", 64)}
	records := map[string]string{}
	for _, p := range candidate {
		records[p.name] = store.Digest([]byte(strings.TrimSuffix(manualRecord104(p), "\n")))
	}
	flockRecord := store.Digest([]byte(strings.TrimSuffix(manualRecord104(flock), "\n")))
	paths := map[string]string{"usr/bin/wellboard": "wellboard", "usr/bin/wellboard-core": "wellboard-core", "usr/share/luci/menu.d/luci-app-wellboard.json": "luci-app-wellboard"}
	for _, tc := range []struct {
		name   string
		mutate func()
	}{
		{"empty inputs", func() {
			candidatePackages104 = nil
			candidateRecords104 = nil
			candidatePaths104 = nil
			manualFlockPackage = package104{}
			manualFlockRecord = ""
		}},
		{"missing flock", func() { manualFlockPackage = package104{} }},
		{"missing flock record", func() { manualFlockRecord = "" }},
		{"wrong flock name", func() { manualFlockPackage.name = "other" }},
		{"missing core record", func() { delete(candidateRecords104, "wellboard-core") }},
		{"short digest", func() { candidatePackages104[0].digest = "abcd" }},
		{"duplicate names", func() { candidatePackages104[1].name = candidatePackages104[0].name }},
		{"valid independent copies", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidatePackages104 = slices.Clone(candidate)
			candidateRecords104 = maps.Clone(records)
			candidatePaths104 = maps.Clone(paths)
			manualFlockPackage, manualFlockRecord = flock, flockRecord
			if tc.mutate != nil {
				tc.mutate()
				if _, _, err := manualBuildPins(); err == nil {
					t.Fatal("accepted invalid build pins")
				}
				return
			}
			got, gotRecords, err := manualBuildPins()
			want := append(slices.Clone(candidate), flock)
			wantRecords := maps.Clone(records)
			wantRecords[flock.name] = flockRecord
			if err != nil || len(got) != 4 || !maps.Equal(gotRecords, wantRecords) {
				t.Fatal("expected four valid build pins and records")
			}
			for _, p := range want {
				if !slices.Contains(got, p) {
					t.Fatal("missing expected package pin")
				}
			}
			got[0] = package104{}
			delete(gotRecords, candidate[0].name)
			gotRecords[flock.name] = "changed"
			if !slices.Equal(candidatePackages104, candidate) || !maps.Equal(candidateRecords104, records) || !maps.Equal(candidatePaths104, paths) || manualFlockPackage != flock || manualFlockRecord != flockRecord {
				t.Fatal("returned pins share mutable input storage")
			}
		})
	}
}
