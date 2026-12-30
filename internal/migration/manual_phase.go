package migration

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
)

// Keep the indexed mihomo package and everything unrelated byte-for-byte.
func manualPackagePhase(baseline, cur manualState, candidate []package104, records map[string]string) (string, error) {
	if !bytes.Equal(baseline.arch, cur.arch) || (string(cur.arch) != bpiArch104 && string(cur.arch) != bpiArch104+"\n") {
		return "", ErrAPKInventory
	}
	flock, err := manualInventory(baseline.db, baseline.world)
	if err != nil || flock {
		return "", ErrAPKInventory
	}
	held, names, err := manualHeldState(baseline)
	if err != nil {
		return "", err
	}
	if bytes.Equal(cur.db, baseline.db) {
		if bytes.Equal(cur.world, baseline.world) {
			return "original", nil
		}
		if len(names) != 0 && bytes.Equal(cur.world, held.world) {
			return "held", nil
		}
		return "", ErrAPKInventory
	}
	if len(cur.db) == 0 || cur.db[len(cur.db)-1] != '\n' || len(cur.world) == 0 || cur.world[len(cur.world)-1] != '\n' || bytes.ContainsAny(cur.db, "\x00\r") || bytes.ContainsAny(cur.world, "\x00\r") {
		return "", ErrAPKInventory
	}
	removed, engine, err := manualRemovedState(held)
	if err != nil {
		return "", err
	}
	if bytes.Equal(cur.db, removed.db) && bytes.Equal(cur.world, removed.world) {
		return "removed", nil
	}
	if len(candidate) != 4 || len(records) != 4 {
		return "", ErrAPKInventory
	}
	required := map[string]bool{"wellboard": true, "wellboard-core": true, "luci-app-wellboard": true, "flock": true}
	pins := map[string]bool{}
	version := ""
	for _, p := range candidate {
		if !required[p.name] || p.arch != bpiArch104 || p.identity == "" || p.version == "" || len(records[p.name]) != 64 {
			return "", ErrAPKInventory
		}
		if p.name != "flock" {
			if version != "" && version != p.version {
				return "", ErrAPKInventory
			}
			version = p.version
		}
		delete(required, p.name)
		pins[p.name+"><"+p.identity] = true
	}
	var got, gotWorld bytes.Buffer
	expected := append([]package104{engine}, candidate...)
	if _, err := projectInstalled104(bytes.NewReader(cur.db), &got, &got, expected, 5, records); err != nil || !bytes.Equal(got.Bytes(), removed.db) {
		return "", ErrAPKInventory
	}
	for _, line := range strings.Split(strings.TrimSuffix(string(cur.world), "\n"), "\n") {
		if pins[line] {
			delete(pins, line)
			continue
		}
		gotWorld.WriteString(line + "\n")
	}
	if len(pins) != 0 || !bytes.Equal(gotWorld.Bytes(), removed.world) {
		return "", ErrAPKInventory
	}
	return "candidate", nil
}

func manualPlanMatches(plan []byte, action string, pkgs []package104) bool {
	want := map[string]bool{}
	for _, p := range pkgs {
		if p.name != "mihomo-alpha" {
			want[fmt.Sprintf("%s %s (%s)", action, p.name, p.version)] = true
		}
	}
	lines := strings.Split(strings.TrimSuffix(string(plan), "\n"), "\n")
	n := len(want)
	if n == 0 || len(lines) != n+1 || !strings.HasPrefix(lines[n], "OK: ") {
		return false
	}
	for i, line := range lines[:n] {
		entry, ok := strings.CutPrefix(line, fmt.Sprintf("(%d/%d) ", i+1, n))
		if !ok || !want[entry] {
			return false
		}
		delete(want, entry)
	}
	return len(want) == 0
}

// The caller binds the runner to its supplied package root and the pins
// to the actual build. Never infer the next operation from an attempt count.
func restoreManualPackages(root, kit string, baseline manualState, candidate []package104, records map[string]string, stopped func() error, run func(string, ...string) ([]byte, error)) error {
	if stopped == nil || run == nil {
		return ErrSnapshot
	}
	phase := func() (string, error) {
		if err := stopped(); err != nil {
			return "", err
		}
		cur, err := readManualPackageState(root)
		if err != nil {
			return "", err
		}
		return manualPackagePhase(baseline, cur, candidate, records)
	}
	_, holds, err := manualHeldState(baseline)
	if err != nil {
		return err
	}
	state, err := phase()
	if err != nil {
		return err
	}
	for state != "original" {
		if err := checkManualKit(kit, manualKit()); err != nil {
			return err
		}
		expected, action, pkgs := "original", "Installing", indexedPackages()
		args := manualReinstallArgs(kit)
		switch state {
		case "candidate":
			if err := previewManualReinstall(baseline, args, run); err != nil {
				return err
			}
			expected, action, pkgs = "removed", "Purging", candidate
			args = []string{"del", "luci-app-wellboard", "wellboard", "wellboard-core", "flock"}
		case "removed":
			if len(holds) != 0 {
				expected = "held"
			}
		case "held":
			args = append([]string{"del"}, holds...)
		default:
			return ErrAPKInventory
		}
		matches := func(plan []byte) bool {
			if state == "held" {
				return manualHoldPlanMatches(plan, holds, true)
			}
			return manualPlanMatches(plan, action, pkgs)
		}
		plan, err := run(root, append([]string{"--simulate"}, args...)...)
		if err != nil || !matches(plan) {
			return ErrAPKSolver
		}
		if err := checkManualKit(kit, manualKit()); err != nil {
			return err
		}
		if current, err := phase(); err != nil || current != state {
			return ErrAPKInventory
		}
		actual, err := run(root, args...)
		if err != nil {
			return err
		}
		if !matches(actual) {
			return ErrAPKSolver
		}
		state, err = phase()
		if err != nil || state != expected {
			return ErrAPKInventory
		}
	}
	return nil
}

func manualRemovedState(baseline manualState) (manualState, package104, error) {
	legacy := indexedPackages()
	var engine package104
	var retained bytes.Buffer
	drop := map[string]bool{}
	for _, pkg := range legacy {
		if pkg.name == "mihomo-alpha" {
			engine = pkg
		} else {
			drop[pkg.name] = true
		}
	}
	if _, err := projectInstalled104(bytes.NewReader(baseline.db), &retained, &retained, legacy, 4, nil); err != nil {
		return manualState{}, package104{}, err
	}
	var world bytes.Buffer
	for _, line := range strings.Split(strings.TrimSuffix(string(baseline.world), "\n"), "\n") {
		if drop[line] {
			continue
		}
		world.WriteString(line + "\n")
	}
	return manualState{db: retained.Bytes(), world: world.Bytes(), arch: baseline.arch}, engine, nil
}

func manualReinstallArgs(kit string) []string {
	return []string{"-X", filepath.Join(kit, "packages.adb"), "add", "nikki", "luci-app-nikki", "luci-i18n-nikki-ru", "mihomo-alpha"}
}

func previewManualReinstall(baseline manualState, args []string, run func(string, ...string) ([]byte, error)) error {
	return previewManualAdd(baseline, args, indexedPackages(), run)
}

func previewManualAdd(baseline manualState, args []string, expected []package104, run func(string, ...string) ([]byte, error)) error {
	held, _, err := manualHeldState(baseline)
	if err != nil {
		return err
	}
	removed, _, err := manualRemovedState(held)
	if err != nil {
		return err
	}
	return previewManualPlan(removed, args, run, func(plan []byte) bool {
		return manualPlanMatches(plan, "Installing", expected)
	})
}

func previewManualPlan(state manualState, args []string, run func(string, ...string) ([]byte, error), matches func([]byte) bool) (result error) {
	if run == nil || matches == nil || len(args) == 0 {
		return ErrAPKSolver
	}
	tmp, err := os.MkdirTemp("/tmp", "wb-apk-preview-*")
	if err != nil {
		return ErrAPKSolver
	}
	defer func() {
		if os.RemoveAll(tmp) != nil {
			result = ErrAPKSolver
		}
	}()
	if !privateDir(tmp) {
		return ErrAPKSolver
	}
	for name, data := range map[string][]byte{"etc/apk/arch": state.arch, "etc/apk/world": state.world, "lib/apk/db/installed": state.db} {
		path := filepath.Join(tmp, name)
		if os.MkdirAll(filepath.Dir(path), 0700) != nil || write104(path, data) != nil {
			return ErrAPKSolver
		}
	}
	plan, err := run(tmp, append([]string{"--simulate"}, args...)...)
	if err != nil || !matches(plan) {
		return ErrAPKSolver
	}
	after, err := readManualPackageState(tmp)
	if err != nil || !bytes.Equal(state.db, after.db) || !bytes.Equal(state.world, after.world) || !bytes.Equal(state.arch, after.arch) {
		return ErrAPKInventory
	}
	return nil
}

func manualBuildPins() ([]package104, map[string]string, error) {
	if !candidateBound104() || manualFlockPackage.name != "flock" || manualFlockPackage.version != "2.41.5-r1" {
		return nil, nil, ErrAPKKit
	}
	pkgs := append([]package104{manualFlockPackage}, candidatePackages104...)
	records := maps.Clone(candidateRecords104)
	records["flock"] = manualFlockRecord
	required := map[string]bool{"wellboard": true, "wellboard-core": true, "luci-app-wellboard": true, "flock": true}
	version := candidatePackages104[0].version
	for _, pkg := range pkgs {
		if !required[pkg.name] || pkg.arch != bpiArch104 || pkg.version == "" || (pkg.name != "flock" && pkg.version != version) {
			return nil, nil, ErrAPKKit
		}
		delete(required, pkg.name)
		if !strings.HasPrefix(pkg.identity, "Q1") || len(pkg.identity) != 30 {
			return nil, nil, ErrAPKKit
		}
		if id, err := base64.StdEncoding.Strict().DecodeString(pkg.identity[2:]); err != nil || len(id) != 20 {
			return nil, nil, ErrAPKKit
		}
		for _, value := range []string{pkg.digest, records[pkg.name]} {
			if b, err := hex.DecodeString(value); err != nil || len(b) != 32 {
				return nil, nil, ErrAPKKit
			}
		}
	}
	return pkgs, records, nil
}

// Only the separately built recovery helper carries the four package pins.
func VerifyManualCandidateKit(dir string) error {
	pkgs, _, err := manualBuildPins()
	if err != nil || !privateDir(dir) {
		return ErrAPKKit
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != len(pkgs) {
		return ErrAPKKit
	}
	for _, pkg := range pkgs {
		if _, err := checkAPK104(filepath.Join(dir, pkg.filename()), pkg.digest); err != nil {
			return ErrAPKKit
		}
	}
	return nil
}
