package migration

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func TestAPK104Projection(t *testing.T) {
	record := func(p package104) string {
		return fmt.Sprintf("C:%s\nP:%s\nV:%s\nA:%s\nF:usr/bin\nR:app\n\n", p.identity, p.name, p.version, p.arch)
	}
	platform := "P:libc\nV:1-r1\nA:aarch64_cortex-a53\n\n"
	var common string
	for _, p := range legacyPackages104[:5] {
		common += record(p)
	}
	meta, alpha := record(legacyPackages104[5]), record(legacyPackages104[6])
	for _, engine := range []string{meta, alpha} {
		var rest, retained bytes.Buffer
		pkgs, err := installed104(strings.NewReader(common+platform+strings.TrimSpace(engine)), &rest, &retained)
		if err != nil || len(pkgs) != 6 || rest.String() != platform || retained.String() != engine {
			t.Fatal("wrong rollback projection", err)
		}
	}
	for name, data := range map[string]string{
		"missing": common, "both": common + meta + alpha, "duplicate": common + meta + meta,
		"mismatch":   strings.Replace(common+meta, "C:Q1", "C:Q2", 1),
		"wrong arch": strings.Replace(common+meta, bpiArch104, "x86_64", 1),
		"extra":      common + meta + "P:nikki-mihomo\nV:1\n\n",
		"ambiguous":  strings.Replace(common+meta, "P:nikki\n", "P:nikki\nP:nikki\n", 1),
	} {
		t.Run(name, func(t *testing.T) {
			var dst bytes.Buffer
			if _, err := installed104(strings.NewReader(data), &dst, &bytes.Buffer{}); err != ErrAPKInventory {
				t.Fatal("unsafe inventory accepted")
			}
		})
	}
}

func TestAPK104Plans(t *testing.T) {
	for _, engine := range legacyPackages104[5:] {
		pkgs := append([]package104{engine}, legacyPackages104[:5]...)
		for _, mode := range []apkPlan104{removeLegacy104, restoreLegacy104, restoreAll104} {
			action := "Installing"
			if mode == removeLegacy104 {
				action = "Purging"
			}
			t.Run(fmt.Sprintf("%s/%s/%d", action, engine.name, mode), func(t *testing.T) {
				entries := pkgs
				if mode != restoreAll104 {
					entries = pkgs[1:]
				}
				var lines []string
				for i := range entries {
					p := entries[len(entries)-1-i]
					lines = append(lines, fmt.Sprintf("(%d/%d) %s %s (%s)", i+1, len(entries), action, p.name, p.version))
				}
				plan := strings.Join(lines, "\n") + "\nOK: 62.9 MiB in 8 packages\n"
				for _, other := range []apkPlan104{removeLegacy104, restoreLegacy104, restoreAll104} {
					if mode != other && validateAPKPlan104([]byte(plan), pkgs, other) {
						t.Fatal("wrong rollback mode accepted")
					}
				}
				if !validateAPKPlan104([]byte(plan), pkgs, mode) {
					t.Fatal("valid plan rejected")
				}
				for name, bad := range map[string]string{
					"no changes":        "OK: 62.9 MiB in 8 packages\n",
					"additional change": plan + "(7/7) Purging kmod-dummy (1-r1)\n",
					"wrong package":     strings.Replace(plan, " nikki ", " kmod-dummy ", 1),
					"wrong count":       strings.Replace(plan, "(1/", "(2/", 1),
					"wrong action":      strings.Replace(plan, action, "Upgrading", 1),
					"wrong version":     strings.Replace(plan, "1.0.4-r1", "1.0.4-r2", 1),
					"failure":           strings.Replace(plan, "OK:", "ERROR:", 1),
					"duplicate":         strings.Replace(plan, "luci-app-wellboard (1.0.4-r1)", "wellboard (1.0.4-r1)", 1),
					"missing":           strings.TrimPrefix(plan, lines[0]+"\n"),
				} {
					if validateAPKPlan104([]byte(bad), pkgs, mode) {
						t.Errorf("accepted %s", name)
					}
				}
				if mode == restoreAll104 && validateAPKPlan104([]byte(strings.Replace(plan, engine.name, "mihomo-other", 1)), pkgs, mode) {
					t.Error("accepted different engine")
				}
			})
		}
	}
}

func TestSupportedAPK104(t *testing.T) {
	for _, tc := range []struct {
		version string
		ok      bool
	}{
		{"apk-tools 3.0.5, compiled for aarch64_cortex-a53.\n", true},
		{"apk-tools 3.0.5, compiled for x86_64.", true},
		{"apk-tools 3.0.2, compiled for x86_64.", true},
		{"apk-tools 3.0.11-r0, compiled for x86_64.", false},
		{"apk-tools 3.0.5, compiled for x86_64. extra", false},
		{"apk-tools 3.0.50, compiled for x86_64.", false}, {"", false},
	} {
		if supportedAPK104(tc.version) != tc.ok {
			t.Fatal(tc.version)
		}
	}
}
