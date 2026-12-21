package migration

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const bpiArch104 = "aarch64_cortex-a53"

type package104 struct{ name, version, arch, identity, digest string }

func (p package104) filename() string {
	suffix := ""
	if p.name == "wellboard" || p.name == "luci-app-wellboard" || p.name == "wellboard-core" {
		suffix = "-" + p.arch
	}
	return p.name + "-" + p.version + suffix + ".apk"
}

var legacyPackages104 = []package104{
	{"wellboard", "1.0.4-r1", bpiArch104, "Q1UzzEg77TyRG3wEkW4LTmXDPXFEg=", "d52867c745079d8a34b1ba8b624aba58d0d5851fe536eafafe71fdf5b8ce97c1"},
	{"luci-app-wellboard", "1.0.4-r1", "all", "Q1hcCC3b8HEql5CUMftIscql+eo9g=", "890995111d07dfe8e20d619ff5b16d4b4342eda2093e0b2d93f8e8af79824800"},
	{"nikki", "2026.10.10-r1", bpiArch104, "Q18VDke6EWeAsTriVIsRXaxZL6yrU=", "c32213a8864d2a3a7a2043ff49934f055a3dc6396f8661e9aa5c54ed5e9ac3bc"},
	{"luci-app-nikki", "1.26.2-r1", "noarch", "Q1CM2LTT73XJRcFuRhjeHFIEmactM=", "e5950a129822ced1c5687241437f23d4e593712f43f79c5df6076b946333f425"},
	{"luci-i18n-nikki-ru", "26.283.34061~31339d5", "noarch", "Q1DoEDa+/ZQbSro7difEzMGWOMzL8=", "b8c940b9f34285e3a39691f8b0bf726c74b2bac0418a882f3cf19a6d88c32d80"},
	{"mihomo-meta", "1.19.32", bpiArch104, "Q1SutxVS47cLIEa+WjNqcjV4n9tvA=", "0b162e0f65d2c4fcdf73027fbb3cd018e188761acda116b16af142b34004cf4e"},
	{"mihomo-alpha", "2026.08.16", bpiArch104, "Q1fe97jG6P10ZtQbeIJq+KIxnQHfQ=", "5022c7ccde2eed356de0cc6e3fbdc549d73032f853ca9566592f23851445e617"},
}

var (
	ErrAPKInventory      = errors.New("unsupported installed APK set")
	ErrAPKKit            = errors.New("invalid offline APK set")
	ErrAPKSolver         = errors.New("offline APK simulation failed")
	ErrAPKRemoval        = errors.New("unexpected offline removal plan")
	ErrAPKConfigConflict = errors.New("pre-existing APK configuration pending")
)

type APKReport104 struct {
	Packages  int    `json:"packages"`
	Engine    string `json:"engine"`
	Bytes     int64  `json:"bytes"`
	footprint footprint104
}

func installed104(r io.Reader, remaining, retainedEngine io.Writer) ([]package104, error) {
	return projectInstalled104(r, remaining, retainedEngine, legacyPackages104, 6, nil)
}

func projectInstalled104(r io.Reader, remaining, retainedEngine io.Writer, packages []package104, count int, records map[string]string) ([]package104, error) {
	expected := map[string]package104{}
	for _, pkg := range packages {
		expected[pkg.name] = pkg
	}
	var record package104
	var raw bytes.Buffer
	var selected []package104
	engine := false
	finish := func() bool {
		if raw.Len() == 0 {
			return true
		}
		defer func() { record = package104{}; raw.Reset() }()
		if record.name == "" {
			return false
		}
		want, ok := expected[record.name]
		if !ok {
			for _, part := range []string{"nikki", "mihomo", "wellboard"} {
				if strings.Contains(record.name, part) {
					return false
				}
			}
			raw.WriteByte('\n')
			_, err := remaining.Write(raw.Bytes())
			return err == nil
		}
		if record.version != want.version || record.arch != want.arch || record.identity != want.identity {
			return false
		}
		if strings.HasPrefix(record.name, "mihomo-") {
			if engine {
				return false
			}
			engine = true
			raw.WriteByte('\n')
			if _, err := retainedEngine.Write(raw.Bytes()); err != nil {
				return false
			}
		}
		if records != nil && !strings.HasPrefix(record.name, "mihomo-") {
			sum := sha256.Sum256(raw.Bytes())
			if hex.EncodeToString(sum[:]) != records[record.name] {
				return false
			}
		}
		delete(expected, record.name)
		selected = append(selected, want)
		return true
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 4096), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if !finish() {
				return nil, ErrAPKInventory
			}
			continue
		}
		if len(line) < 2 || line[1] != ':' {
			return nil, ErrAPKInventory
		}
		raw.WriteString(line)
		raw.WriteByte('\n')
		var field *string
		switch line[0] {
		case 'P':
			field = &record.name
		case 'V':
			field = &record.version
		case 'A':
			field = &record.arch
		case 'C':
			field = &record.identity
		default:
			continue
		}
		if *field != "" || len(line) == 2 {
			return nil, ErrAPKInventory
		}
		*field = line[2:]
	}
	if sc.Err() != nil || !finish() || !engine || len(selected) != count {
		return nil, ErrAPKInventory
	}
	return selected, nil
}

func checkAPK104(path, digest string) (int64, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return 0, ErrAPKKit
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0022 != 0 || st.Size() < 1 || st.Size() > 128<<20 {
		return 0, ErrAPKKit
	}
	stat := st.Sys().(*syscall.Stat_t)
	if stat.Nlink != 1 || stat.Uid != uint32(os.Geteuid()) {
		return 0, ErrAPKKit
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, st.Size()+1))
	if err != nil || n != st.Size() || hex.EncodeToString(h.Sum(nil)) != digest {
		return 0, ErrAPKKit
	}
	return n, nil
}

func CheckAPK104(dir string) (APKReport104, error) { return checkAPKSet104("/", dir, "") }

func CheckUpgrade104(source, candidate string) (APKReport104, error) {
	if candidate == "" {
		return APKReport104{}, ErrAPKKit
	}
	return checkAPKSet104("/", source, candidate)
}

func supportedAPK104(raw string) bool {
	fields := strings.Fields(raw)
	return len(fields) == 5 && fields[0] == "apk-tools" && (fields[1] == "3.0.5," || fields[1] == "3.0.2,") && fields[2] == "compiled" && fields[3] == "for" && (fields[4] == "aarch64_cortex-a53." || fields[4] == "x86_64." || fields[4] == "aarch64.")
}

func CheckSwapTool104() error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	raw, err := runAPK104(ctx, []string{"--version"})
	if err != nil || !supportedAPK104(string(raw)) {
		return ErrAPKSolver
	}
	return nil
}

func runAPK104(ctx context.Context, args []string) ([]byte, error) {
	path := "/usr/bin/apk"
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		path = "/sbin/apk"
	}
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0022 != 0 || st.Mode().Perm()&0100 == 0 || st.Sys().(*syscall.Stat_t).Uid != 0 {
		return nil, ErrAPKSolver
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
	return cmd.Output()
}

func checkAPKSet104(root, dir, candidate string) (APKReport104, error) {
	var empty, report APKReport104
	if !privateDir(dir) {
		return empty, ErrAPKKit
	}
	for _, name := range []string{"nikki.apk-new", "wellboard.apk-new"} {
		if _, err := os.Lstat(filepath.Join(root, "etc/config", name)); !errors.Is(err, os.ErrNotExist) {
			return empty, ErrAPKConfigConflict
		}
	}
	tmp, err := os.MkdirTemp("", "wb-apk104-*")
	if err != nil {
		return empty, ErrAPKSolver
	}
	defer os.RemoveAll(tmp)
	for _, sub := range []string{"lib/apk/db", "etc/apk"} {
		if os.MkdirAll(filepath.Join(tmp, sub), 0700) != nil {
			return empty, ErrAPKSolver
		}
	}
	for _, name := range []string{"etc/apk/world", "etc/apk/arch"} {
		data, err := readLegacy(filepath.Join(root, name), 1<<20, false)
		if err != nil || len(bytes.TrimSpace(data)) == 0 {
			return empty, ErrAPKInventory
		}
		if name == "etc/apk/arch" && (len(strings.Fields(string(data))) == 0 || strings.Fields(string(data))[0] != bpiArch104) {
			return empty, ErrAPKInventory
		}
		if err = os.WriteFile(filepath.Join(tmp, name), data, 0600); err != nil {
			return empty, ErrAPKSolver
		}
	}
	db, err := os.OpenFile(filepath.Join(root, "lib/apk/db/installed"), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return empty, ErrAPKInventory
	}
	defer db.Close()
	st, err := db.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() < 1 || st.Size() > 32<<20 || st.Mode().Perm()&0022 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return empty, ErrAPKInventory
	}
	// Rehearse a full recovery, then the normal rollback with the original engine retained.
	liveCopy := filepath.Join(tmp, "lib/apk/db/installed")
	filtered := filepath.Join(tmp, "without-legacy")
	shadow, err := os.OpenFile(filtered, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return empty, ErrAPKSolver
	}
	full, err := os.OpenFile(liveCopy, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		shadow.Close()
		return empty, ErrAPKSolver
	}
	var engineRecord bytes.Buffer
	pkgs, err := installed104(io.TeeReader(io.LimitReader(db, st.Size()+1), full), shadow, &engineRecord)
	end, statErr := db.Stat()
	if full.Close() != nil || statErr != nil || end.Size() != st.Size() || !end.ModTime().Equal(st.ModTime()) {
		shadow.Close()
		return empty, ErrAPKInventory
	}
	if closeErr := shadow.Close(); closeErr != nil {
		return empty, ErrAPKSolver
	}
	if err != nil {
		return empty, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != len(pkgs) {
		return empty, ErrAPKKit
	}
	common := []string{"--root", tmp, "--root-tmpfs=no", "--no-network", "--no-cache", "--repositories-file", "/dev/null", "--no-progress", "--no-logfile"}
	args := append(common, "add", "--simulate", "--no-scripts", "--allow-untrusted")
	for _, pkg := range pkgs {
		path := filepath.Join(dir, pkg.filename())
		n, err := checkAPK104(path, pkg.digest)
		if err != nil {
			return empty, err
		}
		if strings.HasPrefix(pkg.name, "mihomo-") {
			report.Engine = pkg.name
		}
		report.Bytes += n
		report.Packages++
		args = append(args, path)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	run := func(argv []string) ([]byte, error) {
		return runAPK104(ctx, argv)
	}
	remove := append(common, "del", "--simulate", "--no-scripts", "luci-app-wellboard", "wellboard", "luci-i18n-nikki-ru", "luci-app-nikki", "nikki")
	plan, err := run(remove)
	if err != nil || !validateAPKPlan104(plan, pkgs, removeLegacy104) {
		return empty, ErrAPKRemoval
	}
	if os.Rename(filtered, liveCopy) != nil {
		return empty, ErrAPKSolver
	}
	plan, err = run(args)
	if err != nil || !validateAPKPlan104(plan, pkgs, restoreAll104) {
		return empty, ErrAPKSolver
	}
	retained, err := os.OpenFile(liveCopy, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return empty, ErrAPKSolver
	}
	_, writeErr := engineRecord.WriteTo(retained)
	if retained.Close() != nil || writeErr != nil {
		return empty, ErrAPKSolver
	}
	plan, err = run(args)
	if err != nil || !validateAPKPlan104(plan, pkgs, restoreLegacy104) {
		return empty, ErrAPKSolver
	}
	if candidate != "" {
		if _, err := candidateKit104(candidate); err != nil {
			return empty, err
		}
		worldPath := filepath.Join(tmp, "etc/apk/world")
		world, err := os.ReadFile(worldPath)
		if err != nil {
			return empty, ErrAPKInventory
		}
		var retainedWorld bytes.Buffer
		if _, err := projectWorld104(world, pkgs, &retainedWorld); err != nil {
			return empty, err
		}
		if os.WriteFile(worldPath, retainedWorld.Bytes(), 0600) != nil {
			return empty, ErrAPKSolver
		}
		add := append(common, "add", "--simulate", "--no-scripts", "--no-commit-hooks", "--allow-untrusted")
		for _, pkg := range candidatePackages104 {
			add = append(add, filepath.Join(candidate, pkg.filename()))
		}
		plan, err = run(add)
		if err != nil || !validateAPKPlan104(plan, candidatePackages104, installCandidate104) {
			return empty, ErrAPKSolver
		}
		report.footprint, err = upgradeFootprint104(ctx, dir, candidate, pkgs)
		if err != nil {
			return empty, err
		}
	}
	return report, nil
}

type apkPlan104 int

const (
	removeLegacy104 apkPlan104 = iota
	restoreLegacy104
	restoreAll104
	removeCandidate104
	installCandidate104
)

func validateAPKPlan104(plan []byte, pkgs []package104, mode apkPlan104) bool {
	if mode == removeCandidate104 || mode == installCandidate104 {
		if len(pkgs) != 3 {
			return false
		}
	} else if len(pkgs) != 6 {
		return false
	}
	action, count := "Installing", 5
	switch mode {
	case installCandidate104:
		count = 3
	case removeCandidate104:
		action, count = "Purging", 3
	case removeLegacy104:
		action = "Purging"
	case restoreLegacy104:
	case restoreAll104:
		count = 6
	default:
		return false
	}
	want := make(map[string]bool, count)
	for _, pkg := range pkgs {
		if mode != restoreAll104 && strings.HasPrefix(pkg.name, "mihomo-") {
			continue
		}
		want[fmt.Sprintf("%s %s (%s)", action, pkg.name, pkg.version)] = true
	}
	lines := strings.Split(strings.TrimSpace(string(plan)), "\n")
	if len(want) != count || len(lines) != count+1 || !strings.HasPrefix(lines[count], "OK: ") {
		return false
	}
	for i, line := range lines[:count] {
		entry, ok := strings.CutPrefix(line, fmt.Sprintf("(%d/%d) ", i+1, count))
		if !ok || !want[entry] {
			return false
		}
		delete(want, entry)
	}
	return len(want) == 0
}

func LegacyInstalled104() error {
	db, err := os.OpenFile("/lib/apk/db/installed", os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return ErrAPKInventory
	}
	defer db.Close()
	st, err := db.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() < 1 || st.Size() > 32<<20 || st.Mode().Perm()&0022 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return ErrAPKInventory
	}
	_, err = installed104(db, io.Discard, io.Discard)
	return err
}
