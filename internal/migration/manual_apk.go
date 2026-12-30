package migration

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const manualIndexDigest = "b1aaa114e5c15eb55632cc5892040ec4ae13bf131ea39e06ae96af566b03cd58"

type ManualReport struct {
	InventoryOnly          bool   `json:"inventory_only"`
	InstallAuthorized      bool   `json:"install_authorized"`
	Packages               int    `json:"packages"`
	Engine                 string `json:"engine"`
	IndexVerified          bool   `json:"index_verified"`
	FlockPackageInstalled  bool   `json:"flock_installed"`
	NikkiConfigPending     bool   `json:"nikki_config_pending"`
	WellboardConfigPending bool   `json:"wellboard_config_pending"`
}

// apk add by repository name records different identities from apk add FILE.
func indexedPackages() []package104 {
	ids := map[string]string{
		"nikki":              "Q1EpDLEkdFnD4jQdHB82ko696zt8E=",
		"luci-app-nikki":     "Q1e0xoNyPW3UGz2v82khJPKITmtZI=",
		"luci-i18n-nikki-ru": "Q1vP5O9QU++bBt6aENF91Qo0dTXpw=",
		"mihomo-alpha":       "Q1OVJoQvCMpEuYUg24/nH0WNMIGUM=",
	}
	result := make([]package104, 0, len(ids))
	for _, pkg := range legacyPackages104 {
		if id, ok := ids[pkg.name]; ok {
			pkg.identity = id
			result = append(result, pkg)
		}
	}
	return result
}

func manualInventory(db, world []byte) (bool, error) {
	for _, data := range [][]byte{db, world} {
		if len(data) == 0 || data[len(data)-1] != '\n' || bytes.ContainsAny(data, "\x00\r") {
			return false, ErrAPKInventory
		}
	}
	packages := indexedPackages()
	if _, err := projectInstalled104(bytes.NewReader(db), io.Discard, io.Discard, packages, 4, nil); err != nil {
		return false, ErrAPKInventory
	}
	pending := map[string]bool{}
	for _, pkg := range packages {
		pending[pkg.name] = true
	}
	for _, line := range strings.Split(string(world[:len(world)-1]), "\n") {
		if pending[line] {
			delete(pending, line)
			continue
		}
		if line == "" || strings.ContainsAny(line, " \t") || strings.Contains(line, "nikki") || strings.Contains(line, "wellboard") || strings.Contains(line, "mihomo") {
			return false, ErrAPKInventory
		}
	}
	if len(pending) != 0 {
		return false, ErrAPKInventory
	}
	sc := bufio.NewScanner(bytes.NewReader(db))
	sc.Buffer(make([]byte, 4096), 1<<20)
	flock := false
	for sc.Scan() {
		if bytes.Equal(sc.Bytes(), []byte("P:flock")) {
			if flock {
				return false, ErrAPKInventory
			}
			flock = true
		}
	}
	if sc.Err() != nil {
		return false, ErrAPKInventory
	}
	return flock, nil
}

func manualKit() map[string]string {
	files := map[string]string{"packages.adb": manualIndexDigest}
	for _, pkg := range indexedPackages() {
		files[pkg.filename()] = pkg.digest
	}
	return files
}

type manualKitStamp struct {
	dev, ino uint64
	changed  syscall.Timespec
	size     int64
}

func manualKitSnapshot(dir string, files map[string]string) (map[string]manualKitStamp, error) {
	if !privateDir(dir) || len(files) != 5 {
		return nil, ErrAPKKit
	}
	d, err := os.Open(dir)
	if err != nil {
		return nil, ErrAPKKit
	}
	defer d.Close()
	st, err := d.Stat()
	if err != nil || st.Mode() != os.ModeDir|0700 {
		return nil, ErrAPKKit
	}
	stamp := func(info os.FileInfo) manualKitStamp {
		stat := info.Sys().(*syscall.Stat_t)
		return manualKitStamp{uint64(stat.Dev), uint64(stat.Ino), stat.Ctim, info.Size()}
	}
	snapshot := map[string]manualKitStamp{".": stamp(st)}
	names, err := d.Readdirnames(len(files) + 1)
	if err != nil || len(names) != len(files) {
		return nil, ErrAPKKit
	}
	for _, name := range names {
		if _, ok := files[name]; !ok {
			return nil, ErrAPKKit
		}
		item, err := os.Lstat(filepath.Join(dir, name))
		if err != nil || !item.Mode().IsRegular() {
			return nil, ErrAPKKit
		}
		snapshot[name] = stamp(item)
	}
	return snapshot, nil
}

func checkManualKit(dir string, files map[string]string) error {
	before, err := manualKitSnapshot(dir, files)
	if err != nil {
		return err
	}
	for name, digest := range files {
		if _, err := checkAPK104(filepath.Join(dir, name), digest); err != nil {
			return ErrAPKKit
		}
	}
	after, err := manualKitSnapshot(dir, files)
	if err != nil || !maps.Equal(before, after) {
		return ErrAPKKit
	}
	return nil
}

func manualPending(path string) (bool, error) {
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0022 != 0 {
		return false, ErrAPKInventory
	}
	stat := st.Sys().(*syscall.Stat_t)
	if stat.Nlink != 1 || stat.Uid != uint32(os.Geteuid()) {
		return false, ErrAPKInventory
	}
	return true, nil
}

type manualState struct {
	arch, world, db  []byte
	nikki, wellboard bool
	hold             string
}

func readManualPackageState(root string) (manualState, error) {
	var state manualState
	for _, sub := range []string{"etc/apk", "lib/apk/db"} {
		dir := filepath.Join(root, sub)
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil || resolved != dir {
			return manualState{}, ErrAPKInventory
		}
	}
	for _, file := range []struct {
		name  string
		limit int64
		out   *[]byte
	}{
		{"etc/apk/arch", 4096, &state.arch},
		{"etc/apk/world", 1 << 20, &state.world},
		{"lib/apk/db/installed", 32 << 20, &state.db},
	} {
		data, err := readLegacy(filepath.Join(root, file.name), file.limit, false)
		if err != nil {
			return manualState{}, ErrAPKInventory
		}
		*file.out = data
	}
	if string(state.arch) != bpiArch104+"\n" && string(state.arch) != bpiArch104 {
		return manualState{}, ErrAPKInventory
	}
	return state, nil
}

func readManualState(root string) (manualState, error) {
	state, err := readManualPackageState(root)
	if err != nil {
		return manualState{}, err
	}
	dir := filepath.Join(root, "etc/config")
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil || resolved != dir {
		return manualState{}, ErrAPKInventory
	}
	state.nikki, err = manualPending(filepath.Join(root, "etc/config/nikki.apk-new"))
	if err != nil {
		return manualState{}, err
	}
	state.wellboard, err = manualPending(filepath.Join(root, "etc/config/wellboard.apk-new"))
	if err != nil {
		return manualState{}, err
	}
	return state, nil
}

func InspectManual(dir string) (ManualReport, error) { return inspectManual("/", dir, manualKit()) }

func inspectManual(root, dir string, files map[string]string) (ManualReport, error) {
	if !privateDir(dir) {
		return ManualReport{}, ErrAPKKit
	}
	before, err := readManualState(root)
	if err != nil {
		return ManualReport{}, err
	}
	flock, err := manualInventory(before.db, before.world)
	if err != nil {
		return ManualReport{}, err
	}
	if err := checkManualKit(dir, files); err != nil {
		return ManualReport{}, err
	}
	after, err := readManualState(root)
	if err != nil || !bytes.Equal(before.arch, after.arch) || !bytes.Equal(before.world, after.world) || !bytes.Equal(before.db, after.db) || before.nikki != after.nikki || before.wellboard != after.wellboard {
		return ManualReport{}, ErrAPKInventory
	}
	return ManualReport{
		InventoryOnly: true, InstallAuthorized: false,
		Packages: 4, Engine: "mihomo-alpha", IndexVerified: true,
		FlockPackageInstalled:  flock,
		NikkiConfigPending:     before.nikki,
		WellboardConfigPending: before.wellboard,
	}, nil
}
