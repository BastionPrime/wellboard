package migration

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

var manualFixture104 = []package104{
	{name: "nikki", version: "2026.10.10-r1", arch: "aarch64_cortex-a53", identity: "Q1EpDLEkdFnD4jQdHB82ko696zt8E="},
	{name: "luci-app-nikki", version: "1.26.2-r1", arch: "noarch", identity: "Q1e0xoNyPW3UGz2v82khJPKITmtZI="},
	{name: "luci-i18n-nikki-ru", version: "26.283.34061~31339d5", arch: "noarch", identity: "Q1vP5O9QU++bBt6aENF91Qo0dTXpw="},
	{name: "mihomo-alpha", version: "2026.08.16", arch: "aarch64_cortex-a53", identity: "Q1OVJoQvCMpEuYUg24/nH0WNMIGUM="},
}

func manualRecord104(p package104) string {
	return fmt.Sprintf("C:%s\nP:%s\nV:%s\nA:%s\n\n", p.identity, p.name, p.version, p.arch)
}

func manualDB104(pkgs []package104) string {
	var db strings.Builder
	for _, p := range pkgs {
		db.WriteString(manualRecord104(p))
	}
	return db.String()
}

func TestIndexedPackages104(t *testing.T) {
	original := slices.Clone(legacyPackages104)
	got := indexedPackages()
	if len(got) != len(manualFixture104) {
		t.Fatalf("expected four indexed packages, got %d", len(got))
	}
	seen := map[string]bool{}
	for _, p := range got {
		i := slices.IndexFunc(manualFixture104, func(q package104) bool { return q.name == p.name })
		j := slices.IndexFunc(original, func(q package104) bool { return q.name == p.name })
		if i < 0 || j < 0 || seen[p.name] {
			t.Fatalf("unexpected or duplicate package %q", p.name)
		}
		seen[p.name] = true
		want := manualFixture104[i]
		want.digest = original[j].digest
		if p != want {
			t.Errorf("wrong indexed package %q", p.name)
		}
	}
	if !slices.Equal(original, legacyPackages104) {
		t.Fatal("indexedPackages modified the legacy inventory")
	}
	got[0] = package104{}
	if !slices.Equal(original, legacyPackages104) || slices.Contains(indexedPackages(), package104{}) {
		t.Fatal("indexedPackages returned shared mutable storage")
	}
}

func TestManualInventory104(t *testing.T) {
	const world = "luci-i18n-nikki-ru\nbusybox\nmihomo-alpha\nnikki\nluci-app-nikki\nlibc>=1.0\n"
	const reordered = "nikki\nluci-app-nikki\nluci-i18n-nikki-ru\nmihomo-alpha\n"
	busybox := manualRecord104(package104{name: "busybox", version: "1.37.0-r1", arch: bpiArch104, identity: "Q1AAAAAAAAAAAAAAAAAAAAAAAAAAA="})
	flock := manualRecord104(package104{name: "flock", version: "2.41-r1", arch: bpiArch104, identity: "Q1AQEBAQEBAQEBAQEBAQEBAQEBAQE="})
	db := manualDB104(manualFixture104)
	reversed := slices.Clone(manualFixture104)
	slices.Reverse(reversed)
	original := slices.Clone(legacyPackages104)
	for _, tc := range []struct {
		name, db, world string
		flock           bool
	}{
		{"minimal", db, reordered, false},
		{"unrelated and busybox", busybox + db, world, false},
		{"world flock is not installed flock", db + busybox, world + "flock\n", false},
		{"flock installed", busybox + db + flock, world, true},
		{"flock installed in world", flock + db, reordered + "flock\n", true},
		{"different database order", manualDB104(reversed) + busybox, world, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			installed, err := manualInventory([]byte(tc.db), []byte(tc.world))
			if err != nil || installed != tc.flock {
				t.Fatalf("flock=%t, want %t; err=%v", installed, tc.flock, err)
			}
		})
	}
	for _, p := range manualFixture104 {
		part := manualRecord104(p)
		t.Run(p.name, func(t *testing.T) {
			for _, tc := range []struct{ name, db, world string }{
				{"missing record", strings.Replace(db, part, "", 1), world},
				{"duplicate record", db + part, world},
				{"wrong identity", strings.Replace(db, "C:"+p.identity+"\n", "C:Q1AAAAAAAAAAAAAAAAAAAAAAAAAAA=\n", 1), world},
				{"wrong version", strings.Replace(db, part, manualRecord104(package104{name: p.name, version: "0-r0", arch: p.arch, identity: p.identity}), 1), world},
				{"wrong arch", strings.Replace(db, part, manualRecord104(package104{name: p.name, version: p.version, arch: "x86_64", identity: p.identity}), 1), world},
				{"duplicate identity field", strings.Replace(db, part, "C:"+p.identity+"\n"+part, 1), world},
				{"missing world name", db, strings.Replace(world, p.name+"\n", "", 1)},
				{"duplicate world name", db, world + p.name + "\n"},
				{"exact pin", db, strings.Replace(world, p.name+"\n", p.name+"="+p.version+"\n", 1)},
				{"repository pin", db, strings.Replace(world, p.name+"\n", p.name+"@testing\n", 1)},
				{"version constraint", db, strings.Replace(world, p.name+"\n", p.name+">="+p.version+"\n", 1)},
				{"extra pinned name", db, world + p.name + "=" + p.version + "\n"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					if _, err := manualInventory([]byte(tc.db), []byte(tc.world)); !errors.Is(err, ErrAPKInventory) {
						t.Fatalf("unsafe manual inventory accepted: %v", err)
					}
				})
			}
		})
	}
	for _, tc := range []struct{ name, db, world string }{
		{"extra legacy client", db + manualRecord104(original[0]), world},
		{"extra legacy UI", db + manualRecord104(original[1]), world},
		{"extra Nikki component", db + manualRecord104(package104{name: "nikki-extra", version: "1-r1", arch: bpiArch104, identity: "Q1AAAAAAAAAAAAAAAAAAAAAAAAAAA="}), world},
		{"alternative engine", strings.Replace(db, manualRecord104(manualFixture104[3]), manualRecord104(original[5]), 1), strings.Replace(world, "mihomo-alpha", "mihomo-meta", 1)},
		{"both engines installed", db + manualRecord104(original[5]), world},
		{"alternative engine in world", db, world + "mihomo-meta\n"},
		{"legacy client in world", db, world + "wellboard\n"},
		{"duplicate flock", db + flock + flock, world},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := manualInventory([]byte(tc.db), []byte(tc.world)); !errors.Is(err, ErrAPKInventory) {
				t.Fatalf("unsafe manual inventory accepted: %v", err)
			}
		})
	}
	if !slices.Equal(original, legacyPackages104) {
		t.Fatal("manualInventory modified legacyPackages104")
	}
}

func TestManualInventoryKeepsLegacyProjection104(t *testing.T) {
	original := slices.Clone(legacyPackages104)
	legacyIDs := []string{
		"Q1UzzEg77TyRG3wEkW4LTmXDPXFEg=", "Q1hcCC3b8HEql5CUMftIscql+eo9g=",
		"Q18VDke6EWeAsTriVIsRXaxZL6yrU=", "Q1CM2LTT73XJRcFuRhjeHFIEmactM=", "Q1DoEDa+/ZQbSro7difEzMGWOMzL8=",
		"Q1SutxVS47cLIEa+WjNqcjV4n9tvA=", "Q1fe97jG6P10ZtQbeIJq+KIxnQHfQ=",
	}
	if len(original) != len(legacyIDs) {
		t.Fatal("legacy inventory changed size")
	}
	for i, p := range original {
		if p.identity != legacyIDs[i] {
			t.Fatalf("legacy identity changed for %s", p.name)
		}
	}
	const world = "nikki\nluci-app-nikki\nluci-i18n-nikki-ru\nmihomo-alpha\n"
	manual := manualDB104(manualFixture104)
	if _, err := manualInventory([]byte(manual), []byte(world)); err != nil {
		t.Fatal("manual fixture rejected", err)
	}
	for _, engine := range original[5:] {
		t.Run(engine.name, func(t *testing.T) {
			legacy := manualDB104(original[:5]) + manualRecord104(engine)
			var remaining, retained bytes.Buffer
			pkgs, err := installed104(strings.NewReader(legacy), &remaining, &retained)
			if err != nil || len(pkgs) != 6 || remaining.Len() != 0 || retained.String() != manualRecord104(engine) {
				t.Fatal("legacy projection changed", err)
			}
			if _, err := manualInventory([]byte(legacy), []byte(world)); !errors.Is(err, ErrAPKInventory) {
				t.Fatal("legacy six-package inventory accepted as manual", err)
			}
		})
	}
	for _, db := range []string{manual, manualDB104(original[:2]) + manual, manualDB104(original[2:5]) + manualRecord104(original[6])} {
		if _, err := installed104(strings.NewReader(db), &bytes.Buffer{}, &bytes.Buffer{}); !errors.Is(err, ErrAPKInventory) {
			t.Fatal("legacy path accepted manual or incomplete inventory", err)
		}
	}
	if !slices.Equal(original, legacyPackages104) {
		t.Fatal("legacy package table modified")
	}
}
